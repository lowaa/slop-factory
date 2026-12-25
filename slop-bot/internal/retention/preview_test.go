package retention_test

import (
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	_ "github.com/lowaa/slop-factory/harness/builtin"
	"github.com/lowaa/slop-factory/harness/transcript"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/slop-bot/internal/retention"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/state/statetest"
	"github.com/lowaa/slop-factory/slop-bot/internal/transcript/store"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/local"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

const day = 24 * time.Hour

type fixture struct {
	t   *testing.T
	p   *paths.Paths
	clk *clock.Fake
	cfg *config.Config
	sys *local.System
	st  *state.State
}

func setup(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	cfg, err := config.Parse(nil, dir, dir)
	require.NoError(t, err)
	f := &fixture{t: t, p: &paths.Paths{Data: paths.Dir{Path: dir}, State: paths.Dir{Path: dir}}, clk: clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)), cfg: cfg}
	f.open()
	return f
}

func (f *fixture) open() {
	log := slog.New(slog.DiscardHandler)
	statetest.Seed(f.t, f.p)
	st, err := state.Open(f.t.Context(), &state.Options{Path: f.p.StateDB(), Clock: f.clk, Logger: log})
	require.NoError(f.t, err)
	f.t.Cleanup(func() { _ = st.Close() })
	sys, err := local.Open(f.t.Context(), &local.Options{Path: f.p.TicketsDB(), Clock: f.clk, Logger: log})
	require.NoError(f.t, err)
	f.t.Cleanup(func() { _ = sys.Close() })
	f.sys, f.st = sys, st
}

func (f *fixture) create() ident.TicketID {
	tk, err := f.sys.Create(f.t.Context(), ident.UserPrincipal(), &tickets.NewTicket{Title: "private"})
	require.NoError(f.t, err)
	return tk.ID
}

func (f *fixture) move(id ident.TicketID, to tickets.Status) {
	ch := &tickets.TicketChange{Status: &to}
	if to == tickets.StatusCancelled {
		ch.Dependents = &tickets.DependentsDecision{Choice: tickets.DependentsKeepBlocked}
	}
	_, err := f.sys.Update(f.t.Context(), ident.UserPrincipal(), id, ch)
	require.NoError(f.t, err)
}

func (f *fixture) agent(id ident.TicketID) ident.AgentID {
	a := ident.AgentID("t" + string(id) + "-aaaaaa")
	_, err := f.st.Agents.Create(f.t.Context(), &state.NewAgent{ID: a, Ticket: id, Harness: "fake", Driver: "rpc", Pool: state.PoolNormal, State: state.StateStarting, TokenHash: control.HashToken(string(a))})
	require.NoError(f.t, err)
	return a
}

func (f *fixture) end(a ident.AgentID, to state.AgentState) {
	_, err := f.st.Agents.SetState(f.t.Context(), &state.Transition{Agent: a, To: to})
	require.NoError(f.t, err)
}

func (f *fixture) preview() *retention.Preview {
	plan, err := retention.Inspect(f.t.Context(), f.p, f.cfg, f.clk.Now())
	require.NoError(f.t, err)
	return plan
}

