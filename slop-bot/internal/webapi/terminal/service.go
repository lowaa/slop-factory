package terminal

import (
	"context"
	"crypto/rand"
	"errors"
	"maps"
	"net/http"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	"github.com/coder/websocket"
	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	pb "github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

const holderPrefix = "web terminal "

func IsBrowser(holder string) bool { return strings.HasPrefix(holder, holderPrefix) }

type Terminals struct {
	Agents *agents.Manager
	Clock  clock.Clock
	Lease  time.Duration

	mu      sync.Mutex
	pending map[string]*upgrade
	active  map[string]*session
	stopped bool
	wg      sync.WaitGroup
}

type upgrade struct {
	origin string
	id     ident.AgentID
	target *agents.Terminal
	until  time.Time
}

func (t *Terminals) GetTerminal(ctx context.Context, r *connect.Request[pb.GetTerminalRequest]) (*connect.Response[pb.GetTerminalResponse], error) {
	id := ident.AgentID(r.Msg.Agent)
	target, err := t.Agents.Terminal(ctx, id)
	if errors.Is(err, state.ErrNotFound) {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("worker not found"))
	}
	if err != nil {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("worker unavailable"))
	}
	out := &pb.GetTerminalResponse{State: string(target.State), Mode: target.Mode}
	switch {
	case IsBrowser(target.Holder):
		out.Holder = "web"
	case target.Holder != "":
		out.Holder = "cli"
	case r.Msg.Prepare && target.Mode != "":
		out.Protocol = t.prepare(&upgrade{id: id, target: target, origin: r.Header().Get("Origin")})
		if out.Protocol == "" {
			return nil, connect.NewError(connect.CodeResourceExhausted, errors.New("too many pending terminals"))
		}
	}
	return connect.NewResponse(out), nil
}

func (t *Terminals) prepare(u *upgrade) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.Clock.Now()
	maps.DeleteFunc(t.pending, func(_ string, old *upgrade) bool { return !now.Before(old.until) })
	if len(t.pending) >= 128 {
		return ""
	}
	if t.pending == nil {
		t.pending = make(map[string]*upgrade)
	}
	u.until = now.Add(30 * time.Second)
	protocol := "slop-terminal.v1." + rand.Text()
	t.pending[protocol] = u
	return protocol
}

// Before any lease can be taken, register the holder for CLI detach and
// shutdown. net/http's Shutdown doesn't wait for upgraded connections.
func (t *Terminals) take(r *http.Request, protocol string) *session {
	t.mu.Lock()
	defer t.mu.Unlock()
	u := t.pending[protocol]
	if u == nil || t.stopped || r.Header.Get("Origin") != u.origin || r.PathValue("agent") != string(u.id) || !t.Clock.Now().Before(u.until) {
		return nil
	}
	delete(t.pending, protocol)
	if t.active == nil {
		t.active = make(map[string]*session)
	}
	ctx, cancel := context.WithCancel(context.WithoutCancel(r.Context()))
	s := &session{upgrade: u, owner: t, holder: holderPrefix + rand.Text(), ctx: ctx, cancel: cancel, done: make(chan struct{}), input: make(chan frame, 8)}
	t.active[s.holder] = s
	t.wg.Add(1)
	return s
}

func (t *Terminals) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	protocols := r.Header.Values("Sec-WebSocket-Protocol")
	if len(protocols) != 1 || r.URL.RawQuery != "" || r.ContentLength != 0 {
		http.Error(w, "invalid terminal request", http.StatusBadRequest)
		return
	}
	s := t.take(r, protocols[0])
	if s == nil {
		http.Error(w, "invalid terminal session", http.StatusForbidden)
		return
	}
	defer s.finish()
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: protocols})
	if err != nil {
		return
	}
	defer func() { _ = c.CloseNow() }()
	s.conn = c
	s.run()
}

func (t *Terminals) Stop() {
	t.mu.Lock()
	t.stopped = true
	for _, s := range t.active {
		s.cancel()
	}
	t.mu.Unlock()
	t.wg.Wait()
}

func (t *Terminals) Detach(ctx context.Context, holder string) (agents.HandBackOutcome, error, bool) {
	t.mu.Lock()
	s := t.active[holder]
	t.mu.Unlock()
	if s == nil {
		return "", nil, false
	}
	s.cancel()
	select {
	case <-ctx.Done():
		return "", ctx.Err(), true
	case <-s.done:
		return s.outcome, s.err, true
	}
}
