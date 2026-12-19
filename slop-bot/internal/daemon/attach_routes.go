package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"syscall"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi/terminal"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// DefaultTUIGrace is how long a hung-up TUI gets to exit on SIGHUP before
// it is killed: the conversation mustn't resume while it may still write
// to it.
const DefaultTUIGrace = 5 * time.Second

// attachRoutes is attach, its hand-back and detach. The attaching CLI's
// stream is the lease: while it is open the daemon renews the lease, and
// when it drops without a hand-back, the person's terminal went away.
type attachRoutes struct {
	web      *terminal.Terminals
	agents   attacher
	clock    clock.Clock
	lease    time.Duration
	tuiGrace time.Duration
	// stopping is closed once the daemon is stopping: a stream ending then
	// is the daemon going, not the person's terminal.
	stopping <-chan struct{}
	logger   *slog.Logger

	mu       sync.Mutex
	sessions map[ident.AgentID]*attachSession
}

// attacher is what attach uses of the agent manager.
type attacher interface {
	Attach(ctx context.Context, req *agents.AttachRequest) (*agents.Attachment, error)
	Reattach(ctx context.Context, target, holder string) (*agents.Attachment, error)
	Heartbeat(ctx context.Context, id ident.AgentID, holder string) error
	HandBack(ctx context.Context, id ident.AgentID, holder, why string) (agents.HandBackOutcome, error)
	LiveAgent(ctx context.Context, target string) (*state.Agent, error)
	StreamOpen(id ident.AgentID) func()
	Record(ctx context.Context, typ string, id ident.AgentID, payload any)
}

// attachSession is one attached CLI's open stream.
type attachSession struct {
	holder string
	detach chan struct{}
	// done is closed once the attach has ended, with outcome and err set.
	done chan struct{}

	mu sync.Mutex
	// tui is the TUI the CLI launched, once it says so; closed is set once
	// the stream has ended, after which no TUI is kept.
	tui         tuiProcess
	closed      bool
	detachOnce  sync.Once
	ended       bool
	outcome     agents.HandBackOutcome
	err         error
	handingBack bool
}

// claim marks the session as being ended by the caller, reporting false
// when something else (a hand-back, a hang-up) already is.
func (s *attachSession) claim() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.handingBack {
		return false
	}
	s.handingBack = true
	return true
}

func (s *attachSession) finish(out agents.HandBackOutcome, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return
	}
	s.ended, s.outcome, s.err = true, out, err
	close(s.done)
}

func (ar *attachRoutes) register(s *control.Server) {
	control.HandleStream(s, api.AttachRoute, ar.attach)
	control.Handle(s, api.LaunchedRoute, ar.launched)
	control.Handle(s, api.HandBackRoute, ar.handBack)
	control.Handle(s, api.DetachRoute, ar.detach)
}

func (ar *attachRoutes) open(id ident.AgentID, holder string) *attachSession {
	s := &attachSession{holder: holder, detach: make(chan struct{}), done: make(chan struct{})}
	ar.mu.Lock()
	defer ar.mu.Unlock()
	if ar.sessions == nil {
		ar.sessions = map[ident.AgentID]*attachSession{}
	}
	ar.sessions[id] = s
	return s
}

// close ends the session's stream: it lets go of the session's TUI pin
// (a pidfd on Linux), which nothing signals once the attach is over.
func (ar *attachRoutes) close(id ident.AgentID, s *attachSession) {
	ar.mu.Lock()
	if ar.sessions[id] == s {
		delete(ar.sessions, id)
	}
	ar.mu.Unlock()
	s.mu.Lock()
	tui := s.tui
	s.tui, s.closed = nil, true
	s.mu.Unlock()
	if tui != nil {
		_ = tui.close()
	}
}

// session is the agent's open attach stream, if holder ("" for any) has it.
func (ar *attachRoutes) session(id ident.AgentID, holder string) *attachSession {
	ar.mu.Lock()
	defer ar.mu.Unlock()
	s := ar.sessions[id]
	if s == nil || (holder != "" && s.holder != holder) {
		return nil
	}
	return s
}

