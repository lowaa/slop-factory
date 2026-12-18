package rpchost

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/driverkit"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/sessionhost"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/tuidriver"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// SessionPrefix starts the names of the hosted sessions (tuidriver's
// SessionName): "rpc-<agent>".
const SessionPrefix = "rpc-"

// defaultKillWait bounds how long Kill waits for the wrapper to report the
// harness gone before it kills the session itself.
const defaultKillWait = 5 * time.Second

// Options configure a Host.
type Options struct {
	Sessions sessionhost.SessionHost
	// Command is the wrapper's argv, the session's directory appended:
	// `slop-bot rpc-host`.
	Command []string
	// Env is the wrapper's own environment; the harness's is in its spec.
	Env []string
	// Dir is the agent's session directory.
	Dir    func(agent ident.AgentID) string
	Logger *slog.Logger
	// Poll is the slowest the output is polled at; zero is tailPollMax.
	Poll time.Duration
	// KillWait is defaultKillWait, but for tests.
	KillWait time.Duration
}

// Host starts harness processes in sessions of their own.
type Host struct{ opts Options }

// NewHost returns a Host.
func NewHost(opts *Options) (*Host, error) {
	if opts.Sessions == nil || len(opts.Command) == 0 || opts.Dir == nil {
		return nil, errors.New("rpchost: Sessions, Command and Dir are required")
	}
	o := *opts
	o.Command = slices.Clone(opts.Command)
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	if o.KillWait <= 0 {
		o.KillWait = defaultKillWait
	}
	return &Host{opts: o}, nil
}

// dirTag is the session tag naming its directory under the agent's: each
// start has one of its own, so a wrapper still ending (an old session
// killed for the new) can't write its exit into the new session's.
const dirTag = "slop-bot-rpc-dir"

// AgentDir is where agent's sessions keep their files.
func (h *Host) AgentDir(agent ident.AgentID) string { return h.opts.Dir(agent) }

// Session is agent's session's name.
func Session(agent ident.AgentID) string { return tuidriver.SessionName(SessionPrefix, agent) }

// Start runs spec for agent in a new session, and returns once the harness
// runs. A session agent has already, which no daemon drives (one this
// daemon couldn't stop, or a crashed daemon's), is ended first: a second
// harness on the conversation would be a second agent.
func (h *Host) Start(ctx context.Context, agent ident.AgentID, spec *harness.LaunchSpec) (*Process, error) {
	if spec == nil || spec.Path == "" {
		return nil, errors.New("rpchost: no command")
	}
	name := Session(agent)
	if err := h.opts.Sessions.Kill(ctx, name); err != nil && !isGone(err) {
		return nil, fmt.Errorf("rpchost: ending %s's old session: %w", agent, err)
	}
	base := h.opts.Dir(agent)
	// What any earlier session left: none of it is wanted now.
	if err := os.RemoveAll(base); err != nil {
		return nil, err
	}
	run := rand.Text()[:16]
	l := layout{dir: filepath.Join(base, run)}
	if err := l.make(); err != nil {
		return nil, err
	}
	p := h.newProcess(name, l)
	if err := p.launch(ctx, spec, run); err != nil {
		p.Release()
		return nil, err
	}
	return p, nil
}

// Adopt takes over agent's session, which outlived the daemon that started
// it, reading its output on from where the handoff the last daemon left
// says: harness.ErrNoSession if there is none to adopt. A session with no
// handoff (its daemon died rather than let go of it) is ended: what was
// read of it, and the driver's state, went with that daemon, so it is
// resumed by id instead. A session whose harness exited meanwhile is
// adopted too: its output is read to the end, and then its exit reported.
func (h *Host) Adopt(ctx context.Context, agent ident.AgentID) (*Process, *Handoff, error) {
	name := Session(agent)
	if _, err := h.opts.Sessions.Status(ctx, name); err != nil {
		if isGone(err) {
			return nil, nil, fmt.Errorf("%w: %s: %w", harness.ErrNoSession, name, err)
		}
		return nil, nil, err
	}
	run, err := h.opts.Sessions.Tag(ctx, name, dirTag)
	if err != nil {
		return nil, nil, err
	}
	// The tag is the daemon's own, but it names a path: only ever one
	// directory under the agent's.
	if run == "" || filepath.Base(run) != run || run == "." || run == ".." {
		return nil, nil, h.abandon(name, nil, fmt.Errorf("rpchost: %s names no directory of its own (%q)", name, run))
	}
	l := layout{dir: filepath.Join(h.opts.Dir(agent), run)}
	p := h.newProcess(name, l)
	if !l.exists(readyFile) {
		return nil, nil, h.abandon(name, p, fmt.Errorf("rpchost: %s never started its harness", name))
	}
	off, ok, err := l.takeHandoff()
	switch {
	case err != nil:
		return nil, nil, h.abandon(name, p, err)
	case !ok:
		return nil, nil, h.abandon(name, p, fmt.Errorf("rpchost: %s was left with no handoff", name))
	}
	// A wrapper gone without recording an exit (killed) leaves FIFOs
	// nobody reads, and output that may stop short of a line.
	if err := p.attach(off.Offset); err != nil {
		return nil, nil, h.abandon(name, p, err)
	}
	return p, off, nil
}