func TestLinkedLifetime(t *testing.T) {
	t.Parallel()
	f := setup(t)
	ctx := t.Context()
	id := f.create()
	f.move(id, tickets.StatusOpen)
	f.move(id, tickets.StatusInProgress)
	_, err := f.sys.Comment(ctx, ident.UserPrincipal(), id, "private comment")
	require.NoError(t, err)
	a := f.agent(id)
	archive, err := store.NewArchive(&store.ArchiveOptions{Dir: f.p.TranscriptsDir(), Index: f.st.Transcripts, Clock: f.clk, Retain: day})
	require.NoError(t, err)
	require.NoError(t, archive.Keep(ctx, a, id, []transcript.Entry{{Kind: transcript.User, Text: "private"}}))
	_, err = f.st.Events.Append(ctx, &state.NewEvent{Type: "text", Agent: a})
	require.NoError(t, err)
	_, err = f.st.Events.Append(ctx, &state.NewEvent{Type: "ticket", Ticket: id})
	require.NoError(t, err)
	_, err = f.st.Events.Append(ctx, &state.NewEvent{Type: "system"})
	require.NoError(t, err)
	require.NoError(t, f.st.MergeGrants.Grant(ctx, id, state.UserParty, nil))
	for _, m := range []*state.NewMessage{
		{From: state.UserParty, To: state.AgentParty(a), Kind: state.KindTell, Body: "hello"},
		{From: state.AgentParty(a), To: state.UserParty, Kind: state.KindTell, Body: "hi"},
	} {
		msg, err := f.st.Messages.Enqueue(ctx, m)
		require.NoError(t, err)
		require.NoError(t, f.st.Messages.MarkDelivered(ctx, msg.ID, state.DeliveryTurn))
	}
	f.end(a, state.StateDone)
	f.clk.Advance(101 * day)
	_, err = f.st.Events.Append(ctx, &state.NewEvent{Type: "system"})
	require.NoError(t, err)
	out := f.preview()
	require.Len(t, out.Tickets, 1)
	assert.Equal(t, "active", out.Tickets[0].Hold)
	assert.EqualValues(t, 2, out.UnlinkedEvents)
	assert.EqualValues(t, 1, out.ExpiredEvents, "only the event older than its window")
	assert.Empty(t, out.Unresolved, "every message, event and copy has its ticket")
	for _, key := range []string{"comments", "transcripts", "agents", "merge_grants"} {
		assert.EqualValues(t, 1, out.Tickets[0].Records[key], key)
	}
	assert.EqualValues(t, 2, out.Tickets[0].Records["history"])
	assert.EqualValues(t, 2, out.Tickets[0].Records["events"], "those of its agent and those of the ticket itself")
	assert.EqualValues(t, 2, out.Tickets[0].Records["messages"], "to and from its agent")
	f.move(id, tickets.StatusDone)
	f.clk.Advance(90*day - time.Nanosecond)
	assert.False(t, f.preview().Tickets[0].Eligible)
	f.clk.Advance(time.Nanosecond)
	before := f.preview()
	assert.True(t, before.Tickets[0].Eligible)
	_, err = archive.Load(ctx, a)
	require.NoError(t, err)
	require.NoError(t, f.st.Close())
	require.NoError(t, f.sys.Close())
	f.open()
	assert.Equal(t, before, f.preview())
	f.move(id, tickets.StatusOpen)
	assert.False(t, f.preview().Tickets[0].Eligible)
	f.clk.Advance(day)
	f.move(id, tickets.StatusCancelled)
	assert.Equal(t, f.clk.Now().Add(90*day), f.preview().Tickets[0].Deadline)
	f.clk.Advance(90 * day)
	assert.True(t, f.preview().Tickets[0].Eligible)
	f.cfg.Retention.Messages = 0
	assert.Equal(t, "indefinite", f.preview().Tickets[0].Hold)
	f.cfg.Retention.Events = 0
	forever := f.preview()
	assert.EqualValues(t, 2, forever.UnlinkedEvents)
	assert.Zero(t, forever.ExpiredEvents, "unlinked events are kept for ever with no window")
}

func TestADebtRecordedAndPaidDownByATicketIsCountedTwice(t *testing.T) {
	t.Parallel()
	f := setup(t)
	ctx := t.Context()
	id := f.create()
	debt, _, err := f.st.Debts.Add(ctx, &state.NewDebt{RecordedBy: id, Repo: "repo", Body: "issue"}, func(*state.NewDebt, []state.Debt) *state.Debt { return nil })
	require.NoError(t, err)
	require.NoError(t, f.st.Debts.Link(ctx, []int64{debt.ID}, id))
	f.move(id, tickets.StatusCancelled)
	f.clk.Advance(100 * day)
	g := f.preview().Tickets[0]
	assert.Equal(t, "debt", g.Hold)
	assert.EqualValues(t, 2, g.Records["debt"])
}

func TestHoldsAndReferences(t *testing.T) {
	t.Parallel()
	f := setup(t)
	ctx := t.Context()
	holds := map[ident.TicketID]string{}
	for _, reason := range []string{"live", "worktrees", "handed over", "queued message", "debt", "pending move", ""} {
		id := f.create()
		a := f.agent(id)
		holds[id] = reason
		end := state.StateDone
		switch reason {
		case "worktrees":
			require.NoError(t, f.st.Agents.AddWorktree(ctx, a, &state.Worktree{Repo: "repo", Path: t.TempDir(), Primary: true}))
		case "handed over":
			end = state.StateReleased
		case "queued message":
			_, err := f.st.Messages.Enqueue(ctx, &state.NewMessage{From: state.UserParty, To: state.AgentParty(a), Kind: state.KindTell, Body: "queued"})
			require.NoError(t, err)
		case "debt":
			_, _, err := f.st.Debts.Add(ctx, &state.NewDebt{RecordedBy: id, Repo: "repo", Body: "issue"}, func(*state.NewDebt, []state.Debt) *state.Debt { return nil })
			require.NoError(t, err)
		case "pending move":
			require.NoError(t, f.st.Agents.SetMovedTo(ctx, a, state.MoveTarget{Harness: "next"}))
		}
		if reason != "live" {
			f.end(a, end)
		}
		f.move(id, tickets.StatusCancelled)
	}
	f.clk.Advance(100 * day)
	out := f.preview()
	require.Len(t, out.Tickets, len(holds))
	for _, g := range out.Tickets {
		want := holds[ident.TicketID(g.ID)]
		assert.Equal(t, want, g.Hold, g.ID)
		assert.Equal(t, want == "", g.Eligible, g.ID)
	}
}

