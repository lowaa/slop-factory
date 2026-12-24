package daemon

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/testwait"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/doctor"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// attentionOf is what the user's status says needs them.
func attentionOf(t *testing.T, s *started) *api.Attention {
	t.Helper()
	st, err := control.Call(t.Context(), s.user, api.StatusRoute, nil)
	require.NoError(t, err)
	require.NotNil(t, st.Attention, "the user's status says what needs them")
	return st.Attention
}

func TestNothingNeedsAttentionOnAQuietDaemon(t *testing.T) {
	t.Parallel()
	a := attentionOf(t, startAgentDaemon(t))
	assert.Zero(t, a.Count)
	assert.Empty(t, a.Items)
	assert.Zero(t, a.UnreadCount)
	assert.Empty(t, a.Unread)
	assert.Empty(t, a.PutOff)
}

func TestOpenQuestionsAndPermissionAsksNeedAttention(t *testing.T) {
	t.Parallel()
	s := startAgentDaemon(t)
	ctx := t.Context()
	msgs := s.d.state.Messages
	q, err := msgs.Ask(ctx, &state.NewAsk{From: "a1", Question: "Which colour?\nBlue or red."})
	require.NoError(t, err)
	p, err := msgs.Ask(ctx, &state.NewAsk{From: "a1", Question: "Tool", Permission: &state.Permission{
		RequestID: "r", Tool: "Bash", Input: []byte(`{"command":"echo secret"}`), Cwd: "/w"}})
	require.NoError(t, err)
	a := attentionOf(t, s)
	assert.Equal(t, 2, a.Count)
	require.Len(t, a.Items, 2)
	assert.Equal(t, api.AttentionItem{Kind: "question", Count: 1, Agent: "a1", Ticket: s.ticket, Ask: q.ID,
		Text: "Which colour?\nBlue or red.", Since: q.CreatedAt}, a.Items[0])
	assert.Equal(t, "permission", a.Items[1].Kind)
	assert.Equal(t, p.ID, a.Items[1].Ask)
	assert.Equal(t, "permission to run Bash", a.Items[1].Text, "the call's input is for `asks` to show")
}

func TestATicketInDiscussionNeedsAttention(t *testing.T) {
	t.Parallel()
	s := startAgentDaemon(t)
	_, err := s.d.tickets.Update(t.Context(), ident.UserPrincipal(), ident.TicketID(s.ticket),
		&tickets.TicketChange{Status: new(tickets.StatusDiscussion), Comment: new("**Discussion:** which?")})
	require.NoError(t, err)

	a := attentionOf(t, s)
	assert.Equal(t, 1, a.Count)
	require.Len(t, a.Items, 1)
	assert.Equal(t, "discussion", a.Items[0].Kind)
	assert.Equal(t, s.ticket, a.Items[0].Ticket)
	assert.Equal(t, "t", a.Items[0].Text)
}

// A merge waits on the user only while its ticket has neither AutoMerge nor
// their go-ahead.
func TestAMergeWaitingForTheUsersGoAheadNeedsAttention(t *testing.T) {
	t.Parallel()
	s := startAgentDaemon(t)
	ctx := t.Context()
	_, err := s.d.state.Agents.SetState(ctx, &state.Transition{Agent: "a1", To: state.StateWaitingMerge})
	require.NoError(t, err)

	a := attentionOf(t, s)
	require.Len(t, a.Items, 1)
	assert.Equal(t, api.AttentionItem{Kind: "merge", Count: 1, Agent: "a1", Ticket: s.ticket, Text: "t", Since: a.Items[0].Since}, a.Items[0])
	assert.False(t, a.Items[0].Since.IsZero())

	require.NoError(t, s.d.state.MergeGrants.Grant(ctx, ident.TicketID(s.ticket), state.UserParty, nil))
	assert.Empty(t, attentionOf(t, s).Items, "granted: it is the agent's to merge")
	require.NoError(t, s.d.state.MergeGrants.Revoke(ctx, ident.TicketID(s.ticket)))
	_, err = s.d.tickets.Update(ctx, ident.UserPrincipal(), ident.TicketID(s.ticket), &tickets.TicketChange{AutoMerge: new(true)})
	require.NoError(t, err)
	assert.Empty(t, attentionOf(t, s).Items, "AutoMerge: it merges itself")
}

