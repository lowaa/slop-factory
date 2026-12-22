package agents

import (
	"context"
	"sync"
	"testing"

	"github.com/lowaa/go-statechart"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/worktree"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// slowCleanup holds a cleanup until released, keeping the context it was
// given for the test to look at.
type slowCleanup struct {
	Worktrees
	entered, release chan struct{}
	mu               sync.Mutex
	ctx              context.Context
}

func (w *slowCleanup) Cleanup(ctx context.Context, _ ident.TicketID, _ []*worktree.Worktree) []*worktree.CleanupResult {
	w.mu.Lock()
	w.ctx = ctx
	w.mu.Unlock()
	close(w.entered)
	select {
	case <-w.release:
	case <-ctx.Done():
	}
	return nil
}

func closedChan() chan struct{} {
	c := make(chan struct{})
	close(c)
	return c
}

func (w *slowCleanup) given() context.Context {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.ctx
}

// An ended agent's actor runs until its end's work is done: stopped
// sooner, it would cut its worktrees' cleanup short. Only the work done
// makes it over, and an over agent's actor stops.
func TestAnEndedAgentsActorWaitsForItsEndsWork(t *testing.T) {
	t.Parallel()
	a, _ := runningAgent(t)
	ctx := context.Background()
	require.NoError(t, a.mgr().opts.State.Agents.AddWorktree(ctx, a.id, &state.Worktree{Repo: "app", Path: t.TempDir(), Branch: "b", Primary: true}))
	wts := &slowCleanup{entered: make(chan struct{}), release: make(chan struct{})}
	a.mgr().opts.Worktrees, a.mgr().opts.Harnesses, a.mgr().opts.Transcripts = wts, noHarnesses{}, &heldRetain{entered: make(chan struct{}), release: closedChan()}

	require.NoError(t, a.fire(ctx, agentfsm.End{When: a.now(), Reason: agentfsm.EndMarkedDone}))
	<-wts.entered
	// Its record written, and another event handled after it: every
	// chance to stop has passed while the cleanup runs.
	for {
		var dirty bool
		if err := a.actor.Inspect(ctx, func(statechart.View[agentfsm.State], *agentfsm.Ctx) { dirty = a.store.Dirty() }); err != nil || !dirty {
			break
		}
	}
	_ = a.fire(ctx, agentfsm.Tell{When: a.now()})

	require.NoError(t, wts.given().Err(), "the cleanup isn't cut short")
	assert.False(t, a.status.Load().Over)
	select {
	case <-a.actor.Done():
		t.Fatal("stopped before its end's work was done")
	default:
	}

	close(wts.release)
	<-a.actor.Done()
	assert.True(t, a.status.Load().Over)
}