func TestRetainedOwnersKeepReferences(t *testing.T) {
	t.Parallel()
	f := setup(t)
	ctx := t.Context()
	left, right, blocked := f.create(), f.create(), f.create()
	a, b := f.agent(left), f.agent(right)
	msg, err := f.st.Messages.Enqueue(ctx, &state.NewMessage{From: state.AgentParty(a), To: state.AgentParty(b), Kind: state.KindTell, Body: "shared"})
	require.NoError(t, err)
	require.NoError(t, f.st.Messages.MarkDelivered(ctx, msg.ID, state.DeliveryTurn))
	f.end(a, state.StateDone)
	f.end(b, state.StateDone)
	_, err = f.sys.AddBlocker(ctx, ident.UserPrincipal(), blocked, right)
	require.NoError(t, err)
	f.move(left, tickets.StatusCancelled)
	f.move(right, tickets.StatusCancelled)
	f.clk.Advance(101 * day)
	out := f.preview()
	assert.Equal(t, "referenced by 2", out.Tickets[0].Hold)
	assert.Equal(t, "referenced by 3", out.Tickets[1].Hold)
	assert.Equal(t, "blocked", out.Tickets[2].Hold)
	_, err = f.sys.RemoveBlocker(ctx, ident.UserPrincipal(), blocked, right)
	require.NoError(t, err)
	assert.True(t, f.preview().Tickets[0].Eligible)
}

func TestMissingLinksAreNotUnlinked(t *testing.T) {
	t.Parallel()
	f := setup(t)
	ctx := t.Context()
	known := f.agent("999")
	_, err := f.st.Events.Append(ctx, &state.NewEvent{Type: "text", Agent: "gone"})
	require.NoError(t, err)
	_, err = f.st.Messages.Enqueue(ctx, &state.NewMessage{From: state.UserParty, To: "gone", Kind: state.KindTell, Body: "queued"})
	require.NoError(t, err)
	_, err = f.st.Messages.Enqueue(ctx, &state.NewMessage{From: state.AgentParty(known), To: "gone", Kind: state.KindTell, Body: "queued"})
	require.NoError(t, err)
	f.clk.Advance(200 * day)
	out := f.preview()
	assert.Zero(t, out.UnlinkedEvents)
	assert.Equal(t, "missing ticket", out.Tickets[0].Hold)
	assert.Equal(t, map[string]int64{"events": 1, "messages": 2}, out.Unresolved)
}

func TestProjectionIsKeptUnderItsExternalName(t *testing.T) {
	t.Parallel()
	f := setup(t)
	ctx := t.Context()
	projection, err := local.OpenProjection(ctx, &local.Options{Path: f.p.GitHubDB(), Clock: f.clk, Logger: slog.New(slog.DiscardHandler)})
	require.NoError(t, err)
	t.Cleanup(func() { _ = projection.Close() })
	link := local.Link{ExternalID: "repo:12", Source: "example/repo", RemoteKey: "42", CreatedAt: f.clk.Now(), UpdatedAt: f.clk.Now(), Closed: tickets.StatusDone}
	_, err = projection.Import(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "private"}, link)
	require.NoError(t, err)
	f.cfg.Ticketing.System = config.TicketingGitHub
	f.clk.Advance(100 * day)
	out := f.preview()
	require.Len(t, out.Tickets, 1)
	assert.Equal(t, "repo:12", out.Tickets[0].ID)
	assert.Equal(t, "external projection", out.Tickets[0].Hold)
	assert.False(t, out.Tickets[0].Eligible)
}

