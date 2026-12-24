package onnxhost

import (
	"bufio"
	"context"
	"encoding/gob"
	"errors"
	"io"
	"sync"
)

// Runtime loads models.
type Runtime interface {
	Load(m *Model) (Session, error)
}

// Session is a loaded model. Run is called from several goroutines at once.
type Session interface {
	Run(ctx context.Context, inputs []*Tensor) ([]*Tensor, error)
	Close() error
}

type loaded struct {
	Session
	runs sync.WaitGroup
}

type host struct {
	runtime Runtime

	writing sync.Mutex
	flush   *bufio.Writer
	out     *gob.Encoder

	mu       sync.Mutex
	sessions map[uint64]*loaded
	running  map[uint64]context.CancelFunc
}

// Serve answers requests from in until it ends, which is how the parent says
// to stop. Runs still going then are left to end with the process.
func Serve(in io.Reader, out io.Writer, r Runtime) error {
	flush := bufio.NewWriterSize(out, 64<<10)
	h := &host{
		runtime: r, flush: flush, out: gob.NewEncoder(flush),
		sessions: map[uint64]*loaded{}, running: map[uint64]context.CancelFunc{},
	}
	from := gob.NewDecoder(bufio.NewReaderSize(in, 64<<10))
	for {
		q := &Request{}
		if err := from.Decode(q); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		h.take(q)
	}
}

// take starts on q. What the order of requests decides is settled here, and
// the slow part goes on beside the next request.
func (h *host) take(q *Request) {
	h.mu.Lock()
	defer h.mu.Unlock()
	switch q.Op {
	case Load:
		go h.load(q)
	case Run:
		s := h.sessions[q.Session]
		if s == nil {
			go h.answer(&Response{ID: q.ID, Failed: true})
			return
		}
		ctx, cancel := context.WithCancel(context.Background())
		h.running[q.ID] = cancel
		s.runs.Add(1)
		go h.run(ctx, s, q)
	case Cancel:
		if cancel := h.running[q.ID]; cancel != nil {
			cancel()
		}
	case Close:
		s := h.sessions[q.Session]
		delete(h.sessions, q.Session)
		go h.close(s, q)
	}
}

func (h *host) load(q *Request) {
	s, err := h.runtime.Load(q.Model)
	if err == nil {
		h.mu.Lock()
		h.sessions[q.Session] = &loaded{Session: s}
		h.mu.Unlock()
	}
	h.answer(&Response{ID: q.ID, Failed: err != nil})
}

func (h *host) run(ctx context.Context, s *loaded, q *Request) {
	defer s.runs.Done()
	inputs := make([]*Tensor, len(q.Inputs))
	for i, p := range q.Inputs {
		inputs[i] = p.Unpack()
	}
	outputs, err := s.Run(ctx, inputs)
	h.mu.Lock()
	h.running[q.ID]()
	delete(h.running, q.ID)
	h.mu.Unlock()
	for _, t := range inputs {
		t.Clear()
	}
	a := &Response{ID: q.ID, Failed: err != nil}
	for _, t := range outputs {
		a.Outputs = append(a.Outputs, Pack(t))
		t.Clear()
	}
	h.answer(a)
	for _, p := range a.Outputs {
		clear(p.Data)
	}
}

func (h *host) close(s *loaded, q *Request) {
	failed := s == nil
	if s != nil {
		s.runs.Wait()
		failed = s.Session.Close() != nil
	}
	h.answer(&Response{ID: q.ID, Failed: failed})
}

// answer has nobody to tell if it fails: the parent is gone, and Serve is
// about to find out.
func (h *host) answer(a *Response) {
	h.writing.Lock()
	defer h.writing.Unlock()
	if h.out.Encode(a) == nil {
		_ = h.flush.Flush()
	}
}
