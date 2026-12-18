package state_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

func noLike(*state.NewDebt, []state.Debt) *state.Debt { return nil }

func (f *fixture) addDebt(t *testing.T, n state.NewDebt) *state.Debt {
	t.Helper()
	d, added, err := f.Debts.Add(context.Background(), &n, noLike)
	require.NoError(t, err)
	require.True(t, added)
	return d
}

func TestADebtItemIsRecordedAsGiven(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	d := f.addDebt(t, state.NewDebt{Repo: "app", Path: "a/b.go", Line: 12, Kind: "test", Body: "untested", RecordedBy: "7"})
	want := &state.Debt{ID: d.ID, Repo: "app", Path: "a/b.go", Line: 12, Kind: "test", Body: "untested", RecordedBy: "7", CreatedAt: t0}
	assert.Equal(t, want, d)
	got, err := f.Debts.Get(ctx, d.ID)
	require.NoError(t, err)
	assert.Equal(t, want, got)
	assert.True(t, got.Open())

	_, err = f.Debts.Get(ctx, d.ID+1)
	assert.ErrorIs(t, err, state.ErrNoDebt)
	assert.ErrorIs(t, err, state.ErrNotFound)
}

// Add hands its matcher the open items at the new one's repo and path, and
// records nothing when it picks one.
func TestAddAsksItsMatcherAboutTheOpenItemsAtTheSamePlace(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	here := f.addDebt(t, state.NewDebt{Repo: "app", Path: "x.go", Line: 3, Body: "one"})
	f.addDebt(t, state.NewDebt{Repo: "app", Path: "y.go", Body: "elsewhere"})
	f.addDebt(t, state.NewDebt{Repo: "lib", Path: "x.go", Body: "another repo"})
	closed := f.addDebt(t, state.NewDebt{Repo: "app", Path: "x.go", Body: "closed"})
	_, err := f.Debts.Close(ctx, closed.ID, "fixed", "")
	require.NoError(t, err)

	var seen []state.Debt
	pick := func(_ *state.NewDebt, open []state.Debt) *state.Debt { seen = open; return &open[0] }
	d, added, err := f.Debts.Add(ctx, &state.NewDebt{Repo: "app", Path: "x.go", Line: 9, Body: "two"}, pick)
	require.NoError(t, err)
	assert.False(t, added)
	assert.Equal(t, here, d)
	assert.Equal(t, []state.Debt{*here}, seen, "only the open items in the same repo at the same path")

	all, err := f.Debts.List(ctx, &state.DebtQuery{All: true})
	require.NoError(t, err)
	assert.Len(t, all, 4, "a repeat records nothing")
}

func TestListNarrowsByRepoAndOpenness(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	a1 := f.addDebt(t, state.NewDebt{Repo: "app", Body: "a1"})
	b1 := f.addDebt(t, state.NewDebt{Repo: "lib", Body: "b1"})
	a2 := f.addDebt(t, state.NewDebt{Repo: "app", Body: "a2"})
	_, err := f.Debts.Close(ctx, a1.ID, "not worth it", "")
	require.NoError(t, err)

	ids := func(q state.DebtQuery) []int64 {
		ds, err := f.Debts.List(ctx, &q)
		require.NoError(t, err)
		out := []int64{}
		for _, d := range ds {
			out = append(out, d.ID)
		}
		return out
	}
	assert.Equal(t, []int64{b1.ID, a2.ID}, ids(state.DebtQuery{}), "open ones, oldest first")
	assert.Equal(t, []int64{a1.ID, b1.ID, a2.ID}, ids(state.DebtQuery{All: true}))
	assert.Equal(t, []int64{a2.ID}, ids(state.DebtQuery{Repo: "app"}))
	assert.Equal(t, []int64{a1.ID, a2.ID}, ids(state.DebtQuery{Repo: "app", All: true}))

	counts, err := f.Debts.OpenCounts(ctx)
	require.NoError(t, err)
	assert.Equal(t, map[string]int{"app": 1, "lib": 1}, counts)
}

