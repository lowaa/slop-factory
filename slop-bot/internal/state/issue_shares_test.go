package state_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

func TestIssueSharesRoundTrip(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := t.Context()
	shares := f.IssueShares
	none, err := shares.Find(ctx, "7")
	require.NoError(t, err)
	require.Nil(t, none)

	want := &state.IssueShare{
		Ticket: "7", Project: "o/app", Issue: 3, Mark: "mark", Tried: true, Title: "title", Body: "body", IssueState: "open",
		CommentID: 9, Note: "note", Withheld: "withheld", Problem: "problem", ToldAssignees: "ann,bob",
	}
	require.NoError(t, shares.Put(ctx, want))
	assert.Equal(t, t0, want.CreatedAt.UTC())
	require.NoError(t, shares.Put(ctx, &state.IssueShare{Ticket: "5", Project: "o/app", CreatedAt: t0.Add(-time.Hour)}))
	got, err := shares.Find(ctx, "7")
	require.NoError(t, err)
	assert.Equal(t, want, got)

	changed := &state.IssueShare{
		Ticket: "7", Project: "o/lib", Issue: 4, Mark: "m2", Title: "t2", Body: "b2", IssueState: "completed",
		CommentID: 10, Note: "n2", Withheld: "w2", Problem: "p2", ToldAssignees: "cat", CreatedAt: t0.Add(time.Hour),
	}
	require.NoError(t, shares.Put(ctx, changed))
	all, err := shares.List(ctx)
	require.NoError(t, err)
	require.Len(t, all, 2)
	assert.Equal(t, "5", string(all[0].Ticket), "the oldest first")
	changed.CreatedAt = all[1].CreatedAt
	assert.True(t, changed.CreatedAt.Equal(t0.Add(time.Hour)))
	assert.Equal(t, changed, all[1])

	require.NoError(t, shares.Delete(ctx, "7"))
	gone, err := shares.Find(ctx, "7")
	require.NoError(t, err)
	assert.Nil(t, gone)
}
