package workflow

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// One host holds both the epic and its child, the usual set-up: a start tells
// the lead what is waiting for it once.
func TestAHostWithBothTheEpicAndTheChildTellsTheLeadOnce(t *testing.T) {
	t.Parallel()
	ctx, log, st, _, tix := openEngineTest(t)
	user := ident.UserPrincipal()
	epic, err := tix.Create(ctx, user, &tickets.NewTicket{Title: "epic", Status: tickets.StatusOpen})
	require.NoError(t, err)
	child, err := tix.Create(ctx, user, &tickets.NewTicket{Title: "child", Status: tickets.StatusOpen})
	require.NoError(t, err)
	_, err = tix.ImportWorkflow(ctx, user, &tickets.Workflow{
		Ticket: epic.ID, Stage: tickets.StageLeadWorking,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic, Lead: "lead"},
	})
	require.NoError(t, err)
	_, err = tix.ImportWorkflow(ctx, user, &tickets.Workflow{
		Ticket: child.ID, Stage: tickets.StageApproved, Parent: epic.ID, Epic: epic.ID,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: "lead",
			PRs: []tickets.PullRequest{{ID: "pr", Head: "h"}}, Approved: map[string]string{"pr": "h"}},
	})
	require.NoError(t, err)
	for _, id := range []ident.TicketID{epic.ID, child.ID} {
		_, err = tix.Claim(ctx, user, id, &tickets.Machine{ID: "host"})
		require.NoError(t, err)
	}
	_, err = tix.ChangeWorkflow(ctx, user, child.ID, &tickets.WorkflowChange{
		Event: tickets.WorkflowPRMerged{WorkflowEventBase: tickets.WorkflowEventBase{
			Who: tickets.Actor{Kind: tickets.ActorSystem}}, PR: "pr", Head: "h"},
		Message: &tickets.NewWorkflowMessage{Body: "LEAD NOTE"},
	})
	require.NoError(t, err)
	eff := &leadEffects{roles: map[string]string{"LEAD NOTE": "lead"}}
	eng := New(Options{Tickets: tix, Journal: st.WorkflowJournal, Sessions: st.WorkflowSessions,
		Effects: eff, Machine: "host", Logger: log})
	require.NoError(t, eng.Resume(ctx))
	assert.Equal(t, []string{"LEAD NOTE"}, eff.delivered)
}

// A retry that finds the lock busy is run by whoever held it, even when the
// lock is let go between the look and the note of it: with everyone done and
// the lock free, no skipped retry is left waiting for an event. The gap is a few
// instructions wide, so it takes many tries to land in it.
func TestNoSkippedRetryIsLeftBehind(t *testing.T) {
	t.Parallel()
	ctx, log, st, _, tix := openEngineTest(t)
	tk, err := tix.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "t", Status: tickets.StatusOpen})
	require.NoError(t, err)
	eng := New(Options{Tickets: tix, Journal: st.WorkflowJournal, Sessions: st.WorkflowSessions,
		Effects: &tally{}, Logger: log})
	left := 0
	for range 20000 {
		unlock, err := eng.lockTicket(ctx, tk.ID)
		require.NoError(t, err)
		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Go(func() { <-start; unlock() })
		wg.Go(func() { <-start; eng.RetryTicket(context.Background(), tk.ID) })
		close(start)
		wg.Wait()
		if _, waiting := eng.deferred.LoadAndDelete(tk.ID); waiting {
			left++
		}
	}
	assert.Zero(t, left, "retries skipped and never run, of 20000")
}
