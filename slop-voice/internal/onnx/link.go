package onnx

import (
	"bufio"
	"context"
	"encoding/gob"
	"sync"

	"github.com/lowaa/slop-factory/slop-voice/internal/child"
	"github.com/lowaa/slop-factory/slop-voice/internal/onnxhost"
)

// link is the talk with one engine process.
type link struct {
	process  *child.Process
	done     chan struct{}
	finished chan struct{} // closed once read is over, as done is part way

	writing sync.Mutex
	flush   *bufio.Writer
	out     *gob.Encoder

	mu      sync.Mutex
	last    uint64
	waiting map[uint64]chan *onnxhost.Response // nil once it is over
}

func connect(o *child.Options) (*link, error) {
	p, err := child.Start(o)
	if err != nil {
		return nil, err
	}
	flush := bufio.NewWriterSize(p.In, 64<<10)
	l := &link{
		process: p, done: make(chan struct{}), finished: make(chan struct{}), flush: flush, out: gob.NewEncoder(flush),
		waiting: map[uint64]chan *onnxhost.Response{},
	}
	go l.read()
	return l, nil
}

// Done implements child.Instance.
func (l *link) Done() <-chan struct{} { return l.done }

// Stop implements child.Instance. It waits for all of read too, not just
// done: until then a call could still be sent to this link, and fail one way
// or another depending on who got there first.
func (l *link) Stop() {
	l.process.Stop()
	<-l.finished
}

func (l *link) read() {
	defer close(l.finished)
	from := gob.NewDecoder(bufio.NewReaderSize(l.process.Out, 64<<10))
	for {
		a := &onnxhost.Response{}
		if err := from.Decode(a); err != nil {
			break
		}
		l.mu.Lock()
		to := l.waiting[a.ID]
		delete(l.waiting, a.ID)
		l.mu.Unlock()
		if to != nil {
			to <- a
			continue
		}
		for _, p := range a.Outputs { // of a cancelled run that finished first
			clear(p.Data)
		}
	}
	// First, so that whoever is told of the crash gets a new engine next.
	close(l.done)
	l.mu.Lock()
	for _, to := range l.waiting {
		close(to)
	}
	l.waiting = nil
	l.mu.Unlock()
	l.process.Kill() // in case it only stopped making sense
	_ = l.process.Out.Close()
}

func (l *link) send(q *onnxhost.Request) error {
	l.writing.Lock()
	defer l.writing.Unlock()
	if err := l.out.Encode(q); err != nil {
		return ErrCrashed
	}
	if err := l.flush.Flush(); err != nil {
		return ErrCrashed
	}
	return nil
}

func (l *link) call(ctx context.Context, q *onnxhost.Request) (*onnxhost.Response, error) {
	answer := make(chan *onnxhost.Response, 1)
	l.mu.Lock()
	if l.waiting == nil {
		l.mu.Unlock()
		return nil, ErrCrashed
	}
	l.last++
	q.ID = l.last
	l.waiting[q.ID] = answer
	l.mu.Unlock()
	if err := l.send(q); err != nil {
		l.forget(q.ID)
		return nil, err
	}
	select {
	case a, ok := <-answer:
		switch {
		case !ok:
			return nil, ErrCrashed
		case a.Failed:
			return nil, ErrFailed
		}
		return a, nil
	case <-ctx.Done():
		l.forget(q.ID)
		_ = l.send(&onnxhost.Request{ID: q.ID, Op: onnxhost.Cancel})
		return nil, ctx.Err()
	}
}

func (l *link) forget(id uint64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.waiting, id)
}
