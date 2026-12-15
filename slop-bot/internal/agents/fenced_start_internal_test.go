package agents

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// noHarnesses configures none: an agent restored has no capabilities, and
// no session of a harness's to adopt.
type noHarnesses struct{}

func (noHarnesses) Harness(string) (harness.AIHarness, bool) { return nil, false }

// Every way an agent's machine is started from its record (a restart's
// resume, recovery or adoption of a parked or attached agent, a dead one's
// recovery) starts it through the pool's launch: once the drain has taken
// its final look at the agents, none is started, or the drain would never
// stop it.
func TestNoAgentIsStartedOnceTheDrainIsFenced(t *testing.T) {
	t.Parallel()
	parkedAt := time.Date(2026, 11, 30, 8, 0, 0, 0, time.UTC)
	for name, c := range map[string]struct {
		state  state.AgentState
		parked bool
		start  func(m *Manager, rec *state.Agent)
	}{
		"a restart's resume": {state: state.StateWorking, start: func(m *Manager, rec *state.Agent) {
			m.resumeRecorded(context.Background(), rec)
		}},
		"a restart's recovery": {state: state.StateExited, start: func(m *Manager, rec *state.Agent) {
			m.resumeRecorded(context.Background(), rec)
		}},
		"a parked agent's adoption": {state: state.StateIdle, parked: true, start: func(m *Manager, rec *state.Agent) {
			m.adoptParked(context.Background(), rec)
		}},
		"an attached agent's adoption": {state: state.StateAttached, start: func(m *Manager, rec *state.Agent) {
			m.adoptAttached(context.Background(), rec)
		}},
		"a dead agent's recovery": {state: state.StateCrashed, start: func(m *Manager, rec *state.Agent) {
			_, ok := m.restoreDead(context.Background(), rec.ID)
			assert.False(t, ok)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			m := bareManager(t, 4)
			m.opts.Logger = slog.New(slog.DiscardHandler)
			m.opts.Clock = clock.NewFake(parkedAt)
			m.opts.State = openState(t, m.opts.Clock)
			m.opts.Harnesses = noHarnesses{}
			m.wire()
			id := ident.AgentID("a1")
			_, err := m.opts.State.Agents.Create(ctx, &state.NewAgent{
				ID: id, Ticket: "T-1", Harness: "claude-code", Driver: "rpc", Pool: state.PoolNormal,
				State: c.state, Reason: "test", TokenHash: strings.Repeat("0", 64),
			})
			require.NoError(t, err)
			require.NoError(t, m.opts.State.Agents.SetConversation(ctx, id, "conv-1", t.TempDir()))
			if c.parked {
				_, err := m.opts.State.Agents.SetState(ctx, &state.Transition{Agent: id, To: c.state, Run: &state.Run{ParkedAt: &parkedAt}})
				require.NoError(t, err)
			}
			rec, err := m.opts.State.Agents.Get(ctx, id)
			require.NoError(t, err)
			require.True(t, m.slots.beginDrain())
			require.Empty(t, m.slots.fence())

			c.start(m, rec)

			_, ok := m.slots.agentOf(id)
			assert.False(t, ok, "nothing the drain would have to stop")
		})
	}
}