// The user's unread messages, asks aside, are beside what needs them and not
// counted with it. A notice told again and again is one item. Reading status
// leaves them all unread.
func TestUnreadMessagesAreCountedApartAndStayUnread(t *testing.T) {
	t.Parallel()
	s := startAgentDaemon(t)
	ctx := t.Context()
	msgs := s.d.state.Messages
	send := func(from state.Party, kind state.MessageKind, body string) int64 {
		t.Helper()
		m, err := msgs.Enqueue(ctx, &state.NewMessage{From: from, To: state.UserParty, Kind: kind, Body: body})
		require.NoError(t, err)
		return m.ID
	}
	tell := send("a1", state.KindTell, "done the first half")
	stalled := "agent a1 (ticket 1) keeps stopping without saying why: it's stalled."
	stalls := []int64{send("a1", state.KindSystem, stalled), send("a1", state.KindSystem, stalled)}
	kept := send("a1", state.KindSystem, "kept /w/demo (ticket 1), which holds work: unpushed.")
	stalls = append(stalls, send("a1", state.KindSystem, stalled))
	tellAgain := send("a1", state.KindTell, "done the first half")
	ours := send(state.UserParty, state.KindSystem, "ticket 9 won't be scheduled: no such harness")
	_, err := msgs.Ask(ctx, &state.NewAsk{From: "a1", Question: "Which colour?"})
	require.NoError(t, err)
	reminder := send("a1", state.KindSystem, "Reminder: agent a1 is still waiting for an answer:\n> Which colour?\n`slop-bot asks` lists the open questions")
	before, err := msgs.Unread(ctx, state.UserParty)
	require.NoError(t, err)

	a := attentionOf(t, s)
	assert.Equal(t, 1, a.Count, "the question")
	require.Len(t, a.Items, 1)
	assert.Equal(t, 8, a.UnreadCount)
	var got [][]int64
	for _, it := range a.Unread {
		assert.Equal(t, "message", it.Kind)
		assert.Equal(t, len(it.Messages), it.Count)
		got = append(got, it.Messages)
	}
	assert.Equal(t, [][]int64{{tell}, stalls, {kept}, {tellAgain}, {ours}, {reminder}}, got,
		"repeated notices are one item; tells, and notices that differ, are each their own")
	assert.Equal(t, "a1", a.Unread[1].Agent)
	assert.Equal(t, s.ticket, a.Unread[1].Ticket)
	assert.Equal(t, stalled, a.Unread[1].Text)
	assert.Empty(t, a.Unread[4].Agent, "slop-bot's own notice is no agent's")
	assert.Equal(t, "Reminder: agent a1 is still waiting for an answer:", a.Unread[5].Text, "only the first line: it quotes the ask below")

	_ = attentionOf(t, s)
	after, err := msgs.Unread(ctx, state.UserParty)
	require.NoError(t, err)
	assert.Equal(t, before, after, "reading status reads no message")
}

// What needs the user is theirs: an agent's status has no attention at all,
// not an empty one.
func TestAnAgentsStatusHasNoAttention(t *testing.T) {
	t.Parallel()
	s := startAgentDaemon(t)
	ctx := context.Background()
	_, err := s.d.state.Messages.Enqueue(ctx, &state.NewMessage{From: "a1", To: state.UserParty, Kind: state.KindTell, Body: "news"})
	require.NoError(t, err)
	require.Equal(t, 1, attentionOf(t, s).UnreadCount)

	st, err := control.Call(ctx, s.agent, api.StatusRoute, nil)
	require.NoError(t, err)
	assert.Nil(t, st.Attention)
	assert.NotEmpty(t, st.Agents, "the rest of status is the agent's to read")
}