func (ar *attachRoutes) attach(r *control.Request, in *api.AttachRequest, out *control.Stream[api.AttachFrame]) error {
	if in.Holder == "" || terminal.IsBrowser(in.Holder) {
		return fmt.Errorf("%w: attach needs a holder", control.ErrBadRequest)
	}
	var att *agents.Attachment
	var err error
	if in.Reattach {
		att, err = ar.agents.Reattach(r.Context(), r.PathValue("agent"), in.Holder)
	} else {
		att, err = ar.agents.Attach(r.Context(), &agents.AttachRequest{Target: r.PathValue("agent"), Holder: in.Holder, Now: in.Now, NoResume: in.NoResume})
	}
	if err != nil {
		return err
	}
	id := att.Agent.ID
	var sess *attachSession
	if !att.Released {
		// Registered before the first frame, so a hand-back the CLI sends
		// as soon as it reads it finds the session.
		sess = ar.open(id, in.Holder)
		defer ar.close(id, sess)
	}
	send := func(f *api.AttachFrame) {
		if out.Send(f) == nil {
			out.Flush()
		}
	}
	send(&api.AttachFrame{Type: api.FrameAttached, Attach: apiAttachment(att)})
	if sess == nil {
		return nil
	}
	ar.hold(r.Context(), sess, id, send)
	return nil
}

// hold keeps the attach for as long as the CLI's stream is open, renewing
// its lease, until it hands back, is detached, or hangs up.
func (ar *attachRoutes) hold(ctx context.Context, sess *attachSession, id ident.AgentID, send func(*api.AttachFrame)) {
	defer ar.agents.StreamOpen(id)()
	tick := ar.clock.NewTicker(max(ar.lease/3, time.Millisecond))
	defer tick.Stop()
	detach := sess.detach
	for {
		select {
		case <-tick.C():
			if !ar.heartbeat(ctx, sess, id, send) {
				return
			}
		case <-detach:
			detach = nil
			send(&api.AttachFrame{Type: api.FrameDetach})
		case <-sess.done:
			return
		case <-ctx.Done():
			select {
			case <-ar.stopping:
				// The daemon is stopping, not the CLI: the lease stays for
				// the CLI to reconnect to, or to expire.
			default:
				ar.hungUp(ctx, sess, id)
			}
			return
		}
	}
}

// heartbeat renews the lease, and reports whether the attach goes on.
func (ar *attachRoutes) heartbeat(ctx context.Context, sess *attachSession, id ident.AgentID, send func(*api.AttachFrame)) bool {
	err := ar.agents.Heartbeat(ctx, id, sess.holder)
	switch {
	case err == nil:
		send(&api.AttachFrame{Type: api.FrameHeartbeat})
		return true
	case ctx.Err() != nil:
		return true // the stream's end handles it
	case !attachOver(err):
		// A busy database, say: the next tick retries, and the lease
		// outlasts a few missed renewals. Ending here would kill the
		// person's TUI and leave the agent attached until the lease ran out.
		ar.logger.Warn("daemon: renewing an attach lease", "agent", id, "err", err)
		return true
	case !sess.claim():
		// A hand-back released the lease and is resuming the agent: its
		// outcome is the session's, not this.
		<-sess.done
		return false
	}
	send(&api.AttachFrame{Type: api.FrameEnded, Reason: err.Error()})
	sess.finish(agents.Ended, nil)
	return false
}

// attachOver reports whether a failed renewal means the attach is over:
// it was handed back, or the agent has ended. Anything else is retried.
func attachOver(err error) bool {
	return errors.Is(err, agents.ErrNotAttached) || errors.Is(err, state.ErrEnded) || errors.Is(err, state.ErrNotFound)
}

// hungUp hands back an attach whose CLI went away without a word.
func (ar *attachRoutes) hungUp(ctx context.Context, sess *attachSession, id ident.AgentID) {
	if !sess.claim() {
		<-sess.done
		return
	}
	sess.mu.Lock()
	tui := sess.tui
	sess.mu.Unlock()
	if tui != nil {
		ar.endTUI(tui)
	}
	out, err := ar.agents.HandBack(context.WithoutCancel(ctx), id, sess.holder, "the attached terminal hung up")
	if err != nil {
		ar.logger.Warn("daemon: handing back after a hang-up", "agent", id, "err", err)
	}
	sess.finish(out, err)
}