func TestCloseRecordsWhyAndWhoFixedIt(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	d := f.addDebt(t, state.NewDebt{Repo: "app", Body: "dup helper"})
	require.NoError(t, f.Debts.Link(ctx, []int64{d.ID}, "9"))
	f.clock.Advance(time.Minute)

	closed, err := f.Debts.Close(ctx, d.ID, "merged the helpers", "8")
	require.NoError(t, err)
	assert.False(t, closed.Open())
	assert.Equal(t, t0.Add(time.Minute), *closed.ClosedAt)
	assert.Equal(t, "merged the helpers", closed.CloseReason)
	assert.Equal(t, ident.TicketID("8"), closed.ClosedBy)
	assert.Empty(t, closed.Paydown, "closed, it waits on no paydown")

	_, err = f.Debts.Close(ctx, d.ID, "again", "")
	assert.ErrorIs(t, err, state.ErrDebtClosed)
	_, err = f.Debts.Close(ctx, d.ID+1, "nothing", "")
	assert.ErrorIs(t, err, state.ErrNoDebt)
}

// A link is all or none: one item that can't be linked links none.
func TestLinkTakesOnlyOpenUnlinkedItemsAllOrNone(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	free := f.addDebt(t, state.NewDebt{Repo: "app", Body: "free"})
	taken := f.addDebt(t, state.NewDebt{Repo: "app", Body: "taken"})
	closed := f.addDebt(t, state.NewDebt{Repo: "app", Body: "closed"})
	require.NoError(t, f.Debts.Link(ctx, []int64{taken.ID}, "5"))
	_, err := f.Debts.Close(ctx, closed.ID, "fixed", "")
	require.NoError(t, err)

	for name, tc := range map[string]struct {
		id   int64
		want error
	}{
		"taken":   {taken.ID, state.ErrDebtLinked},
		"closed":  {closed.ID, state.ErrDebtClosed},
		"unknown": {closed.ID + 1, state.ErrNoDebt},
	} {
		ids := []int64{free.ID, tc.id}
		assert.ErrorIs(t, f.Debts.CheckLinkable(ctx, ids), tc.want, name)
		assert.ErrorIs(t, f.Debts.Link(ctx, ids, "6"), tc.want, name)
		got, err := f.Debts.Get(ctx, free.ID)
		require.NoError(t, err)
		assert.Empty(t, got.Paydown, "%s: nothing linked", name)
	}

	require.NoError(t, f.Debts.Link(ctx, []int64{free.ID}, "6"))
	paid, err := f.Debts.PaidDownBy(ctx, "6")
	require.NoError(t, err)
	require.Len(t, paid, 1)
	assert.Equal(t, free.ID, paid[0].ID)
}

func TestATicketsEndSettlesOnlyItsOwnItems(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	mine := f.addDebt(t, state.NewDebt{Repo: "app", Body: "mine"})
	theirs := f.addDebt(t, state.NewDebt{Repo: "app", Body: "theirs"})
	cancelled := f.addDebt(t, state.NewDebt{Repo: "app", Body: "cancelled"})
	require.NoError(t, f.Debts.Link(ctx, []int64{mine.ID}, "5"))
	require.NoError(t, f.Debts.Link(ctx, []int64{theirs.ID}, "6"))
	require.NoError(t, f.Debts.Link(ctx, []int64{cancelled.ID}, "7"))

	require.NoError(t, f.Debts.TicketEnded(ctx, "5", true))
	require.NoError(t, f.Debts.TicketEnded(ctx, "7", false))
	get := func(id int64) *state.Debt {
		d, err := f.Debts.Get(ctx, id)
		require.NoError(t, err)
		return d
	}
	assert.False(t, get(mine.ID).Open())
	assert.Equal(t, ident.TicketID("5"), get(mine.ID).ClosedBy)
	assert.Equal(t, ident.TicketID("6"), get(theirs.ID).Paydown, "another ticket's item is left alone")
	assert.True(t, get(cancelled.ID).Open())
	assert.Empty(t, get(cancelled.ID).Paydown)

	paid, err := f.Debts.PaidDownBy(ctx, "5")
	require.NoError(t, err)
	assert.Len(t, paid, 1, "a ticket still shows what it paid down")
}

// The table refuses what the log's rules never write.
func TestTheDebtTableRefusesWhatTheRulesNeverWrite(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	for name, n := range map[string]state.NewDebt{
		"no repo":         {Body: "b"},
		"no body":         {Repo: "a"},
		"a line, no path": {Repo: "a", Body: "b", Line: 3},
		"a negative line": {Repo: "a", Path: "p", Body: "b", Line: -1},
	} {
		_, _, err := f.Debts.Add(ctx, &n, noLike)
		assert.Error(t, err, name)
	}
	_, err := f.Debts.Close(ctx, f.addDebt(t, state.NewDebt{Repo: "a", Body: "b"}).ID, "", "")
	assert.Error(t, err, "a closed item has its reason")
}