func TestOpenQuestionSurvivesTerminalTicket(t *testing.T) {
	t.Parallel()
	f := setup(t)
	id := f.create()
	a := f.agent(id)
	ask, err := f.st.Messages.Ask(t.Context(), &state.NewAsk{From: a, Question: "pending?"})
	require.NoError(t, err)
	_, err = f.st.Messages.MarkRead(t.Context(), state.UserParty, []int64{ask.ID})
	require.NoError(t, err)
	f.move(id, tickets.StatusCancelled)
	f.clk.Advance(100 * day)
	out := f.preview()
	assert.False(t, out.Tickets[0].Eligible)
	assert.EqualValues(t, 1, out.Tickets[0].Records["asks"])
	assert.Empty(t, out.Unresolved, "an agent's question to the user is attributed")
	asks, err := f.st.Messages.OpenAsks(t.Context())
	require.NoError(t, err)
	assert.Len(t, asks, 1)
}

func TestStoredDeadlineAndConflictingLinks(t *testing.T) {
	t.Parallel()
	f := setup(t)
	id := f.create()
	a := f.agent(id)
	f.end(a, state.StateDone)
	f.move(id, tickets.StatusCancelled)
	until := f.clk.Now().Add(130 * day)
	require.NoError(t, f.st.Transcripts.Add(t.Context(), &state.NewTranscript{Path: "copy", Agent: a, Ticket: id, RetainUntil: until}))
	f.clk.Advance(100 * day)
	g := f.preview().Tickets[0]
	assert.Equal(t, until, g.Deadline)
	assert.False(t, g.Eligible)
	other := f.create()
	f.move(other, tickets.StatusCancelled)
	_, err := f.st.Events.Append(t.Context(), &state.NewEvent{Agent: a, Ticket: other, Type: "conflict"})
	require.NoError(t, err)
	f.clk.Advance(100 * day)
	for _, g := range f.preview().Tickets {
		assert.Equal(t, "conflicting ticket links", g.Hold)
	}
}

func TestMissingAgentProtectsKnownTicket(t *testing.T) {
	t.Parallel()
	f := setup(t)
	ctx := t.Context()
	event, copyID, plain, otherEvent := f.create(), f.create(), f.create(), f.create()
	for _, id := range []ident.TicketID{event, otherEvent} {
		_, err := f.st.Events.Append(ctx, &state.NewEvent{Type: "text", Ticket: id, Agent: "gone"})
		require.NoError(t, err)
	}
	_, err := f.st.Events.Append(ctx, &state.NewEvent{Type: "ticket", Ticket: plain})
	require.NoError(t, err)
	require.NoError(t, f.st.Transcripts.Add(ctx, &state.NewTranscript{Path: "copy", Ticket: copyID, Agent: "gone", RetainUntil: f.clk.Now()}))
	for _, id := range []ident.TicketID{event, copyID, plain, otherEvent} {
		f.move(id, tickets.StatusCancelled)
	}
	f.clk.Advance(100 * day)
	out := f.preview()
	require.Len(t, out.Tickets, 4)
	assert.Equal(t, "missing agent", out.Tickets[0].Hold)
	assert.Equal(t, "missing agent", out.Tickets[1].Hold)
	assert.Equal(t, "missing agent", out.Tickets[3].Hold)
	assert.True(t, out.Tickets[2].Eligible, "a ticket-only event has no missing agent")
	assert.Equal(t, map[string]int64{"events": 2, "transcripts": 1}, out.Unresolved)
}

// Tickets on a server are the server's to delete, and what is linked to one
// here can't be judged by it: it stays.
func TestTicketsOnAServerAreHeld(t *testing.T) {
	t.Parallel()
	f := setup(t)
	id := f.create()
	f.move(id, tickets.StatusOpen)
	f.move(id, tickets.StatusInProgress)
	a := f.agent(id)
	f.move(id, tickets.StatusDone)
	f.end(a, state.StateDone)
	f.clk.Advance(10 * 365 * day)
	local := f.preview()
	require.Len(t, local.Tickets, 1)
	require.True(t, local.Tickets[0].Eligible)

	require.NoError(t, f.sys.Close())
	require.NoError(t, os.Remove(f.p.TicketsDB())) // moved to the server
	f.cfg.Ticketing.System = config.TicketingSlopTickets
	shared := f.preview()
	require.Len(t, shared.Tickets, 1)
	assert.False(t, shared.Tickets[0].Eligible)
	assert.Equal(t, "its ticket is on the ticket server", shared.Tickets[0].Hold)
}
