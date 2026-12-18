package agents_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func noLike(*state.NewDebt, []state.Debt) *state.Debt { return nil }

// debtPaidBy records an item per body and links them all to ticket.
func (f *fixture) debtPaidBy(ticket ident.TicketID, bodies ...string) []int64 {
	f.t.Helper()
	ids := make([]int64, 0, len(bodies))
	for _, b := range bodies {
		d, _, err := f.state.Debts.Add(context.Background(), &state.NewDebt{Repo: "app", Body: b}, noLike)
		require.NoError(f.t, err)
		ids = append(ids, d.ID)
	}
	require.NoError(f.t, f.state.Debts.Link(context.Background(), ids, ticket))
	return ids
}

func (f *fixture) debtItem(id int64) *state.Debt {
	f.t.Helper()
	d, err := f.state.Debts.Get(context.Background(), id)
	require.NoError(f.t, err)
	return d
}

// toDone walks ticket to done by hand, as the user may.
func (f *fixture) toDone(id ident.TicketID) {
	f.t.Helper()
	for _, st := range []tickets.Status{tickets.StatusOpen, tickets.StatusInProgress, tickets.StatusDone} {
		cur := f.ticket(id).Status
		if cur != st && tickets.CanTransition(cur, st) {
			f.setStatus(id, st)
		}
	}
	require.Equal(f.t, tickets.StatusDone, f.ticket(id).Status)
}

func unassigned(nt *tickets.NewTicket) { nt.Assignee = "" }

func TestUnassignedGitHubTicketKeepsItsDebtUntilDone(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "ticketing: {system: github}")
	tk := f.file("pay it down", unassigned)
	ids := f.debtPaidBy(tk.ID, "the config loader is untested")
	require.NoError(t, f.mgr.Sync(f.ctx(), tk.ID))
	assert.Equal(t, tk.ID, f.debtItem(ids[0]).Paydown)

	f.toDone(tk.ID)
	require.NoError(t, f.mgr.Sync(f.ctx(), tk.ID))
	assert.Equal(t, tk.ID, f.debtItem(ids[0]).ClosedBy)
}

func TestADoneTicketClosesTheDebtItPaysDown(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	tk := f.file("pay it down", unassigned)
	ids := f.debtPaidBy(tk.ID, "the retry helper is duplicated", "the config loader is untested")
	other, _, err := f.state.Debts.Add(f.ctx(), &state.NewDebt{Repo: "app", Body: "unrelated"}, noLike)
	require.NoError(t, err)

	f.toDone(tk.ID)
	require.NoError(t, f.mgr.Sync(f.ctx(), tk.ID))
	for _, id := range ids {
		d := f.debtItem(id)
		assert.False(t, d.Open(), "item %d", id)
		assert.Equal(t, tk.ID, d.ClosedBy)
		assert.Equal(t, "paid down by ticket "+string(tk.ID), d.CloseReason)
		assert.Empty(t, d.Paydown)
	}
	assert.True(t, f.debtItem(other.ID).Open(), "an item the ticket doesn't pay down stays open")

	closedAt := *f.debtItem(ids[0]).ClosedAt
	require.NoError(t, f.mgr.Sync(f.ctx(), tk.ID), "a replayed event")
	assert.Equal(t, closedAt, *f.debtItem(ids[0]).ClosedAt, "settling again changes nothing")
}

func TestACancelledTicketFreesTheDebtItPaidDown(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	tk := f.file("pay it down", unassigned)
	ids := f.debtPaidBy(tk.ID, "the retry helper is duplicated")

	f.setStatus(tk.ID, tickets.StatusCancelled)
	require.NoError(t, f.mgr.Sync(f.ctx(), tk.ID))
	d := f.debtItem(ids[0])
	assert.True(t, d.Open())
	assert.Empty(t, d.Paydown, "free for another ticket to pay down")
	require.NoError(t, f.state.Debts.CheckLinkable(f.ctx(), ids))
}

// The feed brings a ticket's end to the scheduler, whoever ended it: a
// done set by hand while its agent runs closes its debt items before the
// agent is ended.
func TestTheFeedClosesTheDebtOfATicketMarkedDoneByHand(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, tk, _ := f.startedAgent("t", nil)
	ids := f.debtPaidBy(tk.ID, "the retry helper is duplicated")
	f.do(s, fake.Command{Cmd: fake.CmdTurnStart})

	f.toDone(tk.ID)
	f.await(agents.EventFinished, nil)
	assert.False(t, f.debtItem(ids[0]).Open())
}

// A ticket's end whose debt items couldn't be settled fails the sync, so
// the scheduler tries it again rather than leave them waiting on it.
func TestAnEndedTicketsDebtThatCantBeSettledFailsTheSync(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	tk := f.file("pay it down", unassigned)
	ids := f.debtPaidBy(tk.ID, "the retry helper is duplicated")
	f.setStatus(tk.ID, tickets.StatusCancelled)
	f.failOn("BEFORE UPDATE ON debt")

	err := f.mgr.Sync(f.ctx(), tk.ID)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "settling ticket "+string(tk.ID)+"'s debt items")
	assert.Equal(t, tk.ID, f.debtItem(ids[0]).Paydown)
}
