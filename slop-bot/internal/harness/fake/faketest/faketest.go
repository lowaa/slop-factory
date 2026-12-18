// Package faketest wires the fake harness into tests: the conformance
// puppet, and per-test rigs for fake/rpc and fake/tui.
package faketest

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/conformance"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/rpchost/rpchosttest"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/sessionhost"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/sessionhost/tmuxtest"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/tuidriver"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// ReexecEnv makes the test binary the fake harness: re-run with it set to
// "1", it is fakeharness. No separate build step, and nothing to go stale.
const ReexecEnv = "SLOP_BOT_FAKE_REEXEC"

// goRace keeps the race detector's per-exit sleep out of every fake and
// hook the suite starts.
const goRace = "atexit_sleep_ms=0"

// Timeout bounds each step: a safety net, never a synchronisation. It is
// generous because the whole suite runs under -race (and quality.sh's
// -coverpkg) on a loaded machine, where every fake and every hook is a
// start of this test binary: a step that takes a second idle has been seen
// to take twenty.
const Timeout = 60 * time.Second

// Under the wall clock, the kit's own bounds are raised past anything a
// loaded machine takes, so that a slow fake reads as slow, not as a
// harness that failed: they are not what these tests are about.
const (
	// renderTimeout bounds a paste's showing on screen.
	renderTimeout = Timeout / 2
	// confirmTimeout bounds a key's confirmation. Only a fake told to drop
	// submits needs the second press, and the tests that tell it to run on
	// a fake clock.
	confirmTimeout = Timeout / 2
	// hookTrust keeps the screen from overriding what a hook said for as
	// long as a step may take. The fake reports everything by hook, and on
	// the wall clock the screen would race the test's scripting: a prompt
	// submitted but not yet started by the fake, a poll interval on, reads
	// as one that started no turn, and ends quietly. The poll still runs at
	// the kit's interval, for the held-message retry and the exit watcher's
	// back-off it also paces; the screen's own tests run on a fake clock.
	hookTrust = Timeout
)

// Main is a test package's TestMain body.
func Main(m *testing.M) {
	ExecIfFake()
	rpchosttest.ExecIfWrapper()
	os.Exit(m.Run())
}

// ExecIfFake runs this test binary as the fake harness, and exits, when it
// was re-run as one (ReexecEnv). A TestMain that serves other roles too
// calls it among them.
func ExecIfFake() {
	if os.Getenv(ReexecEnv) == "1" {
		os.Exit(fake.Main(os.Args[1:], os.Stdin, os.Stdout, os.Getenv))
	}
}

// FakeEnv adds to env what makes a process started with it the fake: the
// re-exec variable, and the race detector's exit sleep off.
func FakeEnv(env map[string]string) {
	env[ReexecEnv] = "1"
	env["GORACE"] = goRace
}

// Pointer is the tests' pointer: unlike the daemon's, it carries the texts,
// so a test sees which messages it stands for.
func Pointer(msgs []*harness.Message) string {
	texts := make([]string, len(msgs))
	for i, m := range msgs {
		texts[i] = m.Text
	}
	return fmt.Sprintf("%d new: %s", len(msgs), strings.Join(texts, " | "))
}

// Workspace is a fresh workspace whose harness is this test binary.
func Workspace(t *testing.T, agent string) *harness.Workspace {
	t.Helper()
	return &harness.Workspace{Agent: ident.AgentID(agent), Ticket: "7", Dir: t.TempDir(), Env: map[string]string{ReexecEnv: "1", "GORACE": goRace}}
}

func self(t *testing.T) string {
	t.Helper()
	bin, err := os.Executable()
	require.NoError(t, err)
	return bin
}

func controller(t *testing.T) *fake.Controller {
	t.Helper()
	ctl, err := fake.NewController()
	require.NoError(t, err)
	t.Cleanup(func() { _ = ctl.Close() })
	return ctl
}

// RPCSubject is fake/rpc under the conformance suite.
func RPCSubject(t *testing.T) *conformance.Subject { return rpcSubject(t, false, false) }

