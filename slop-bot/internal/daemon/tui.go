package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/rpchost"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/sessionhost"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/tuidriver"
	"github.com/lowaa/slop-factory/slop-bot/internal/lifecycle"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// hookHub is the daemon's tuidriver.HookHub: a session's hooks run
// `slop-bot hook tui <session> <event>`, which relays them over the control
// socket (PathHookTUI) to the conversation routed for that session.
type hookHub struct {
	cli string

	mu     sync.Mutex
	closed bool
	routes map[string]*hookRoute
}

type hookRoute struct{ h tuidriver.HookHandler }

func newHookHub(cli string) *hookHub {
	return &hookHub{cli: cli, routes: map[string]*hookRoute{}}
}

// Route implements tuidriver.HookHub.
func (h *hookHub) Route(session string, fn tuidriver.HookHandler) (func(), error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, errHubClosed
	}
	if _, ok := h.routes[session]; ok {
		return nil, fmt.Errorf("daemon: %s's hooks are already routed", session)
	}
	r := &hookRoute{h: fn}
	h.routes[session] = r
	return func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.routes[session] == r {
			delete(h.routes, session)
		}
	}, nil
}

// Command implements tuidriver.HookHub.
func (h *hookHub) Command(session string) []string {
	return []string{h.cli, "hook", "tui", session}
}

// relay hands one hook to its session's conversation.
func (h *hookHub) relay(ctx context.Context, in *api.HookTUI) ([]byte, error) {
	h.mu.Lock()
	r, closed := h.routes[in.Session], h.closed
	h.mu.Unlock()
	switch {
	case closed:
		return nil, errHubClosed
	case r == nil:
		return nil, fmt.Errorf("%w %s", errNoHookRoute, in.Session)
	}
	return r.h(ctx, in.Event, in.Payload)
}

// close refuses hooks from here on: the daemon is stopping, and the hook's
// own fallback answers for it.
func (h *hookHub) close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
}

// hookRoutes relays TUI harnesses' hooks to their conversations.
type hookRoutes struct {
	// hub is nil until a harness runs under the tui driver.
	hub func() *hookHub
}

func (h *hookRoutes) register(s *control.Server) {
	control.Handle(s, api.HookTUIRoute, h.hookTUI)
}

// hookTUI is an agent's harness's hook, relayed with the agent's token.
func (h *hookRoutes) hookTUI(r *control.Request, in *api.HookTUI) (*api.HookTUIReply, error) {
	// Not a security boundary (see control.Authenticate): it keeps a
	// confused relay from driving another agent's conversation.
	if !tuidriver.OwnsSession(in.Session, r.By.Agent) {
		return nil, fmt.Errorf("%w: %s", errNotYourSession, in.Session)
	}
	hub := h.hub()
	if hub == nil {
		return nil, errNoHookRoute
	}
	// The relayed hook ran as the request's caller: the kit asks the gate
	// as it.
	reply, err := hub.relay(harness.WithCaller(r.Context(), r.By), in)
	if err != nil {
		return nil, err
	}
	return &api.HookTUIReply{Reply: reply}, nil
}

// tmux is slop-bot's own tmux server, which the TUI harnesses' sessions
// and the programmatic harnesses' hosted processes share. Caller holds tuiMu.
func (d *Daemon) tmux() (*sessionhost.Tmux, error) {
	if d.tmuxHost != nil {
		return d.tmuxHost, nil
	}
	socket := d.opts.TmuxSocket
	if socket == "" {
		socket = sessionhost.DefaultSocket
	}
	host, err := sessionhost.NewTmux(&sessionhost.TmuxOptions{
		Socket: socket, Scope: sessionhost.SystemdScope(socket), Logger: d.opts.Logger,
	})
	if err != nil {
		return nil, err
	}
	d.tmuxHost, d.host = host, host
	return host, nil
}

// tuiKit is what the TUI harnesses share: slop-bot's own tmux server and
// the hook hub. Nil when no harness runs under the tui driver.
func (d *Daemon) tuiKit() (*tuidriver.Sessions, error) {
	d.tuiMu.Lock()
	defer d.tuiMu.Unlock()
	if d.tui != nil {
		return d.tui, nil
	}
	host, err := d.tmux()
	if err != nil {
		return nil, err
	}
	d.hub = newHookHub(d.opts.CLIPath)
	d.tui = &tuidriver.Sessions{
		Host: host, Hub: d.hub, Logger: d.opts.Logger, Clock: d.opts.Clock,
		// The harnesses are built before the manager, which is built on
		// them; it exists by the time a conversation types a pointer.
		Pointer: func(msgs []*harness.Message) string { return d.agents.Pointer(msgs) },
		Gate:    d.guard,
	}
	return d.tui, nil
}

