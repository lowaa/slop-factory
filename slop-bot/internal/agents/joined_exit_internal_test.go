package agents

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

// goneConv is a joined TUI session the person has quit: it says it has
// gone, and its exit is the test's to send.
type goneConv struct {
	quietConv
	gone chan struct{}
}

func (g goneConv) Gone() <-chan struct{} { return g.gone }

// The person quitting the harness in a session they joined ends their tmux
// client as the session goes, so the hand-back can reach the agent's
// machine before the pump has read the harness's exit. The machine takes
// the hand-back as a resume, and the exit, when the pump reads it, is
// still recorded as the joined session's.
func TestAJoinedExitThatTheHandBackOvertakesIsRecorded(t *testing.T) {
	t.Parallel()
	clk := clock.NewFake(t0Park)
	m := bareManager(t, 4)
	m.opts.Logger = slog.New(slog.DiscardHandler)
	m.opts.Clock = clk
	m.opts.State = openState(t, clk)
	m.opts.Tickets = noTickets{}
	// The resume fails: what it would bring up isn't what is under test.
	m.opts.Harnesses = noHarnesses{}
	m.wire()
	ctx := context.Background()
	_, err := m.opts.State.Agents.Create(ctx, &state.NewAgent{
		ID: "a1", Ticket: "T-1", Harness: "agy", Driver: "tui", Pool: state.PoolNormal,
		State: state.StateAttached, Reason: "test", TokenHash: strings.Repeat("0", 64),
	})
	require.NoError(t, err)
	require.NoError(t, m.handOver.take(ctx, "a1", "cli"))
	gone := make(chan struct{})
	close(gone)
	conv := goneConv{quietConv: quietConv{events: make(chan harness.Event, 1)}, gone: gone}
	a, err := m.newAgent(&agentArgs{
		id: "a1", ticket: "T-1", harness: "agy", pool: state.PoolNormal,
		recorded: agentfsm.Persisted{State: state.StateAttached}, leaves: []agentfsm.State{agentfsm.Attached},
		sess: &started{conv: conv, caps: harness.Capabilities{Joinable: true, OutlivesDaemon: true}},
		with: func(c *agentfsm.Ctx) { c.Holder, c.Lease, c.Joined = "cli", true, true },
	})
	require.NoError(t, err)
	require.True(t, m.slots.keep(a, true, false))
	a.run()
	t.Cleanup(func() { _ = a.actor.Close(ctx) })

	handedBack := make(chan error, 1)
	go func() {
		_, err := m.HandBack(ctx, "a1", "cli", "the person quit the TUI")
		handedBack <- err
	}()
	// The machine has taken the hand-back, ahead of the exit: it resumes.
	_, err = a.await(ctx, func(st *agentStatus) bool { return st.Resuming })
	require.NoError(t, err)

	conv.events <- harness.Event{Kind: harness.Exited, ExitCode: 3}
	close(conv.events)
	// The resume waits for the old session to have exited, which the pump
	// says once the machine has had its exit: the hand-back's answer comes
	// after the exit's step.
	require.ErrorIs(t, <-handedBack, agentfsm.ErrResumeFailed)

	evs, err := m.opts.State.Events.ReadAfter(ctx, 0, 0)
	require.NoError(t, err)
	var exits []api.JoinedExitPayload
	for _, e := range evs {
		if string(e.Type) == string(api.EventJoinedExit) {
			var p api.JoinedExitPayload
			require.NoError(t, json.Unmarshal(e.Payload, &p))
			exits = append(exits, p)
		}
	}
	assert.Equal(t, []api.JoinedExitPayload{{Exit: 3}}, exits)
}