// HostedSubject is fake/rpc in a tmux session of its own (rpchost), as the
// daemon runs the real harnesses: the contract holds through the wrapper,
// its FIFOs and its files.
func HostedSubject(t *testing.T) *conformance.Subject {
	s := rpcSubject(t, false, false)
	s.Harness.(*fake.Harness).Host, _ = rpchosttest.Host(t, &rpchosttest.Options{})
	return s
}

// RPCNoSteerSubject is fake/rpc as a harness that can't steer: what the
// suite checks of a driver without MidTurnSteer.
func RPCNoSteerSubject(t *testing.T) *conformance.Subject { return rpcSubject(t, true, false) }

// InProcessSubject is fake/rpc run in the test's process (Harness.InProcess),
// held to the same contract as in its own.
func InProcessSubject(t *testing.T) *conformance.Subject { return rpcSubject(t, false, true) }

// InProcessNoSteerSubject is InProcessSubject without steering.
func InProcessNoSteerSubject(t *testing.T) *conformance.Subject { return rpcSubject(t, true, true) }

func rpcSubject(t *testing.T, noSteer, inProcess bool) *conformance.Subject {
	ctl := controller(t)
	h := &fake.Harness{Binary: self(t), InProcess: inProcess, Control: ctl.Socket(), NoSteer: noSteer, Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{}}
	return &conformance.Subject{
		Harness:   h,
		Workspace: func(t *testing.T) *harness.Workspace { return Workspace(t, "a1") },
		Puppet:    &Puppet{ctl: ctl},
		Timeout:   Timeout,
	}
}

// TUI is fake/tui on a tmux server of its own.
type TUI struct {
	Ctl     *fake.Controller
	Host    *sessionhost.Tmux
	Hub     *fake.HookHub
	Harness *fake.TUIHarness
	Puppet  *Puppet
}

// TUIOptions shape a TUI rig; the zero value is the wall clock and the
// kit's default timings, but for RenderTimeout.
type TUIOptions struct {
	Clock          clock.Clock
	PollInterval   time.Duration
	HookTrust      time.Duration
	ConfirmTimeout time.Duration
	// RenderTimeout is on the wall clock whatever Clock is; zero is
	// renderTimeout.
	RenderTimeout time.Duration
	// UnknownScreenAfter is the driver's; zero is its default.
	UnknownScreenAfter time.Duration
}

// NewTUI is a fake/tui rig, torn down when the test ends.
func NewTUI(t *testing.T, opts *TUIOptions) *TUI {
	t.Helper()
	ctl := controller(t)
	host := tmuxtest.New(t)
	hub, err := fake.NewHookHub(self(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = hub.Close() })
	h := &fake.TUIHarness{
		Binary: self(t), Control: ctl.Socket(),
		Sessions: tuidriver.Sessions{
			Host: host, Hub: hub, Pointer: Pointer, Logger: slog.New(slog.DiscardHandler), Clock: clock.Or(opts.Clock),
			PollInterval: opts.PollInterval, HookTrust: opts.HookTrust, ConfirmTimeout: opts.ConfirmTimeout, RenderTimeout: opts.RenderTimeout,
			UnknownScreenAfter: opts.UnknownScreenAfter,
		},
	}
	if h.RenderTimeout == 0 {
		h.RenderTimeout = renderTimeout
	}
	// Before the hub and the server go: a fake in a hook still has its hub.
	t.Cleanup(func() { EndFakes(t, ctl, host) })
	return &TUI{Ctl: ctl, Host: host, Hub: hub, Harness: h, Puppet: &Puppet{ctl: ctl, tui: true}}
}

// EndFakes has every fake on host exit on its own, and waits until each
// has, before the test kills host's server. A fake the kill ends dies by
// SIGHUP, and a fake still exiting as the test binary ends is too late:
// either way the coverage it writes as it exits is lost, and lines only a
// TUI fake runs (a test that let go of its conversation with Close) count
// as covered on some runs and not others. Closing ctl is what makes them
// exit.
func EndFakes(t *testing.T, ctl *fake.Controller, host *sessionhost.Tmux) {
	t.Helper()
	_ = ctl.Close()
	// Past Eventually's own bound, which is the one that should end the
	// wait: a Status cut short by this one would read as an exit.
	ctx, cancel := context.WithTimeout(context.Background(), 2*Timeout)
	defer cancel()
	sessions, err := host.List(ctx)
	assert.NoError(t, err, "listing the fakes to end")
	for _, s := range sessions {
		// A pane is kept once its process exits (remain-on-exit); a session
		// or server gone has nothing left to wait for either. Any other
		// error (a tmux call failing under load) proves nothing: asked again.
		assert.Eventually(t, func() bool {
			st, err := host.Status(ctx, s)
			return errors.Is(err, sessionhost.ErrNoSession) || errors.Is(err, sessionhost.ErrNoServer) || (err == nil && st.Dead)
		}, Timeout, 5*time.Millisecond, "fake %s didn't exit when its controller went away", s)
	}
}

