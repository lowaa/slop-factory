package state_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/ident"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

// An agent's activity is its newest conversation event and its newest
// tool: what slop-bot logs about it (state changes, nudges) isn't the
// agent doing anything.
func TestActivityIsTheNewestConversationEventAndTool(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	add := func(agent ident.AgentID, typ, payload string) {
		t.Helper()
		_, err := f.Events.Append(ctx, &state.NewEvent{Type: state.EventType(typ), Agent: agent, Payload: json.RawMessage(payload)})
		require.NoError(t, err)
	}
	add("t1-a", "harness.tool_started", `{"tool":"Read"}`)
	f.clock.Advance(time.Minute)
	add("t1-a", "harness.tool_started", `{"tool":"Bash"}`)
	f.clock.Advance(time.Minute)
	add("t1-a", "harness.text", `{"text":"done"}`)
	f.clock.Advance(time.Minute)
	add("t1-a", "agent.state", `{"from":"working","to":"idle"}`)
	add("t1-a", "agent.nudged", `{"nudge":1}`)
	add("t2-b", "harness.turn_started", `{}`)

	got, err := f.Events.Activity(ctx, []ident.AgentID{"t1-a", "t2-b", "t3-silent"})
	require.NoError(t, err)
	assert.Equal(t, map[ident.AgentID]state.Activity{
		"t1-a": {LastEventAt: t0.Add(2 * time.Minute), LastTool: "Bash"},
		"t2-b": {LastEventAt: t0.Add(3 * time.Minute)},
	}, got, "an agent that has said nothing has no entry")

	none, err := f.Events.Activity(ctx, nil)
	require.NoError(t, err)
	assert.Empty(t, none)
}
