package agents

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

// pendingConv is a session taken back after a restart, with what it still
// has pending.
type pendingConv struct {
	idleConv
	pending []string
}

func (p *pendingConv) AnswerPermission(context.Context, *harness.PermissionAnswer) error { return nil }
func (p *pendingConv) PendingPermissions() []string                                      { return p.pending }

func ask(t *testing.T, a *agent, id string) {
	t.Helper()
	require.NoError(t, a.askPermission(context.Background(), &harness.PermissionRequest{ID: id, Tool: "Bash"}))
}

func openAsks(t *testing.T, a *agent) int {
	t.Helper()
	asks, err := a.deps.stores.messages.OpenAsksFrom(context.Background(), a.id)
	require.NoError(t, err)
	return len(asks)
}

// A session taken back asks again what it still has pending: the ask the
// user may be answering is the one it had, not a second.
func TestARequestAskedAgainReusesItsOpenAsk(t *testing.T) {
	t.Parallel()
	a := storedAgent(t)
	ask(t, a, "p1")
	ask(t, a, "p1")
	assert.Equal(t, 1, openAsks(t, a))
}

// An adopted session's asks stay open for what it still has pending; the
// rest close, and say a turn was cut short. A session resumed by id had
// every request go with the old one.
func TestSettlingAsksKeepsWhatAnAdoptedSessionStillHasPending(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a := storedAgent(t)
	ask(t, a, "p1")
	ask(t, a, "p2")

	assert.True(t, a.settleAsks(ctx, &pendingConv{pending: []string{"p1"}}, true))
	_, err := a.deps.stores.messages.OpenPermissionAsk(ctx, a.id, "p1")
	require.NoError(t, err, "still pending")
	_, err = a.deps.stores.messages.OpenPermissionAsk(ctx, a.id, "p2")
	assert.ErrorIs(t, err, state.ErrNoAsk)

	assert.False(t, a.settleAsks(ctx, &pendingConv{pending: []string{"p1"}}, true), "nothing more to close")
	ask(t, a, "p3")
	assert.True(t, a.settleAsks(ctx, &pendingConv{}, true), "nothing pending keeps nothing")
	_, err = a.deps.stores.messages.OpenPermissionAsk(ctx, a.id, "p1")
	assert.ErrorIs(t, err, state.ErrNoAsk)
	ask(t, a, "p4")
	assert.True(t, a.settleAsks(ctx, &pendingConv{pending: []string{"p4"}}, false), "resumed by id")
	assert.Zero(t, openAsks(t, a))
}

// A stop asked to end the agents' sessions (service stop) doesn't let a
// lasting one go; a joinable one, which a person may be in, still is.
func TestAStopThatEndsSessionsLetsNoneGo(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 4)
	m.opts.Logger = slog.New(slog.DiscardHandler)
	m.opts.State = openState(t, clock.Real{})
	m.opts.Paths = &paths.Paths{Runtime: paths.Dir{Path: t.TempDir()}}
	a := idleAgent("a", time.Time{})
	a.runBy(m)
	lasting := func(caps harness.Capabilities) (*session, *lastingConv) {
		c := &lastingConv{}
		caps.OutlivesDaemon = true
		return &session{conv: c, caps: caps, exited: make(chan struct{})}, c
	}

	assert.False(t, m.stopEndsSessions())
	require.NoError(t, os.WriteFile(m.opts.Paths.StopEndsAgents(), nil, 0o600))
	assert.True(t, m.stopEndsSessions())

	s, c := lasting(harness.Capabilities{})
	assert.False(t, a.letGoLasting(context.Background(), s))
	assert.Zero(t, c.closed.Load())
	assert.True(t, s.closeRefused)

	s, c = lasting(harness.Capabilities{Joinable: true})
	assert.True(t, a.letGoLasting(context.Background(), s))
	assert.Equal(t, int32(1), c.closed.Load())
}

// refusingConv is a lasting session that can't be let go of.
type refusingConv struct{ lastingConv }

func (*refusingConv) Close() error { return errors.New("bridged") }

// A lasting session that refuses to be let go of is stopped instead, unless
// a person may be in it.
func TestALastingSessionThatRefusesIsStopped(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 4)
	m.opts.Logger = slog.New(slog.DiscardHandler)
	m.opts.State = openState(t, clock.Real{})
	a := idleAgent("a", time.Time{})
	a.runBy(m)
	s := &session{conv: &refusingConv{}, caps: harness.Capabilities{OutlivesDaemon: true}, exited: make(chan struct{})}
	assert.False(t, a.letGoLasting(context.Background(), s))
	assert.True(t, s.closeRefused)

	s = &session{conv: &refusingConv{}, caps: harness.Capabilities{OutlivesDaemon: true, Joinable: true}, exited: make(chan struct{})}
	assert.True(t, a.letGoLasting(context.Background(), s), "left for the person in it")
}