// TUISubject is fake/tui under the conformance suite.
func TUISubject(t *testing.T) *conformance.Subject {
	rig := NewTUI(t, &TUIOptions{HookTrust: hookTrust, ConfirmTimeout: confirmTimeout})
	return &conformance.Subject{
		Harness:   rig.Harness,
		Workspace: func(t *testing.T) *harness.Workspace { return Workspace(t, "a1") },
		Puppet:    rig.Puppet,
		Timeout:   Timeout,
	}
}

// Puppet drives a fake through its controller (conformance.Puppet). One
// subject runs one conversation at a time (resume is sequential), so the
// current session is the latest started.
type Puppet struct {
	ctl *fake.Controller
	// tui: what the fake received arrives among pastes, keys and hooks,
	// and an idle message arrives as its pointer.
	tui bool

	mu  sync.Mutex
	cur *fake.Session
	// held are user reports consumed before a check asked for them: by a
	// script goroutine, or by a check looking for another message among
	// several sent at once. Received and Accepted take theirs from here.
	held []*fake.Report
	// scripts is the script goroutines Reply, Flood and LongTool start, so
	// a test can know one has finished rather than guess.
	scripts sync.WaitGroup
}

// Session is the current fake, for a test to script directly.
func (p *Puppet) Session() *fake.Session {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cur
}

func (p *Puppet) await(ctx context.Context, s *fake.Session, rep string) (*fake.Report, error) {
	if p.tui {
		return s.Await(ctx, rep)
	}
	return s.Expect(ctx, rep)
}

func (p *Puppet) hold(r *fake.Report) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.held = append(p.held, r)
}

// take removes and returns the held report of text, if there is one.
func (p *Puppet) take(text string) *fake.Report {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i, r := range p.held {
		if r.Text == text {
			p.held = append(p.held[:i], p.held[i+1:]...)
			return r
		}
	}
	return nil
}

// user waits for the user report of text, holding the others it passes
// over. step, if set, runs first: what makes a TUI fake take a mid-turn
// message in.
func (p *Puppet) user(ctx context.Context, s *fake.Session, text string, step func() error) (*fake.Report, error) {
	if r := p.take(text); r != nil {
		return r, nil
	}
	if step != nil {
		if err := step(); err != nil {
			return nil, err
		}
	}
	for {
		r, err := p.await(ctx, s, fake.RepUser)
		if err != nil {
			return nil, err
		}
		if r.Text == text {
			return r, nil
		}
		p.hold(r)
	}
}

// Started implements conformance.Puppet.
func (p *Puppet) Started(ctx context.Context) (string, bool, error) {
	s, err := p.ctl.Next(ctx)
	if err != nil {
		return "", false, err
	}
	p.mu.Lock()
	p.cur, p.held = s, nil
	p.mu.Unlock()
	return s.ID, s.Resumed, nil
}

// Flood implements conformance.Flooder: the next turn answers with n
// texts, more than a consumer's buffer would hold.
func (p *Puppet) Flood(ctx context.Context, n int) error {
	cmds := []fake.Command{{Cmd: fake.CmdTurnStart}}
	for i := range n {
		cmds = append(cmds, fake.Command{Cmd: fake.CmdText, Text: fmt.Sprintf("flood %d", i)})
	}
	p.script(ctx, append(cmds, fake.Command{Cmd: fake.CmdTurnEnd}))
	return nil
}

