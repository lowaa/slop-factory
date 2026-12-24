package state_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

func TestMergeGrantsArePerTicketUntilRevoked(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	granted := func(ticket ident.TicketID) bool {
		t.Helper()
		ok, err := f.MergeGrants.Granted(ctx, ticket)
		require.NoError(t, err)
		return ok
	}
	assert.False(t, granted("7"))

	require.NoError(t, f.MergeGrants.Grant(ctx, "7", state.UserParty, nil))
	require.NoError(t, f.MergeGrants.Grant(ctx, "7", state.UserParty, nil), "granting twice is one grant")
	assert.True(t, granted("7"))
	assert.False(t, granted("8"), "a grant is its ticket's alone")

	require.NoError(t, f.MergeGrants.Revoke(ctx, "7"))
	assert.False(t, granted("7"))
	require.NoError(t, f.MergeGrants.Revoke(ctx, "7"), "revoking what isn't granted is a no-op")
}

func TestMergeGrantsRefuseABlankTicket(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	assert.Error(t, f.MergeGrants.Grant(context.Background(), "", state.UserParty, nil))
}

// A go-ahead keeps the pull requests it was given for, the latest grant's;
// one from before they were kept named none, which Named says.
func TestAMergeGrantKeepsThePullRequestsItWasFor(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	g, err := f.MergeGrants.Lookup(ctx, "7")
	require.NoError(t, err)
	assert.Nil(t, g, "no grant")

	require.NoError(t, f.MergeGrants.Grant(ctx, "7", state.UserParty, []string{"https://f/app/3"}))
	require.NoError(t, f.MergeGrants.Grant(ctx, "7", state.UserParty, []string{"https://f/app/4", "https://f/lib/1"}))
	g, err = f.MergeGrants.Lookup(ctx, "7")
	require.NoError(t, err)
	require.NotNil(t, g)
	assert.True(t, g.Named)
	assert.Equal(t, []string{"https://f/app/4", "https://f/lib/1"}, g.PRs, "granting again names what is linked now")
	assert.Equal(t, state.UserParty, g.By)
	assert.Equal(t, t0, g.At)

	require.NoError(t, f.MergeGrants.Grant(ctx, "8", state.UserParty, nil))
	g, err = f.MergeGrants.Lookup(ctx, "8")
	require.NoError(t, err)
	assert.True(t, g.Named, "a grant that named none")
	assert.Empty(t, g.PRs)

	require.NoError(t, f.exec(t, "UPDATE merge_grants SET prs = NULL WHERE ticket_id = '8'"))
	g, err = f.MergeGrants.Lookup(ctx, "8")
	require.NoError(t, err)
	assert.False(t, g.Named, "a grant from before they were kept")

	require.NoError(t, f.exec(t, "UPDATE merge_grants SET prs = 'not json' WHERE ticket_id = '8'"))
	_, err = f.MergeGrants.Lookup(ctx, "8")
	assert.ErrorContains(t, err, "ticket 8's merge grant's pull requests")
	require.NoError(t, f.exec(t, "DROP TABLE merge_grants"))
	_, err = f.MergeGrants.Lookup(ctx, "8")
	assert.ErrorContains(t, err, "state: reading ticket 8's merge grant")
}
