package terminal

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
)

const (
	maxFrame  = 16 << 10
	ioTimeout = 5 * time.Second
)

type session struct {
	*upgrade
	owner   *Terminals
	holder  string
	conn    *websocket.Conn
	ctx     context.Context
	cancel  context.CancelFunc
	ready   atomic.Bool
	input   chan frame
	done    chan struct{}
	workers sync.WaitGroup
	outcome agents.HandBackOutcome
	err     error
}

func (s *session) finish() {
	s.cancel()
	s.workers.Wait()
	close(s.done)
	t := s.owner
	t.mu.Lock()
	delete(t.active, s.holder)
	t.mu.Unlock()
	t.wg.Done()
}

type frame struct {
	data       []byte
	rows, cols uint16
}

type update struct {
	State  string                 `json:"state"`
	Result agents.HandBackOutcome `json:"result,omitempty"`
}

func (s *session) send(state string) error {
	data, _ := json.Marshal(update{State: state, Result: s.outcome})
	return s.write(websocket.MessageText, data)
}

func (s *session) write(kind websocket.MessageType, data []byte) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(s.ctx), ioTimeout)
	defer cancel()
	return s.conn.Write(ctx, kind, data)
}

func (s *session) run() {
	m := s.owner.Agents
	renew := func(ctx context.Context) error { return m.Heartbeat(ctx, s.id, s.holder) }
	s.conn.SetReadLimit(maxFrame)
	s.workers.Go(s.read)
	s.workers.Go(func() { s.keepAlive(renew) })
	if s.send("attaching") != nil {
		return
	}
	att, err := m.Attach(s.ctx, &agents.AttachRequest{Terminal: s.target, Holder: s.holder})
	if err != nil {
		_ = s.send("refused")
		return
	}
	// Keep the sweeper out until the PTY can no longer write the conversation.
	defer m.StreamOpen(s.id)()
	state := "detached"
	if s.ctx.Err() == nil && renew(s.ctx) == nil {
		s.ready.Store(true)
		if !s.play(att) {
			state = "failed"
		}
	}
	s.cancel()
	// Starting a new turn while the daemon drains would make shutdown wait
	// for it. Leave this lease for the next daemon's expiry sweep.
	s.owner.mu.Lock()
	stopping := s.owner.stopped
	s.owner.mu.Unlock()
	if stopping {
		s.err = agents.ErrStopping
		_ = s.send("stopping")
		return
	}
	s.outcome, s.err = m.HandBack(context.WithoutCancel(s.ctx), s.id, s.holder, "web terminal closed")
	if s.err != nil {
		state = "failed"
	}
	_ = s.send(state)
}

// Require a responsive browser even while waiting for a turn boundary.
func (s *session) keepAlive(renew func(context.Context) error) {
	defer s.cancel()
	interval := min(s.owner.Lease/3, 10*time.Second)
	tick := s.owner.Clock.NewTicker(interval)
	defer tick.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-tick.C():
			ctx, cancel := context.WithTimeout(s.ctx, min(interval, ioTimeout))
			alive := s.conn.Ping(ctx) == nil
			if alive && s.ready.Load() {
				alive = !agents.AttachOver(renew(ctx))
			}
			cancel()
			if !alive {
				return
			}
		}
	}
}

func (s *session) read() {
	defer s.cancel()
	for {
		kind, data, err := s.conn.Read(context.WithoutCancel(s.ctx))
		if err != nil || (kind == websocket.MessageText && string(data) == "detach") || !s.ready.Load() {
			return
		}
		f, ok := parseFrame(kind, data)
		if !ok {
			return
		}
		select {
		case s.input <- f:
		default:
			return
		}
	}
}

func parseFrame(kind websocket.MessageType, data []byte) (frame, bool) {
	if kind == websocket.MessageBinary {
		return frame{data: data}, len(data) > 0
	}
	var size struct{ Rows, Cols uint16 }
	if json.Unmarshal(data, &size) != nil || size.Rows == 0 || size.Rows > 500 || size.Cols == 0 || size.Cols > 500 {
		return frame{}, false
	}
	return frame{rows: size.Rows, cols: size.Cols}, true
}

func (s *session) play(att *agents.Attachment) bool {
	p, err := start(att.Command)
	if err != nil {
		return false
	}
	defer p.close()
	s.owner.Agents.Record(s.ctx, agents.EventTUILaunched, s.id, &api.TUILaunchedPayload{PID: p.cmd.Process.Pid})
	if s.send("attached") != nil {
		return false
	}
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		buf := make([]byte, maxFrame)
		for {
			n, err := p.master.Read(buf)
			if err != nil || s.write(websocket.MessageBinary, buf[:n]) != nil {
				return
			}
		}
	}()
	defer func() { _ = p.master.Close(); <-ended }()
	return s.relay(p, att, ended)
}

// relay feeds the browser's input to p until one side ends, and reports
// whether that was an ordinary end: ended is closed once p's output, or the
// browser's end of it, has gone.
func (s *session) relay(p *process, att *agents.Attachment, ended <-chan struct{}) bool {
	for {
		select {
		case <-s.ctx.Done():
			return true
		case <-att.Exited:
			return true
		case <-p.exited:
			return p.cmd.ProcessState.Success()
		case <-ended:
			return true
		case f := <-s.input:
			if s.ctx.Err() != nil || p.apply(s.ctx, att, f) != nil {
				return false
			}
		}
	}
}