// script runs cmds once the next user message has arrived, holding its
// report for Received.
func (p *Puppet) script(ctx context.Context, cmds []fake.Command) {
	s := p.Session()
	p.scripts.Go(func() {
		r, err := p.await(ctx, s, fake.RepUser)
		if err != nil {
			return
		}
		p.hold(r)
		for _, c := range cmds {
			if _, err := s.Do(ctx, c); err != nil {
				return
			}
		}
	})
}

// Reply implements conformance.Puppet: the fake doesn't act on messages by
// itself under a controller, so the reply is scripted once the message has
// arrived (Received checks it).
func (p *Puppet) Reply(ctx context.Context, text string) error {
	p.script(ctx, []fake.Command{{Cmd: fake.CmdTurnStart}, {Cmd: fake.CmdText, Text: text}, {Cmd: fake.CmdTurnEnd}})
	return nil
}

// LongTool implements conformance.Puppet.
func (p *Puppet) LongTool(ctx context.Context) (func(context.Context) error, error) {
	s := p.Session()
	p.scripts.Go(func() {
		r, err := p.await(ctx, s, fake.RepUser)
		if err != nil {
			return
		}
		p.hold(r)
		if _, err := s.Do(ctx, fake.Command{Cmd: fake.CmdTurnStart}); err == nil {
			_, _ = s.Do(ctx, fake.Command{Cmd: fake.CmdToolStart, Tool: "shell"})
		}
	})
	return func(ctx context.Context) error {
		if _, err := s.Do(ctx, fake.Command{Cmd: fake.CmdToolEnd, Tool: "shell"}); err != nil {
			return err
		}
		_, err := s.Do(ctx, fake.Command{Cmd: fake.CmdTurnEnd})
		return err
	}, nil
}

// Accepted implements conformance.Puppet: it waits for the fake's report of
// the mid-turn message, made while still in the turn, and keeps it for
// Received. On fake/tui that report comes from a hook, so it runs one.
func (p *Puppet) Accepted(ctx context.Context, text string) error {
	s := p.Session()
	r, err := p.user(ctx, s, text, p.step(ctx, s))
	if err != nil {
		return err
	}
	p.hold(r)
	return nil
}

// step is what makes a TUI fake take a mid-turn message in: a step hook,
// as a real harness runs before its next model call. Nil for fake/rpc.
func (p *Puppet) step(ctx context.Context, s *fake.Session) func() error {
	if !p.tui {
		return nil
	}
	return func() error {
		_, err := s.Do(ctx, fake.Command{Cmd: fake.CmdStep})
		return err
	}
}

// Remembers implements conformance.Puppet: the fake keeps no history, so
// being launched to resume the conversation is all of its memory.
func (p *Puppet) Remembers(context.Context, string) error {
	if !p.Session().Resumed {
		return errors.New("the session was not resumed")
	}
	return nil
}

// Received implements conformance.Puppet. On fake/tui a mid-turn message
// waits for a hook that can inject it, so the puppet runs one, as a real
// harness does before its next model call.
func (p *Puppet) Received(ctx context.Context, text string, midTurn bool) error {
	s := p.Session()
	want := &fake.Report{Text: text, MidTurn: midTurn}
	if p.tui {
		want.Via = fake.ViaHook
		if !midTurn {
			want.Via, want.Text = fake.ViaKeys, Pointer([]*harness.Message{{Text: text}})
		}
	}
	var step func() error
	if midTurn {
		step = p.step(ctx, s)
	}
	r, err := p.user(ctx, s, want.Text, step)
	if err != nil {
		return err
	}
	if r.Text != want.Text || r.MidTurn != want.MidTurn || r.Via != want.Via {
		return fmt.Errorf("received %q (mid-turn %v, via %q), want %q (mid-turn %v, via %q)", r.Text, r.MidTurn, r.Via, want.Text, want.MidTurn, want.Via)
	}
	return nil
}

// Missing implements conformance.Puppet.
func (p *Puppet) Missing() string { return fake.MissingID }

// Interrupted implements conformance.Puppet.
func (p *Puppet) Interrupted(ctx context.Context) error {
	_, err := p.await(ctx, p.Session(), fake.RepInterrupt)
	return err
}

// Crash implements conformance.Puppet.
func (p *Puppet) Crash(ctx context.Context) error {
	_, err := p.Session().Do(ctx, fake.Command{Cmd: fake.CmdExit, Code: 3})
	return err
}