// abandon ends the session name, which can't be taken up, and its files
// when p has them, and says there is no session: the agent is resumed by
// id rather than left beside a session nobody reads, or stuck on it.
func (h *Host) abandon(name string, p *Process, why error) error {
	if p != nil {
		p.Release()
	} else if err := h.opts.Sessions.Kill(context.Background(), name); err != nil && !isGone(err) {
		h.opts.Logger.Warn("rpchost: ending a session that can't be adopted", "session", name, "err", err)
	}
	return fmt.Errorf("%w: %w", harness.ErrNoSession, why)
}

func (h *Host) newProcess(name string, l layout) *Process {
	bg, cancel := context.WithCancel(context.Background())
	return &Process{
		h: h, name: name, l: l, bg: bg, cancel: cancel,
		done: make(chan struct{}), logger: h.opts.Logger.With("session", name),
	}
}

// launch starts the wrapper on spec and waits for it to say the harness
// runs, or that it couldn't start it.
func (p *Process) launch(ctx context.Context, spec *harness.LaunchSpec, run string) error {
	if err := p.l.writeSpec(spec); err != nil {
		return err
	}
	argv := append(slices.Clone(p.h.opts.Command), p.l.dir)
	if err := p.h.opts.Sessions.Start(ctx, &sessionhost.StartSpec{
		Name: p.name, Argv: argv, Env: p.h.opts.Env, Dir: p.l.dir,
	}); err != nil {
		return err
	}
	if err := p.h.opts.Sessions.SetTag(ctx, p.name, dirTag, run); err != nil {
		return err
	}
	if err := p.awaitReady(ctx); err != nil {
		return err
	}
	return p.attach(0)
}

// awaitReady waits for the ready file, or the wrapper's end.
func (p *Process) awaitReady(ctx context.Context) error {
	wait := tailPollMin
	for {
		if p.l.exists(readyFile) {
			return nil
		}
		// Read before the exit file: a wrapper records the harness's exit
		// before it dies itself.
		st, err := p.h.opts.Sessions.Status(ctx, p.name)
		code, exited, xerr := p.l.exitStatus()
		switch {
		case xerr != nil:
			return xerr
		case exited && p.l.exists(readyFile):
			// It started, and has exited already: its output says why.
			return nil
		case exited:
			return fmt.Errorf("rpchost: starting %s: exit status %d: %s", p.name, code, driverkit.LastLine(p.l.stderr()))
		case isGone(err):
			return fmt.Errorf("rpchost: %s went before its harness started: %w", p.name, err)
		case err != nil:
			return err
		case st.Dead:
			// The wrapper itself failed: what it said is on its screen.
			screen, _ := p.h.opts.Sessions.Capture(ctx, p.name)
			return fmt.Errorf("rpchost: %s's wrapper exited with status %d: %s", p.name, st.ExitStatus, strings.TrimSpace(screen))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
		wait = min(wait*2, tailPollMax)
	}
}

// attach opens the session's stdin and control FIFOs, and its output from
// off, and starts watching for its end.
func (p *Process) attach(off int64) error {
	var err error
	if p.stdin, err = p.openFIFO(stdinFIFO); err != nil {
		return err
	}
	if p.ctl, err = p.openFIFO(ctlFIFO); err != nil {
		return err
	}
	p.out = newTail(p.l, off, p.final, p.h.opts.Poll)
	go p.watch()
	return nil
}

// openFIFO opens one of the wrapper's FIFOs to write. Non-blocking: the
// wrapper holds both open, so a writer can open them; with the wrapper
// gone the open fails rather than wait, and nil is the FIFO of a harness
// that has exited, whose output is still to be read.
func (p *Process) openFIFO(name string) (*os.File, error) {
	f, err := os.OpenFile(p.l.path(name), os.O_WRONLY|syscall.O_NONBLOCK, 0)
	if errors.Is(err, syscall.ENXIO) && p.l.exists(exitFile) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("rpchost: opening %s's %s: %w", p.name, name, err)
	}
	if !fifoPolled {
		// Go's poller would wait out a full FIFO; without it the open's
		// O_NONBLOCK would make that a write failing with EAGAIN, which
		// ends the conversation. Fd alone doesn't undo a flag the caller
		// set, so it is cleared by hand: a full FIFO then blocks the
		// writing thread, as the Wire's writer expects.
		if err := syscall.SetNonblock(int(f.Fd()), false); err != nil {
			_ = f.Close()
			return nil, fmt.Errorf("rpchost: making %s's %s blocking: %w", p.name, name, err)
		}
	}
	return f, nil
}

// fifoPolled says Go's poller takes FIFOs here: not on Darwin, where kqueue
// doesn't work with them (go.dev/issue/24164).
var fifoPolled = runtime.GOOS != "darwin" && runtime.GOOS != "ios"

// isGone is a session that isn't there, or a server with none.
func isGone(err error) bool {
	return errors.Is(err, sessionhost.ErrNoSession) || errors.Is(err, sessionhost.ErrNoServer)
}
