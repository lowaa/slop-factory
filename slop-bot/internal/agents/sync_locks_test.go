package agents_test

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/testwait"
)

// Keeping one ticket's agent in step doesn't hold up another's: a sync
// waiting on a slow read of its ticket leaves other tickets' syncs free.
func TestASyncDoesntWaitOnAnotherTicketsSync(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	slow, other := f.file("slow", nil), f.file("other", nil)
	f.mgr.WaitStarts()
	otherErr := errors.New("the other ticket's sync never ran")
	ctx := f.racing.afterGet(f.ctx(), slow.ID, func() {
		// Run while the slow ticket's sync is under way. The bound only
		// ends a sync that waits on it, which is the failure.
		ctx := testwait.Context(t, "the other ticket's sync")
		otherErr = f.mgr.Sync(ctx, other.ID)
	})
	require.NoError(t, f.mgr.Sync(ctx, slow.ID))
	require.NoError(t, otherErr)
}
