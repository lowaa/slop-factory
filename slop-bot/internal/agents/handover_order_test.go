package agents_test

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentstore"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// An ended agent's record shows before what its harness held is queued again,
// here late, as state.db refused the write once. A successor due meanwhile
// mustn't start without it.
func TestAReplacedReviewersHeldCommentReachesTheNextReviewer(t *testing.T) {
	t.Parallel()
	f, tk, s, _ := startReviewForPrompt(t)
	rev := f.agentFor(tk.ID)
	f.turn(s, nil)
	f.user(s)
	f.turn(s, nil)
	f.user(s)
	f.do(s, fake.Command{Cmd: fake.CmdTurnStart})
	f.hooks.set(func(h *harnessHooks) { h.hold = true })
	f.mgr.NoticeComment(f.ctx(), ident.UserPrincipal(), tk.ID, "look at the migration too")
	f.await(agents.EventDelivered, of(rev.ID))
	f.hooks.set(func(h *harnessHooks) { h.hold = false })
	f.failOn("BEFORE UPDATE OF status ON messages WHEN NEW.status = 'queued'")
	f.do(s, fake.Command{Cmd: fake.CmdTurnEnd})
	<-f.logs.seen("queueing held messages again; tried again later")
	f.pass()
	f.dropFailure()
	f.clock.Advance(agentstore.DefaultBackoff.First)

	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	fresh := f.agentFor(tk.ID)
	require.NotEqual(t, rev.ID, fresh.ID)
	assert.Contains(t, f.user(f.session()).Text, "look at the migration too")
	assert.Zero(t, f.pending(rev.ID)+f.pending(fresh.ID), "told once")
}

// A comment made while the successor starts is queued for the ended agent,
// the last one there is a record of.
func TestACommentMadeAsTheNextReviewerStartsReachesIt(t *testing.T) {
	t.Parallel()
	f, tk, s, _ := startReviewForPrompt(t)
	rev := f.agentFor(tk.ID)
	ctx := f.ctx()
	var once sync.Once
	f.wts.mu.Lock()
	f.wts.beforeCreate = func(context.Context) error {
		once.Do(func() { f.mgr.NoticeComment(ctx, ident.UserPrincipal(), tk.ID, "look at the migration too") })
		return nil
	}
	f.wts.mu.Unlock()
	exhaustReviewerPrompts(t, f, s)

	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	fresh := f.agentFor(tk.ID)
	require.NotEqual(t, rev.ID, fresh.ID)
	assert.Contains(t, f.user(f.session()).Text, "look at the migration too")
	assert.Zero(t, f.pending(rev.ID)+f.pending(fresh.ID), "told once")
}
