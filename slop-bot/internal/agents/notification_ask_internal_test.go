package agents

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/briefing"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// handoffLive's untracked-live-agent fallback must reach the agent without
// answering its open ask to the user.
func TestHandoffLiveToAnUntrackedAgentLeavesItsAskOpen(t *testing.T) {
	t.Parallel()
	a := storedAgent(t)
	m := a.mgr()
	ctx := t.Context()
	_, ok := m.agentOf(a.id)
	require.False(t, ok, "the agent is not tracked in the manager's slots")
	_, err := m.opts.State.Messages.Ask(ctx, &state.NewAsk{From: a.id, Question: "CSV or XLSX?"})
	require.NoError(t, err)
	live, err := m.opts.State.Agents.Get(ctx, a.id)
	require.NoError(t, err)

	require.NoError(t, m.handoffLive(ctx, live, briefing.RoleDev, "The reviewer requested changes"))

	asks, err := m.opts.State.Messages.OpenAsksFrom(ctx, a.id)
	require.NoError(t, err)
	require.Len(t, asks, 1, "the hand-over leaves the ask open")
	log, err := m.opts.State.Messages.Log(ctx, &state.LogQuery{Party: state.AgentParty(a.id), Limit: 100})
	require.NoError(t, err)
	answers, body := 0, ""
	for _, msg := range log {
		if msg.Kind == state.KindAnswer {
			answers++
		}
		if strings.Contains(msg.Body, "The reviewer requested changes") {
			body = msg.Body
		}
	}
	assert.Zero(t, answers, "the hand-over records no answer")
	assert.Contains(t, body, "The reviewer requested changes", "the message still reaches the agent")

	_, err = m.Tell(ctx, ident.UserPrincipal(), string(a.id), "CSV", false)
	require.NoError(t, err)
	asks, err = m.opts.State.Messages.OpenAsksFrom(ctx, a.id)
	require.NoError(t, err)
	assert.Empty(t, asks, "a genuine user tell answers it")
}

func TestNotifyLiveOrHandoffOnlyAnswersAPersonsMessage(t *testing.T) {
	t.Parallel()
	a := storedAgent(t)
	m := a.mgr()
	ctx := t.Context()
	_, err := m.opts.State.Messages.Ask(ctx, &state.NewAsk{From: a.id, Question: "CSV or XLSX?"})
	require.NoError(t, err)
	live, err := m.opts.State.Agents.Get(ctx, a.id)
	require.NoError(t, err)

	require.NoError(t, m.notifyLiveOrHandoff(ctx, live, ownerNote{
		from: ident.UserPrincipal(), msg: "The user approved the epic",
	}))
	asks, err := m.opts.State.Messages.OpenAsksFrom(ctx, a.id)
	require.NoError(t, err)
	require.Len(t, asks, 1, "slop-bot's approval notice leaves the ask open")

	require.NoError(t, m.notifyLiveOrHandoff(ctx, live, ownerNote{
		from: ident.UserPrincipal(), msg: "use the new schema", answers: true,
	}))
	asks, err = m.opts.State.Messages.OpenAsksFrom(ctx, a.id)
	require.NoError(t, err)
	assert.Empty(t, asks, "a person's comment answers it")
}

func TestReviveOverLiveOnlyAnswersAPersonsMessage(t *testing.T) {
	t.Parallel()
	m := storedAgent(t).mgr()
	ctx := t.Context()
	_, err := m.opts.State.Agents.Create(ctx, &state.NewAgent{
		ID: "a2", Ticket: "2", Harness: "claude-code", Driver: "test", Pool: state.PoolDev,
		State: state.StateWorking, Reason: "test", TokenHash: control.HashToken("a2"),
	})
	require.NoError(t, err)
	_, err = m.opts.State.Messages.Ask(ctx, &state.NewAsk{From: "a2", Question: "CSV or XLSX?"})
	require.NoError(t, err)
	live, err := m.opts.State.Agents.Get(ctx, "a2")
	require.NoError(t, err)

	require.NoError(t, m.reviveOverLive(ctx, live, ownerNote{
		from: ident.UserPrincipal(), role: briefing.RoleDev, msg: "The user requested changes",
	}))
	asks, err := m.opts.State.Messages.OpenAsksFrom(ctx, "a2")
	require.NoError(t, err)
	require.Len(t, asks, 1, "the hand-over leaves the ask open")

	require.NoError(t, m.reviveOverLive(ctx, live, ownerNote{
		from: ident.UserPrincipal(), role: briefing.RoleDev, msg: "use the new schema", answers: true,
	}))
	asks, err = m.opts.State.Messages.OpenAsksFrom(ctx, "a2")
	require.NoError(t, err)
	assert.Empty(t, asks, "a person's comment answers it")
}
