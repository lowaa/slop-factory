package agents

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func TestTakeOverHandsEveryWaitingMessageKindToTheSuccessor(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a := storedAgent(t)
	m := a.mgr()
	st := m.opts.State
	_, err := st.Messages.Ask(ctx, &state.NewAsk{From: a.id, Question: "Which database?"})
	require.NoError(t, err)
	_, err = st.Agents.SetState(ctx, &state.Transition{Agent: a.id, To: state.StateDone, Reason: "test"})
	require.NoError(t, err)
	_, err = st.Agents.Create(ctx, &state.NewAgent{
		ID: "a2", Ticket: a.ticket, HandoverFrom: a.id, Harness: "claude-code", Driver: "test",
		Pool: state.PoolNormal, State: state.StateStarting, Reason: "handover", TokenHash: control.HashToken("token-a2"),
	})
	require.NoError(t, err)

	waiting := []struct {
		kind state.MessageKind
		body string
	}{
		{state.KindTell, "waiting tell"},
		{state.KindSystem, "waiting system notice"},
		{state.KindNudge, "waiting nudge"},
	}
	for _, w := range waiting {
		_, err := st.Messages.Enqueue(ctx, &state.NewMessage{
			From: state.UserParty, To: state.AgentParty(a.id), Kind: w.kind, Body: w.body,
		})
		require.NoError(t, err)
	}
	_, _, err = st.Messages.Answer(ctx, &state.NewMessage{
		From: state.UserParty, To: state.AgentParty(a.id), Body: "waiting answer",
	})
	require.NoError(t, err)

	from, err := st.Agents.Get(ctx, a.id)
	require.NoError(t, err)
	m.opts.Transcripts = &heldRetain{}
	m.takeOver(ctx, from, "a2", &tickets.Ticket{ID: ident.TicketID(a.ticket)}, nil)

	pending, err := st.Messages.Pending(ctx, state.AgentParty("a2"))
	require.NoError(t, err)
	got := make(map[state.MessageKind]string, len(pending))
	for _, msg := range pending {
		got[msg.Kind] = msg.Body
	}
	assert.Equal(t, map[state.MessageKind]string{
		state.KindTell:   "waiting tell",
		state.KindAnswer: "waiting answer",
		state.KindSystem: "waiting system notice",
		state.KindNudge:  "waiting nudge",
	}, got)
	left, err := st.Messages.Pending(ctx, state.AgentParty(a.id))
	require.NoError(t, err)
	assert.Empty(t, left)

	open, err := st.Messages.OpenAsksFrom(ctx, "a2")
	require.NoError(t, err)
	require.Len(t, open, 1)
	assert.Equal(t, "Which database?", open[0].Body)
}

func TestAnEndedSystemNoticeIsQueuedOnceAcrossItsHandover(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a := storedAgent(t)
	m := a.mgr()
	st := m.opts.State
	_, err := st.Agents.SetState(ctx, &state.Transition{Agent: a.id, To: state.StateDone, Reason: "test"})
	require.NoError(t, err)
	_, err = st.Agents.Create(ctx, &state.NewAgent{
		ID: "a2", Ticket: a.ticket, HandoverFrom: a.id, Harness: "claude-code", Driver: "test",
		Pool: state.PoolNormal, State: state.StateStarting, Reason: "handover", TokenHash: control.HashToken("token-a2"),
	})
	require.NoError(t, err)
	const notice = "PR merged for ticket 1"
	require.NoError(t, m.notifySystem(ctx, a.id, notice))
	require.NoError(t, m.notifySystem(ctx, a.id, notice))
	pending, err := st.Messages.Pending(ctx, state.AgentParty(a.id))
	require.NoError(t, err)
	require.Len(t, pending, 1)
	assert.Equal(t, notice, pending[0].Body)

	// The hand-over moves the standing notice to the successor; a repeat
	// addressed to the old agent must not queue another one anywhere.
	_, err = st.Messages.Readdress(ctx, a.id, "a2")
	require.NoError(t, err)
	moved, err := st.Messages.Pending(ctx, state.AgentParty("a2"))
	require.NoError(t, err)
	require.Len(t, moved, 1)
	require.NoError(t, st.Messages.MarkDelivered(ctx, moved[0].ID, state.DeliveryTurn))
	require.NoError(t, m.notifySystem(ctx, a.id, notice))
	require.NoError(t, m.notifySystem(ctx, a.id, notice))
	left, err := st.Messages.Pending(ctx, state.AgentParty(a.id))
	require.NoError(t, err)
	assert.Empty(t, left)
	unread, err := st.Messages.Unread(ctx, state.AgentParty("a2"))
	require.NoError(t, err)
	require.Len(t, unread, 1)
	assert.Equal(t, notice, unread[0].Body)
}