// A stalled agent is one item, however many times its stall was told: its
// unread stall notices are its own, not counted again as messages.
func TestAStalledAgentNeedsAttentionOnce(t *testing.T) {
	t.Parallel()
	s := startAgentDaemon(t)
	ctx := t.Context()
	_, err := s.d.state.Agents.SetState(ctx, &state.Transition{Agent: "a1", To: state.StateStalled})
	require.NoError(t, err)
	notice := func(body string) int64 {
		t.Helper()
		m, err := s.d.state.Messages.Enqueue(ctx, &state.NewMessage{From: "a1", To: state.UserParty, Kind: state.KindSystem, Body: body})
		require.NoError(t, err)
		return m.ID
	}
	stalled := "agent a1 (ticket " + s.ticket + ") keeps stopping without saying why: it's stalled."
	first, second := notice(stalled), notice(stalled)
	quiet := notice("agent a1 (ticket " + s.ticket + ") has gone quiet for 15m mid-turn: look")
	other := notice("kept /w/demo (ticket " + s.ticket + "), which holds work: unpushed.")

	a := attentionOf(t, s)
	require.Len(t, a.Items, 1)
	assert.Equal(t, api.AttentionItem{Kind: "stalled", Count: 1, Agent: "a1", Ticket: s.ticket, Messages: []int64{first, second, quiet},
		Text: "agent a1 (ticket " + s.ticket + ") has gone quiet for 15m mid-turn: look", Since: a.Items[0].Since}, a.Items[0])
	require.Len(t, a.Unread, 1)
	assert.Equal(t, []int64{other}, a.Unread[0].Messages, "a notice that isn't of the stall is a message")
	assert.Equal(t, 1, a.Count)

	_, err = s.d.state.Agents.SetState(ctx, &state.Transition{Agent: "a1", To: state.StateIdle})
	require.NoError(t, err)
	a = attentionOf(t, s)
	assert.Zero(t, a.Count)
	assert.Equal(t, 4, a.UnreadCount, "moved on: its unread notices count as messages again")
	require.Len(t, a.Unread, 3, "the repeated one is one item")
	assert.Equal(t, []int64{first, second}, a.Unread[0].Messages)
	assert.Equal(t, "message", a.Unread[0].Kind)
}

// An agent-filed ticket no one has taken needs the user; one they've
// assigned, or their own, doesn't.
func TestAnUnassignedAgentFiledTicketNeedsAttention(t *testing.T) {
	t.Parallel()
	s := startAgentDaemon(t)
	ctx := t.Context()
	filed, err := control.Call(ctx, s.agent, api.CreateTicketRoute, &api.NewTicket{Title: "follow-up"})
	require.NoError(t, err)
	taken, err := control.Call(ctx, s.agent, api.CreateTicketRoute, &api.NewTicket{Title: "taken", BlockedOn: []string{filed.ID}})
	require.NoError(t, err)
	// Open and blocked, assigning it starts no agent: one that failed to
	// start would be another thing to tell the user of.
	_, err = control.Call(ctx, s.user, api.UpdateTicketRoute, &api.TicketChange{Status: new("open")}, control.Params(taken.ID))
	require.NoError(t, err)
	_, err = control.Call(ctx, s.user, api.AssignRoute, &api.Assign{Assignee: "me"}, control.Params(taken.ID))
	require.NoError(t, err)
	_, err = control.Call(ctx, s.user, api.CreateTicketRoute, &api.NewTicket{Title: "the user's own"})
	require.NoError(t, err)

	a := attentionOf(t, s)
	require.Len(t, a.Items, 1)
	assert.Equal(t, "unassigned", a.Items[0].Kind)
	assert.Equal(t, filed.ID, a.Items[0].Ticket)
	assert.Equal(t, "follow-up", a.Items[0].Text)
}

