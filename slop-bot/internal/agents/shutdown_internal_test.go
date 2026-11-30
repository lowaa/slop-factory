package agents

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

// hangingLasting is a session that outlives the daemon whose Close never
// returns; a forced Stop ends it.
type hangingLasting struct {
	harness.Conversation
	events    chan harness.Event
	stopOnce  sync.Once
	closeHang chan struct{}
}

func (h *hangingLasting) Events() <-chan harness.Event { return h.events }
func (h *hangingLasting) Close() error                 { <-h.closeHang; return nil }
func (h *hangingLasting) Undelivered() []*harness.Message {
	return nil
}

func (h *hangingLasting) Stop(context.Context, bool) error {
	h.stopOnce.Do(func() { close(h.events) })
	return nil
}

// A drain past its deadline is bounded even by a lasting session whose
// Close hangs: the session is forced, and the agent shut down, rather than
// the stop waiting on the harness for ever.
func TestADrainIsntHeldUpByALastingSessionThatWontLetGo(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 4)
	m.opts.Logger = slog.New(slog.DiscardHandler)
	m.opts.Clock = clock.Real{}
	m.opts.State = openState(t, m.opts.Clock)
	m.wire()
	ctx := context.Background()
	_, err := m.opts.State.Agents.Create(ctx, &state.NewAgent{
		ID: "a1", Ticket: "T-1", Harness: "claude-code", Driver: "rpc", Pool: state.PoolNormal,
		State: state.StateIdle, Reason: "test", TokenHash: strings.Repeat("0", 64),
	})
	require.NoError(t, err)
	conv := &hangingLasting{events: make(chan harness.Event), closeHang: make(chan struct{})}
	t.Cleanup(func() { close(conv.closeHang) })
	caps := harness.Capabilities{OutlivesDaemon: true}
	a, err := m.newAgent(&agentArgs{
		id: "a1", ticket: "T-1", harness: "claude-code", pool: state.PoolNormal, caps: caps,
		recorded: agentfsm.Persisted{State: state.StateIdle}, leaves: []agentfsm.State{agentfsm.Idle},
		sess: &started{conv: conv, caps: caps},
	})
	require.NoError(t, err)
	a.run()

	past, cancel := context.WithCancel(ctx)
	cancel() // the drain's deadline has passed
	require.NoError(t, a.shutdown(past, ctx), "forced, and shut down")
	<-a.actor.Done()
}
