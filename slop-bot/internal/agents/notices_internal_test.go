package agents

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// listed is the tickets there are; with err, they can't be read.
type listed struct {
	ts  []*tickets.Ticket
	err error
}

func (l *listed) List(context.Context, *tickets.Query) (*tickets.TicketPage, error) {
	return &tickets.TicketPage{Tickets: l.ts}, l.err
}

// settling is a settler over a real state.db, with agent a1 on ticket 1.
type settling struct {
	*testing.T
	a      *agent
	st     *state.State
	ticket *tickets.Ticket
	list   *listed
}

func newSettling(t *testing.T) *settling {
	t.Helper()
	a := storedAgent(t)
	tk := &tickets.Ticket{ID: "1", Status: tickets.StatusInProgress}
	x := &settling{T: t, a: a, st: a.mgr().opts.State, ticket: tk, list: &listed{ts: []*tickets.Ticket{tk}}}
	a.mgr().notices.tickets, a.mgr().notices.logger = x.list, slog.New(slog.DiscardHandler)
	a.mgr().notices.state = func(*state.Agent) state.AgentState { return a.status.Load().State }
	return x
}

func (x *settling) tell(kind state.MessageKind, body string) {
	x.Helper()
	_, err := x.st.Messages.Enqueue(x.Context(), &state.NewMessage{From: "a1", To: state.UserParty, Kind: kind, Body: body})
	require.NoError(x, err)
}

func (x *settling) toAgent(kind state.MessageKind) {
	x.Helper()
	_, err := x.st.Messages.Enqueue(x.Context(), &state.NewMessage{From: state.UserParty, To: "a1", Kind: kind, Body: "rename it first"})
	require.NoError(x, err)
}

func (x *settling) inState(st state.AgentState) { x.a.status.Store(&agentfsm.Status{State: st}) }

// unread is what the user's inbox still holds after a settle.
func (x *settling) unread() []string {
	x.Helper()
	x.a.mgr().notices.settle(x.Context())
	msgs, err := x.st.Messages.Unread(x.Context(), state.UserParty)
	require.NoError(x, err)
	out := []string{}
	for _, m := range msgs {
		out = append(out, m.Body)
	}
	return out
}

func TestANoticeOfADecisionIsReadOnceTheDiscussionEnds(t *testing.T) {
	t.Parallel()
	const notice = "ticket 1 needs a decision: `slop-bot discussions`"
	for _, st := range []tickets.Status{tickets.StatusOpen, tickets.StatusInProgress, tickets.StatusCancelled} {
		t.Run(string(st), func(t *testing.T) {
			t.Parallel()
			x := newSettling(t)
			x.ticket.Status = tickets.StatusDiscussion
			x.tell(state.KindSystem, notice)
			assert.Equal(t, []string{notice}, x.unread(), "it waits on the user")
			x.ticket.Status = st
			assert.Empty(t, x.unread())
		})
	}
	t.Run("deleted", func(t *testing.T) {
		t.Parallel()
		x := newSettling(t)
		x.tell(state.KindSystem, notice)
		x.list.ts = nil
		assert.Empty(t, x.unread())
	})
}

func TestANoticeOfAMergeIsReadOnceTheMergeIsOver(t *testing.T) {
	t.Parallel()
	const notice = "ticket 1 is ready to merge (https://example.test/pr/7): `slop-bot tell a1 merge` when it should"
	for name, tc := range map[string]struct {
		end  func(x *settling)
		over bool
	}{
		"still waiting": {func(*settling) {}, false},
		"granted": {func(x *settling) {
			require.NoError(x, x.st.MergeGrants.Grant(x.Context(), "1", state.UserParty, nil))
		}, true},
		"AutoMerge set":   {func(x *settling) { x.ticket.AutoMerge = true }, true},
		"ticket done":     {func(x *settling) { x.ticket.Status = tickets.StatusDone }, true},
		"ticket deleted":  {func(x *settling) { x.list.ts = nil }, true},
		"its agent ended": {func(x *settling) { endAgent(x, "a1") }, true},
		// It is still to say, at its turn's end, that it waits.
		"declared, its turn still running": {func(x *settling) { x.inState(state.StateWorking) }, false},
		"asked something, still waiting":   {func(x *settling) { x.toAgent(state.KindTell) }, false},
		"told to do something else": {func(x *settling) {
			x.toAgent(state.KindTell)
			x.inState(state.StateWorking)
		}, true},
		"only nudged": {func(x *settling) {
			x.toAgent(state.KindNudge)
			x.inState(state.StateWorking)
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			x := newSettling(t)
			x.inState(state.StateWaitingMerge)
			x.tell(state.KindSystem, notice)
			tc.end(x)
			want := []string{notice}
			if tc.over {
				want = []string{}
			}
			assert.Equal(t, want, x.unread())
		})
	}
}

func endAgent(x *settling, id ident.AgentID) {
	x.Helper()
	_, err := x.st.Agents.SetState(x.Context(), &state.Transition{Agent: id, To: state.StateDone})
	require.NoError(x, err)
}

// A closed ask has nothing left to answer, and nor has its reminder; the
// other ask's stay.
func TestAnAskAndItsReminderAreReadOnceItCloses(t *testing.T) {
	t.Parallel()
	x := newSettling(t)
	ctx := t.Context()
	var ids []int64
	for _, q := range []string{"which colour?", "which colour?\nred or blue"} {
		ask, err := x.st.Messages.Ask(ctx, &state.NewAsk{From: "a1", Question: q, Permission: &state.Permission{RequestID: q, Tool: "Bash"}})
		require.NoError(t, err)
		ids = append(ids, ask.ID)
	}
	sweep := x.a.mgr().sweep
	x.a.mgr().cfg().Agents.AskReminderAfter = config.Duration(time.Nanosecond)
	sweep.config = x.a.mgr().cfg()
	sweep.event = func(context.Context, string, ident.AgentID, ident.TicketID, any) {}
	asks, err := x.st.Messages.OpenAsks(ctx)
	require.NoError(t, err)
	for _, ask := range asks {
		sweep.remind(ctx, ask, ask.CreatedAt.Add(time.Hour))
	}
	require.Len(t, x.unread(), 4, "two asks and a reminder of each")

	_, err = x.st.Messages.ClosePermissionAsk(ctx, ids[0], "allowed")
	require.NoError(t, err)
	left := x.unread()
	require.Len(t, left, 2)
	assert.Equal(t, "which colour?\nred or blue", left[0])
	assert.Contains(t, left[1], "> which colour?\n> red or blue")
}

// Only slop-bot's own notices are judged: an agent's words are its own, and
// other notices are about something else.
func TestOtherMessagesStayUnread(t *testing.T) {
	t.Parallel()
	x := newSettling(t)
	x.tell(state.KindTell, "ticket 1 needs a decision: which?")
	x.tell(state.KindSystem, "kept /w/demo (ticket 1), which is ready to merge")
	assert.Len(t, x.unread(), 2)
}

// With the tickets away it can't tell, so the notice stays for later; what
// needs no ticket still settles.
func TestANoticeStaysWhileTheTicketsCantBeRead(t *testing.T) {
	t.Parallel()
	x := newSettling(t)
	const notice = "ticket 1 needs a decision: `slop-bot discussions`"
	x.tell(state.KindSystem, notice)
	x.tell(state.KindSystem, reminderHead+"a1 (ticket 1) asked 1h ago:\n> gone?")
	x.list.err = tickets.ErrUnreachable
	assert.Equal(t, []string{notice}, x.unread())
	x.list.err = nil
	assert.Empty(t, x.unread())
}