// The shared server can exist before the first TUI hook hub.
func (d *Daemon) tuiHost() (sessionhost.SessionHost, *hookHub) {
	d.tuiMu.Lock()
	defer d.tuiMu.Unlock()
	return d.host, d.hub
}

// rpcHost runs the programmatic harnesses' processes in slop-bot's tmux
// server, under `slop-bot rpc-host`, each in its agent's state directory.
func (d *Daemon) rpcHost() (*rpchost.Host, error) {
	// Injected drivers only use a named test socket, never the user's.
	if d.opts.Harnesses != nil && d.opts.TmuxSocket == "" {
		return nil, nil
	}
	d.tuiMu.Lock()
	defer d.tuiMu.Unlock()
	host, err := d.tmux()
	if err != nil {
		return nil, err
	}
	return rpchost.NewHost(&rpchost.Options{
		Sessions: host, Command: []string{d.opts.CLIPath, "rpc-host"}, Logger: d.opts.Logger,
		Env: wrapperEnv(os.LookupEnv),
		Dir: func(agent ident.AgentID) string {
			return filepath.Join(d.opts.Paths.AgentDir(string(agent)), "session")
		},
	})
}

// wrapperEnvNames are what `slop-bot rpc-host` itself needs: it resolves
// slop-bot's paths at start, and the tmux server it runs under has an empty
// environment by design, so without these it fails before starting the
// harness ("$HOME is not defined"). The harness's own environment is in its
// launch spec, not here.
var wrapperEnvNames = []string{
	"HOME", "USER", "PATH", "LANG",
	"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "XDG_RUNTIME_DIR",
}

// wrapperEnv is the daemon's values of wrapperEnvNames, those it has.
func wrapperEnv(lookup func(string) (string, bool)) []string {
	env := make([]string, 0, len(wrapperEnvNames))
	for _, k := range wrapperEnvNames {
		if v, ok := lookup(k); ok {
			env = append(env, k+"="+v)
		}
	}
	return env
}

// tuiSessions is the TUI kit's lifecycle. The tmux server is never ended
// with the daemon: its sessions outlive it, for the next one to adopt (it
// runs in a scope of its own under systemd, see sessionhost.SystemdScope).
// Stopped once the agents have let go of their sessions, it refuses hooks,
// which then answer for themselves.
func (d *Daemon) tuiSessions() lifecycle.Component {
	return &lifecycle.Func{
		N:         "tui sessions",
		StartFunc: func(context.Context) error { return nil },
		StopFunc: func(context.Context) error {
			if _, hub := d.tuiHost(); hub != nil {
				hub.close()
			}
			return nil
		},
	}
}

// orphanedSessions ends, once the agents have started and taken back their
// sessions, the sessions none of them owns (endOrphans).
func (d *Daemon) orphanedSessions() lifecycle.Component {
	return &lifecycle.Func{
		N: "orphaned tui sessions",
		StartFunc: func(ctx context.Context) error {
			if host, _ := d.tuiHost(); host != nil {
				d.endOrphans(ctx, host)
			}
			return nil
		},
	}
}

// endOrphans kills the sessions on slop-bot's server whose agents have
// ended (their ticket ended while the daemon was away, say): left running,
// they would work on with nobody to hear them. It runs once the agents
// have taken back theirs.
func (d *Daemon) endOrphans(ctx context.Context, host sessionhost.SessionHost) {
	names, err := host.List(ctx)
	if err != nil {
		d.opts.Logger.Warn("daemon: listing tmux sessions", "err", err)
		return
	}
	for _, name := range names {
		// Only an agent this daemon knows, and has ended: another slop-bot
		// (its own state dir, the same default socket) owns the rest.
		_, id, ok := strings.Cut(name, "-")
		if !ok {
			continue
		}
		a, err := d.state.Agents.Get(ctx, ident.AgentID(id))
		if err != nil || a.EndedAt == nil || !tuidriver.OwnsSession(name, a.ID) {
			continue
		}
		d.opts.Logger.Info("daemon: ending the session of an agent that has ended", "session", name, "agent", a.ID)
		if err := host.Kill(ctx, name); err != nil && !errors.Is(err, sessionhost.ErrNoSession) {
			d.opts.Logger.Warn("daemon: ending an orphaned session", "session", name, "err", err)
		}
	}
}
