package daemon

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/forge"
	"github.com/lowaa/slop-factory/slop-bot/internal/mergeguard"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

// The guard's prover is reviews' evidence rule: a pull request on the
// ticket's own prefix is linked on the spot, one of another ticket's
// branch is ErrNotTicketsPR, and with no reviews built nothing is told.
func TestTheGuardsProverLinksOnlyTheTicketsOwn(t *testing.T) {
	t.Parallel()
	f := newForgeDaemon(t, "")
	prefix, err := f.names.Prefix(t.Context(), f.ticket)
	require.NoError(t, err)
	const (
		second = "https://github.com/owner/app/pull/13"
		theirs = "https://github.com/owner/app/pull/30"
	)
	fake := &linksForge{byURL: map[string]*forge.Review{
		second: {URL: second, Number: 13, Branch: prefix + "second", State: forge.StateOpen},
		theirs: {URL: theirs, Number: 30, Branch: "slop-bot/t999/work", State: forge.StateOpen},
	}}
	require.NoError(t, f.state.Agents.AddWorktree(t.Context(), "a1", &state.Worktree{Repo: "app", Path: t.TempDir(), Branch: prefix + "work"}))
	p := guardProver{f.linkChecker(fake)}

	rv, err := p.Prove(t.Context(), f.ticket, &mergeguard.Target{URL: second})
	require.NoError(t, err)
	require.NotNil(t, rv)
	assert.True(t, rv.Verified)
	assert.Equal(t, second, rv.URL)

	_, err = p.Prove(t.Context(), f.ticket, &mergeguard.Target{URL: theirs})
	require.ErrorIs(t, err, mergeguard.ErrNotTicketsPR)

	rv, err = guardProver{&Daemon{}}.Prove(t.Context(), f.ticket, &mergeguard.Target{URL: second})
	require.NoError(t, err)
	assert.Nil(t, rv)
}