// "Not now" takes an agent-filed ticket off the count and into a list of its
// own, until the user takes it back.
func TestATicketPutOffNeedsNoAttention(t *testing.T) {
	t.Parallel()
	s := startAgentDaemon(t)
	ctx := t.Context()
	filed, err := control.Call(ctx, s.agent, api.CreateTicketRoute, &api.NewTicket{Title: "follow-up"})
	require.NoError(t, err)
	putOff := func(on bool, reason string) {
		t.Helper()
		got, err := control.Call(ctx, s.user, api.UpdateTicketRoute, &api.TicketChange{PutOff: &on, PutOffReason: reason}, control.Params(filed.ID))
		require.NoError(t, err)
		assert.Equal(t, on, got.PutOff)
		assert.Equal(t, reason, got.PutOffReason)
	}
	putOff(true, "after the release")
	a := attentionOf(t, s)
	assert.Zero(t, a.Count)
	assert.Empty(t, a.Items)
	require.Len(t, a.PutOff, 1)
	assert.Equal(t, api.AttentionItem{Kind: "put_off", Count: 1, Ticket: filed.ID, Text: "follow-up", Reason: "after the release",
		Since: a.PutOff[0].Since}, a.PutOff[0])

	putOff(false, "")
	a = attentionOf(t, s)
	assert.Equal(t, 1, a.Count)
	assert.Empty(t, a.PutOff)

	_, err = control.Call(ctx, s.agent, api.UpdateTicketRoute, &api.TicketChange{PutOff: new(true)}, control.Params(filed.ID))
	assert.Equal(t, http.StatusForbidden, errStatus(t, err), "the user's to say")
}

// The user's answer settles the notice, without their having read it.
func TestResolvingADiscussionSettlesItsNotice(t *testing.T) {
	t.Parallel()
	s := startAgentDaemon(t)
	ctx := t.Context()
	_, err := s.d.tickets.Update(ctx, ident.UserPrincipal(), ident.TicketID(s.ticket), &tickets.TicketChange{Status: new(tickets.StatusDiscussion)})
	require.NoError(t, err)
	_, err = s.d.state.Messages.Enqueue(ctx, &state.NewMessage{From: "a1", To: state.UserParty, Kind: state.KindSystem,
		Body: "ticket " + s.ticket + " needs a decision: `slop-bot discussions`"})
	require.NoError(t, err)
	require.Equal(t, 1, attentionOf(t, s).UnreadCount)

	_, err = s.d.tickets.Update(ctx, ident.UserPrincipal(), ident.TicketID(s.ticket), &tickets.TicketChange{Status: new(tickets.StatusOpen)})
	require.NoError(t, err)
	testwait.Until(t, "the resolved discussion's message to leave the unread count", func() bool { return attentionOf(t, s).UnreadCount == 0 })
}

// The daemon checks the machine as it starts, and each failing check needs
// the user, until it passes. A warning doesn't.
func TestAFailingCheckOfTheMachineNeedsAttention(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemon(t, p)
	ran := make(chan struct{}, 1)
	var fixed atomic.Bool
	d.opts.Doctor = func(context.Context) *doctor.Report {
		select {
		case ran <- struct{}{}:
		default:
		}
		r := &doctor.Report{Results: []doctor.Result{
			{Group: "harness codex", Name: "version", Level: doctor.Warn, Detail: "newer than tested"},
			{Group: "harness codex", Name: "signed in", Level: doctor.Fail, Detail: "not signed in", Fix: "codex login"},
		}}
		if fixed.Load() {
			r.Results = r.Results[:1]
		}
		return r
	}
	run(t, d, p)
	s := &started{d: d, user: userClient(p)}
	<-ran // the daemon's own run, at start
	// One of the test's own, so that a result has been kept.
	require.NoError(t, d.checks.Tick(t.Context()))

	a := attentionOf(t, s)
	assert.Equal(t, 1, a.Count)
	require.Len(t, a.Items, 1)
	assert.Equal(t, api.AttentionItem{Kind: "doctor", Count: 1, Check: "harness codex, signed in", Text: "not signed in",
		Since: a.Items[0].Since}, a.Items[0])
	assert.False(t, a.Items[0].Since.IsZero())

	fixed.Store(true)
	require.NoError(t, d.checks.Tick(t.Context()))
	assert.Empty(t, attentionOf(t, s).Items)
}