// endTUI makes sure a TUI whose CLI went away has exited, so the
// conversation isn't resumed while it is still open in a terminal. A
// terminal closing sends the TUI SIGHUP itself; this covers a CLI that was
// killed outright, leaving its TUI behind.
func (ar *attachRoutes) endTUI(tui tuiProcess) {
	if !tui.alive() {
		return
	}
	_ = tui.signal(syscall.SIGHUP)
	// It isn't our child, so there's no wait: poll for it to go.
	grace := ar.tuiGrace
	if grace == 0 {
		grace = DefaultTUIGrace
	}
	deadline := ar.clock.After(grace)
	for tui.alive() {
		select {
		case <-deadline:
			_ = tui.signal(syscall.SIGKILL)
			return
		case <-ar.clock.After(20 * time.Millisecond):
		}
	}
}

// launched is the CLI saying which process its TUI is. It must be the
// CLI's own child, by the kernel's word of who the CLI is: a hang-up
// signals it.
func (ar *attachRoutes) launched(r *control.Request, in *api.Launched) (*api.OK, error) {
	id := ident.AgentID(r.PathValue("agent"))
	sess := ar.session(id, in.Holder)
	if sess == nil {
		return nil, fmt.Errorf("%w: no attach of %s by %s", agents.ErrNotAttached, id, in.Holder)
	}
	tui, err := pinTUI(in.PID, control.PeerPID(r.Context()))
	if err != nil {
		return nil, err
	}
	sess.mu.Lock()
	old, closed := sess.tui, sess.closed
	if !closed {
		sess.tui = tui
	}
	sess.mu.Unlock()
	if old != nil {
		_ = old.close()
	}
	if closed {
		_ = tui.close()
		return nil, fmt.Errorf("%w: the attach of %s has ended", agents.ErrNotAttached, id)
	}
	ar.agents.Record(r.Context(), agents.EventTUILaunched, id, &api.TUILaunchedPayload{PID: in.PID})
	return ok, nil
}

func (ar *attachRoutes) handBack(r *control.Request, in *api.HandBack) (*api.HandedBack, error) {
	if terminal.IsBrowser(in.Holder) {
		return nil, agents.ErrNotAttached
	}
	id := ident.AgentID(r.PathValue("agent"))
	sess := ar.session(id, in.Holder)
	if sess != nil && !sess.claim() {
		// Already being handed back (a hang-up raced it): report that.
		<-sess.done
		return outcome(sess.outcome, sess.err)
	}
	out, err := ar.agents.HandBack(context.WithoutCancel(r.Context()), id, in.Holder, "the person quit the TUI")
	if sess != nil {
		sess.finish(out, err)
	}
	return outcome(out, err)
}

func outcome(out agents.HandBackOutcome, err error) (*api.HandedBack, error) {
	if err != nil {
		return nil, err
	}
	return &api.HandedBack{Outcome: string(out)}, nil
}

// detach forces a hand-back from another terminal: the attached CLI is told
// to end its TUI, and this waits for its hand-back. With no CLI connected
// (after a daemon restart, before it reconnects) it hands back directly.
func (ar *attachRoutes) detach(r *control.Request, _ *api.None) (*api.HandedBack, error) {
	a, err := ar.agents.LiveAgent(r.Context(), r.PathValue("agent"))
	if err != nil {
		return nil, err
	}
	if a.Lease == nil {
		return nil, fmt.Errorf("%w: agent %s isn't attached", agents.ErrNotAttached, a.ID)
	}
	if terminal.IsBrowser(a.Lease.Holder) {
		if out, err, ok := ar.web.Detach(r.Context(), a.Lease.Holder); ok {
			return outcome(out, err)
		}
	}
	if sess := ar.session(a.ID, a.Lease.Holder); sess != nil {
		sess.detachOnce.Do(func() { close(sess.detach) })
		select {
		case <-sess.done:
			return outcome(sess.outcome, sess.err)
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	}
	return outcome(ar.agents.HandBack(context.WithoutCancel(r.Context()), a.ID, a.Lease.Holder, "detached"))
}