func TestARetryAfterAFailedKickOffKeepsEveryWaitingMessageKind(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a := storedAgent(t)
	m := a.mgr()
	st := m.opts.State
	_, err := st.Messages.Ask(ctx, &state.NewAsk{From: a.id, Question: "Keep the messages?"})
	require.NoError(t, err)
	_, err = st.Agents.SetState(ctx, &state.Transition{Agent: a.id, To: state.StateDone, Reason: "test"})
	require.NoError(t, err)
	_, err = st.Agents.Create(ctx, &state.NewAgent{
		ID: "a2", Ticket: a.ticket, HandoverFrom: a.id, Harness: "claude-code", Driver: "test",
		Pool: state.PoolNormal, State: state.StateWorking, Reason: "handover", TokenHash: control.HashToken("token-a2"),
	})
	require.NoError(t, err)
	for _, w := range []struct {
		kind state.MessageKind
		body string
	}{
		{state.KindTell, "waiting tell"},
		{state.KindSystem, "waiting system notice"},
		{state.KindNudge, "waiting nudge"},
	} {
		_, err := st.Messages.Enqueue(ctx, &state.NewMessage{
			From: state.UserParty, To: state.AgentParty(a.id), Kind: w.kind, Body: w.body,
		})
		require.NoError(t, err)
	}
	_, _, err = st.Messages.Answer(ctx, &state.NewMessage{
		From: state.UserParty, To: state.AgentParty(a.id), Body: "waiting answer",
	})
	require.NoError(t, err)
	// The first kick-off took the messages, then failed and released the agent.
	_, err = st.Messages.Readdress(ctx, a.id, "a2")
	require.NoError(t, err)
	taken, err := st.Messages.Pending(ctx, state.AgentParty("a2"))
	require.NoError(t, err)
	require.Len(t, taken, 4)
	_, err = st.Agents.SetState(ctx, &state.Transition{Agent: "a2", To: state.StateReleased, Reason: "kick-off failed"})
	require.NoError(t, err)

	from, err := m.movedFrom(ctx, ident.TicketID(a.ticket))
	require.NoError(t, err)
	require.NotNil(t, from)
	assert.Equal(t, a.id, from.ID)
	left, err := st.Messages.Pending(ctx, state.AgentParty("a2"))
	require.NoError(t, err)
	assert.Empty(t, left)
	back, err := st.Messages.Pending(ctx, state.AgentParty(a.id))
	require.NoError(t, err)
	require.Len(t, back, 4)
}

func TestReviveEndedQueuesASystemNoticeOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a := storedAgent(t)
	m := a.mgr()
	st := m.opts.State
	_, err := st.Agents.SetState(ctx, &state.Transition{Agent: a.id, To: state.StateDone, Reason: "test"})
	require.NoError(t, err)
	n := ownerNote{
		from: ident.UserPrincipal(), ticket: &tickets.Ticket{ID: ident.TicketID(a.ticket)},
		role: "lead", notice: true, msg: "PR closed for ticket 1",
	}
	require.NoError(t, m.reviveEnded(ctx, n))
	require.NoError(t, m.reviveEnded(ctx, n))
	pending, err := st.Messages.Pending(ctx, state.AgentParty(a.id))
	require.NoError(t, err)
	require.Len(t, pending, 1)
	assert.Equal(t, state.KindSystem, pending[0].Kind)
	assert.Equal(t, n.msg, pending[0].Body)
}
