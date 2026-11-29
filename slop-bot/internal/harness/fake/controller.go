package fake

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
)

// reportBuffer is how many reports a session keeps for the test: what the
// fake received, and in TUI mode each hook it ran. One reader carries them
// and the acks, so a test scripting many hooks without reading the reports
// (a flood of texts) would otherwise stall its own commands.
const reportBuffer = 1024

// Controller is the test's side of every fake harness a test starts: each
// fake connects to it and becomes a Session.
type Controller struct {
	l        net.Listener
	dir      string
	sessions chan *Session
	wg       sync.WaitGroup

	mu    sync.Mutex
	conns []net.Conn
	// shut is set, under mu, once Close has closed conns: a fake accepted
	// just before the listener closed is registered after that sweep, and
	// must be closed at once or its reader (and Close) waits on it for ever.
	shut bool
	// closed ends readers stuck handing on reports nobody reads.
	closed    chan struct{}
	closeOnce sync.Once
	closeErr  error
}

// NewController listens on a fresh socket. Its path is short: socket paths
// have a length limit that test temp dirs can exceed.
func NewController() (*Controller, error) {
	root, err := socketRoot()
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(root, "c")
	if err != nil {
		return nil, err
	}
	l, err := net.Listen("unix", filepath.Join(dir, "c.sock"))
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	c := &Controller{l: l, dir: dir, sessions: make(chan *Session, 16), closed: make(chan struct{})}
	c.wg.Add(1)
	go c.accept()
	return c, nil
}

// Socket is what the fake harness is pointed at (EnvControl).
func (c *Controller) Socket() string { return c.l.Addr().String() }

func (c *Controller) accept() {
	defer c.wg.Done()
	for {
		conn, err := c.l.Accept()
		if err != nil {
			return
		}
		if !c.track(conn) {
			return
		}
		s := &Session{conn: conn, enc: json.NewEncoder(conn), reports: make(chan Report, reportBuffer), acks: make(chan Report, 1)}
		c.wg.Add(1)
		go func() {
			defer c.wg.Done()
			s.readReports(c.sessions, c.closed)
		}()
	}
}

// track registers conn for Close to disconnect, or closes it and reports
// false when Close already has.
func (c *Controller) track(conn net.Conn) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.shut {
		_ = conn.Close()
		return false
	}
	c.conns = append(c.conns, conn)
	return true
}

// Next waits for the next fake to start.
func (c *Controller) Next(ctx context.Context) (*Session, error) {
	select {
	case s := <-c.sessions:
		return s, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("fake: no harness started: %w", ctx.Err())
	}
}

// Close stops listening and disconnects every fake, which makes them exit.
// Calling it again returns the first call's result.
func (c *Controller) Close() error {
	c.closeOnce.Do(func() {
		err := c.l.Close()
		close(c.closed)
		c.mu.Lock()
		c.shut = true
		for _, conn := range c.conns {
			_ = conn.Close()
		}
		c.mu.Unlock()
		c.wg.Wait()
		c.closeErr = errors.Join(err, os.RemoveAll(c.dir))
	})
	return c.closeErr
}

// Session is one running fake harness.
type Session struct {
	conn net.Conn
	enc  *json.Encoder
	// mu serialises Do: one command in flight, so its ack is its own.
	mu      sync.Mutex
	reports chan Report
	// acks carries the ack and ran reports apart from the rest: what the
	// fake received arrives whenever slop-bot acts, which may be while a
	// command is in flight.
	acks chan Report
	// ID and Resumed come from the fake's started report.
	ID      string
	Resumed bool
	// TUI says the fake runs in TUI mode, as an attach hands it over.
	TUI bool
	// exit is the fake's RepExiting, if it sent one. readReports sets it
	// before closing acks and reports, so it is read once either is closed.
	exit *Report
}

func (s *Session) readReports(started chan<- *Session, closed <-chan struct{}) {
	defer func() { _ = s.conn.Close() }()
	defer close(s.reports)
	defer close(s.acks)
	sc := bufio.NewScanner(s.conn)
	sc.Buffer(make([]byte, 0, 64<<10), 8<<20)
	first := true
	for sc.Scan() {
		var r Report
		if json.Unmarshal(sc.Bytes(), &r) != nil {
			continue
		}
		if first && r.Rep == RepStarted {
			first = false
			s.ID, s.Resumed, s.TUI = r.ID, r.Resumed, r.TUI
			select {
			case started <- s:
			case <-closed:
				return
			}
			continue
		}
		if r.Rep == RepExiting {
			s.exit = &r
			continue
		}
		to := s.reports
		if r.Rep == RepAck || r.Rep == RepRan {
			to = s.acks
		}
		select {
		case to <- r:
		case <-closed:
			return
		}
	}
}

// Do sends a command and waits for the fake to acknowledge it (or, for run,
// to report the result, which it returns).
func (s *Session) Do(ctx context.Context, c Command) (*Report, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.enc.Encode(c); err != nil {
		return nil, s.gone(ctx, err)
	}
	var r Report
	select {
	case got, ok := <-s.acks:
		if !ok {
			return nil, s.why(fmt.Errorf("fake: session ended waiting for %s's ack", c.Cmd))
		}
		r = got
	case <-ctx.Done():
		return nil, fmt.Errorf("fake: waiting for %s's ack: %w", c.Cmd, ctx.Err())
	}
	if r.Err != "" {
		return &r, fmt.Errorf("fake: %s: %s", c.Cmd, r.Err)
	}
	return &r, nil
}

// Await waits for the next report of kind rep, passing over the others: in
// TUI mode, what a test doesn't assert on (pastes, keys, hooks) arrives in
// between.
func (s *Session) Await(ctx context.Context, rep string) (*Report, error) {
	for {
		select {
		case r, ok := <-s.reports:
			if !ok {
				return nil, s.why(fmt.Errorf("fake: session ended waiting for %s", rep))
			}
			if r.Rep == rep {
				return &r, nil
			}
		case <-ctx.Done():
			return nil, fmt.Errorf("fake: waiting for %s: %w", rep, ctx.Err())
		}
	}
}

// Expect waits for the next report of kind rep. Reports of other kinds that
// arrive first are an error: a test states what it expects, in order.
func (s *Session) Expect(ctx context.Context, rep string) (*Report, error) {
	select {
	case r, ok := <-s.reports:
		if !ok {
			return nil, s.why(fmt.Errorf("fake: session ended waiting for %s", rep))
		}
		if r.Rep != rep {
			return &r, fmt.Errorf("fake: got report %q (%+v), want %q", r.Rep, r, rep)
		}
		return &r, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("fake: waiting for %s: %w", rep, ctx.Err())
	}
}

// gone is a failed send's err with why the fake exited: the connection is
// down, so its reports end soon, and with them the wait for its last word.
func (s *Session) gone(ctx context.Context, err error) error {
	for {
		select {
		case _, ok := <-s.acks:
			if !ok {
				return s.why(err)
			}
		case <-ctx.Done():
			return err
		}
	}
}

// why is err with why the fake exited, once its reports have ended.
func (s *Session) why(err error) error {
	if s.exit == nil {
		return fmt.Errorf("%w (the fake said nothing as it exited: a signal or a crash, or a mode that doesn't say)", err)
	}
	return fmt.Errorf("%w (the fake exited %d: %s)", err, s.exit.Code, s.exit.Text)
}
