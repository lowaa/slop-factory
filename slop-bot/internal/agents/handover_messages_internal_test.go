package agents

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func TestTakeOverHandsWaitingTicketMessagesToTheSuccessor(t *testing.T) {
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

	for _, w := range []struct {
		kind          state.MessageKind
		body          string
		followsTicket bool
	}{
		{state.KindTell, "waiting tell", false},
		{state.KindSystem, "waiting ticket notice", true},
		{state.KindNudge, "waiting nudge", false},
		{state.KindSystem, "your turn failed", false},
	} {
		_, err := st.Messages.Enqueue(ctx, &state.NewMessage{
			From: state.UserParty, To: state.AgentParty(a.id), Kind: w.kind, Body: w.body, FollowsTicket: w.followsTicket,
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
	got := make([]string, 0, len(pending))
	for _, msg := range pending {
		got = append(got, string(msg.Kind)+":"+msg.Body)
	}
	assert.ElementsMatch(t, []string{
		"tell:waiting tell", "answer:waiting answer", "system:waiting ticket notice",
	}, got)
	left, err := st.Messages.Pending(ctx, state.AgentParty(a.id))
	require.NoError(t, err)
	leftBodies := make([]string, 0, len(left))
	for _, msg := range left {
		leftBodies = append(leftBodies, msg.Body)
	}
	assert.ElementsMatch(t, []string{"waiting nudge", "your turn failed"}, leftBodies)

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
	assert.True(t, pending[0].FollowsTicket)

	// The hand-over moves the queued notice to the successor; a repeat
	// addressed to the old agent must not queue another one anywhere.
	_, err = st.Messages.Readdress(ctx, a.id, "a2")
	require.NoError(t, err)
	moved, err := st.Messages.Pending(ctx, state.AgentParty("a2"))
	require.NoError(t, err)
	require.Len(t, moved, 1)
	require.NoError(t, m.notifySystem(ctx, a.id, notice))
	left, err := st.Messages.Pending(ctx, state.AgentParty(a.id))
	require.NoError(t, err)
	assert.Empty(t, left)
	unread, err := st.Messages.Unread(ctx, state.AgentParty("a2"))
	require.NoError(t, err)
	require.Len(t, unread, 1)
	assert.Equal(t, notice, unread[0].Body)
}

// A notice the agent has already been given is history. The same words again
// are news: a PR that is closed, reopened and closed again, say.
func TestTheSameNoticeAfterItWasDeliveredIsQueuedAgain(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a := storedAgent(t)
	m := a.mgr()
	rec, err := m.opts.State.Agents.Get(ctx, a.id)
	require.NoError(t, err)
	queued, err := m.enqueuePendingNoticeOnce(ctx, rec, a.id, "PR closed for ticket 2")
	require.NoError(t, err)
	require.True(t, queued)
	pending, err := m.opts.State.Messages.Pending(ctx, state.AgentParty(a.id))
	require.NoError(t, err)
	require.Len(t, pending, 1)
	require.NoError(t, m.opts.State.Messages.MarkDelivered(ctx, pending[0].ID, state.DeliveryInbox))

	queued, err = m.enqueuePendingNoticeOnce(ctx, rec, a.id, "PR closed for ticket 2")
	require.NoError(t, err)
	assert.True(t, queued, "the second close is lost")
}

func TestARetryAfterAFailedKickOffKeepsWaitingTicketMessages(t *testing.T) {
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
		kind          state.MessageKind
		body          string
		followsTicket bool
	}{
		{state.KindTell, "waiting tell", false},
		{state.KindSystem, "waiting ticket notice", true},
		{state.KindNudge, "waiting nudge", false},
		{state.KindSystem, "your turn failed", false},
	} {
		_, err := st.Messages.Enqueue(ctx, &state.NewMessage{
			From: state.UserParty, To: state.AgentParty(a.id), Kind: w.kind, Body: w.body, FollowsTicket: w.followsTicket,
		})
		require.NoError(t, err)
	}
	_, _, err = st.Messages.Answer(ctx, &state.NewMessage{
		From: state.UserParty, To: state.AgentParty(a.id), Body: "waiting answer",
	})
	require.NoError(t, err)
	// The first kick-off took the ticket's messages, then failed and released
	// the agent. Agent-scoped notices stay with the ended predecessor.
	_, err = st.Messages.Readdress(ctx, a.id, "a2")
	require.NoError(t, err)
	taken, err := st.Messages.Pending(ctx, state.AgentParty("a2"))
	require.NoError(t, err)
	require.Len(t, taken, 3)
	stayed, err := st.Messages.Pending(ctx, state.AgentParty(a.id))
	require.NoError(t, err)
	require.Len(t, stayed, 2)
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
	require.Len(t, back, 5)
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
	assert.True(t, pending[0].FollowsTicket)
	assert.Equal(t, n.msg, pending[0].Body)
}

// A successor recorded between the read of the ticket's last agent and the
// queueing of a message for it has taken over the messages already: the
// late one goes on to it.
func TestReviveEndedFollowsASuccessorRecordedMeanwhile(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name           string
		notice         bool
		state, endedAt string
		movedTo        string // the successor's own revival
	}{
		{name: "a comment, to a live one", state: "working", endedAt: "NULL"},
		{name: "a notice, to a live one", notice: true, state: "working", endedAt: "NULL"},
		{name: "a comment, to one that ended too", state: "done", endedAt: "9999999999999", movedTo: "codex"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			path := filepath.Join(t.TempDir(), "state.db")
			a := storedAgentAt(t, path)
			m := a.mgr()
			st := m.opts.State
			_, err := st.Agents.SetState(ctx, &state.Transition{Agent: a.id, To: state.StateDone, Reason: "test"})
			require.NoError(t, err)
			// The queueing itself lets the successor in, at the one moment
			// that loses the message.
			require.NoError(t, sqlitex.WriteFile(ctx, path, func(ctx context.Context, q sqlitex.Q) error {
				_, err := q.NewRaw(fmt.Sprintf(`CREATE TRIGGER successor BEFORE INSERT ON messages WHEN NEW.recipient = '%s' BEGIN
					INSERT INTO agents (id, ticket_id, harness, driver, pool, state, state_since, token_hash, created_at, ended_at)
					VALUES ('a2', '%s', 'codex', 'test', 'normal', '%s', 0, '%s', 9999999999999, %s);
					END`, state.AgentParty(a.id), a.ticket, tc.state, control.HashToken("token-a2"), tc.endedAt)).Exec(ctx)
				return err
			}))

			require.NoError(t, m.reviveEnded(ctx, ownerNote{
				from: ident.UserPrincipal(), ticket: &tickets.Ticket{ID: a.ticket}, role: "dev", notice: tc.notice, msg: "look at this",
			}))

			left, err := st.Messages.Pending(ctx, state.AgentParty(a.id))
			require.NoError(t, err)
			assert.Empty(t, left, "nothing stays with the agent that ended first")
			got, err := st.Messages.Pending(ctx, state.AgentParty("a2"))
			require.NoError(t, err)
			require.Len(t, got, 1)
			assert.Equal(t, "look at this", got[0].Body)
			first, err := st.Agents.Get(ctx, a.id)
			require.NoError(t, err)
			assert.Empty(t, first.MovedTo.Harness, "its successor is there already")
			next, err := st.Agents.Get(ctx, "a2")
			require.NoError(t, err)
			assert.Equal(t, tc.movedTo, next.MovedTo.Harness)
		})
	}
}
