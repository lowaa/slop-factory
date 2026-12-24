package github

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Everyone working from one repository's issues gets one store id, and two
// repositories (here both called "app") get two: what keeps two trackers'
// issue 42 off each other's branches.
func TestStoreOfIsTheIssueRepositorys(t *testing.T) {
	t.Parallel()
	opts, f := fixture(t)
	s := start(t, opts, f)
	f.reply("GET repos/one/app", map[string]any{"id": 1001, "full_name": "one/app"})
	f.reply("GET repos/two/app", map[string]any{"id": 2002, "full_name": "two/app"})

	alpha, err := s.StoreOf(t.Context(), "alpha:42")
	require.NoError(t, err)
	require.NoError(t, ident.CheckStoreID(alpha))
	again, err := s.StoreOf(t.Context(), "alpha:7")
	require.NoError(t, err)
	assert.Equal(t, alpha, again, "asked once per repository")
	beta, err := s.StoreOf(t.Context(), "beta:42")
	require.NoError(t, err)
	assert.NotEqual(t, alpha, beta)

	assert.Equal(t, repoStore(1001), alpha, "the same for another user of the tracker")
	assert.NotContains(t, string(alpha), "1001")

	_, err = s.StoreOf(t.Context(), "nope:1")
	assert.ErrorIs(t, err, tickets.ErrNotFound)
}

func TestStoreOfFailsWithoutTheRepository(t *testing.T) {
	t.Parallel()
	opts, f := fixture(t)
	s := start(t, opts, f)
	f.reply("GET repos/one/app", map[string]any{"full_name": "one/app"})
	_, err := s.StoreOf(t.Context(), "alpha:42")
	assert.Error(t, err)
}

// A repository that couldn't be asked about has no store id yet, and the
// failure isn't remembered: the next ask gets the real one.
func TestStoreOfRetriesAFailedLookup(t *testing.T) {
	t.Parallel()
	opts, f := fixture(t)
	s := start(t, opts, f)
	f.reply("GET repos/one/app", errors.New("gh: rate limited"))
	f.reply("GET repos/one/app", map[string]any{"id": 1001, "full_name": "one/app"})

	_, err := s.StoreOf(t.Context(), "alpha:42")
	require.Error(t, err)
	got, err := s.StoreOf(t.Context(), "alpha:42")
	require.NoError(t, err)
	assert.Equal(t, repoStore(1001), got)
}
