package agents_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/reviews"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// The forge says the PR isn't this ticket's; its branch has commits.
func TestZZSubmitSomeoneElsesPR(t *testing.T) {
	f := newFixture(t, roleCfg)
	f.reviews = testReviews{err: reviews.ErrMismatch}
	f.restartWith(nil)
	ctx := context.Background()
	tk := f.workflowTask("x")
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	s1 := f.session()
	f.user(s1)
	dev := f.agentFor(tk.ID)
	f.wts.mu.Lock()
	f.wts.ahead = []string{"abc unreviewed"}
	f.wts.mu.Unlock()
	var err error
	f.roleTurn(s1, func() {
		err = f.mgr.Review(ctx, ident.AgentPrincipal(dev.ID, tk.ID), "submit", "https://example.test/pr/999", "ready")
	})
	wf, _ := f.workflow(ctx, tk.ID)
	assert.Error(t, err, "stage %s PRs %+v", wf.Stage, wf.Ctx.PRs)
	f.wts.mu.Lock()
	f.wts.ahead = nil
	f.wts.mu.Unlock()
}
