package workflow

import (
	"context"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	clock "github.com/lowaa/go-server-kit/clock"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func openStateOnly(t *testing.T, log *slog.Logger) *state.State {
	t.Helper()
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC))
	st, err := state.Open(ctx, &state.Options{Path: filepath.Join(t.TempDir(), "state.db"), Logger: log, Clock: clk})
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// Two slop-bots over one ticketing server: only the host that has the
// ticket's claim acts on its messages and effects. A later host joining
// with its own empty state.db must not replay the history.
func TestTwoManagersOneTicketingServer(t *testing.T) {
	t.Parallel()
	ctx, log, stA, _, tix := openEngineTest(t)
	stB := openStateOnly(t, log)
	hostA, hostB := newTestHost(stA), newTestHost(stB)

	dev := ident.AgentID("t3-dev")
	tk, err := tix.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "shared", Status: tickets.StatusOpen})
	require.NoError(t, err)
	_, err = tix.ImportWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{
		Ticket: tk.ID, Stage: tickets.StageDevWorking,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Dev: dev},
	})
	require.NoError(t, err)
	_, err = tix.Claim(ctx, ident.UserPrincipal(), tk.ID, &tickets.Machine{ID: "A"})
	require.NoError(t, err)
	_, err = tix.ChangeWorkflow(ctx, ident.AgentPrincipal(dev, tk.ID), tk.ID, &tickets.WorkflowChange{
		Event: tickets.WorkflowSubmit{
			WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorAgent, Agent: dev}},
			PRs:               []tickets.PullRequest{{ID: "pr", Head: "h"}},
		},
		Message: &tickets.NewWorkflowMessage{Body: "Review ticket: HANDOVER"},
	})
	require.NoError(t, err)
	reviewer := ident.AgentID("t3-review")
	hostA.live[tk.ID] = &hostAgent{ID: reviewer, Pool: state.PoolReview, Live: true}
	hostB.live[tk.ID] = &hostAgent{ID: reviewer, Pool: state.PoolReview, Live: true}

	engA := New(Options{
		Tickets: tix, Journal: stA.WorkflowJournal, Deliveries: stA.WorkflowDeliveries,
		Sessions: stA.WorkflowSessions, Effects: hostA, Machine: "A", Logger: log,
	})
	engB := New(Options{
		Tickets: tix, Journal: stB.WorkflowJournal, Deliveries: stB.WorkflowDeliveries,
		Sessions: stB.WorkflowSessions, Effects: hostB, Machine: "B", Logger: log,
	})
	require.NoError(t, engA.Resume(ctx))
	require.NoError(t, engB.Resume(ctx))

	wf, err := tix.GetWorkflow(ctx, tk.ID)
	require.NoError(t, err)
	require.NotEmpty(t, wf.Messages)
	assert.Contains(t, hostA.toldMessages(reviewer), "Review ticket: HANDOVER")
	assert.NotContains(t, hostB.toldMessages(reviewer), "Review ticket: HANDOVER")
	delivered, err := stA.WorkflowDeliveries.Delivered(ctx, tk.ID, wf.Messages[0].ID)
	require.NoError(t, err)
	assert.True(t, delivered)
	delivered, err = stB.WorkflowDeliveries.Delivered(ctx, tk.ID, wf.Messages[0].ID)
	require.NoError(t, err)
	assert.False(t, delivered, "the non-owning host must not mark what it did not deliver")

	// A non-owning host may move the stage for the user, but neither stops
	// its agents nor tells them: the owning host learns of the change from
	// the workflow row when RetryTicket runs, and stops its own agent once.
	_, err = engB.Change(ctx, ident.UserPrincipal(), tk.ID, &tickets.WorkflowChange{
		Event: tickets.WorkflowCancel{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}}},
	})
	require.NoError(t, err)
	wf, err = tix.GetWorkflow(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StageCancelled, wf.Stage)
	assert.True(t, hostA.liveAgent(tk.ID).Live)
	assert.True(t, hostB.liveAgent(tk.ID).Live)
	assert.NotContains(t, hostA.stopped, reviewer)
	assert.NotContains(t, hostB.stopped, reviewer)

	engA.RetryTicket(ctx, tk.ID)
	assert.False(t, hostA.liveAgent(tk.ID).Live)
	assert.True(t, hostB.liveAgent(tk.ID).Live)
	assert.Contains(t, hostA.stopped, reviewer)
	assert.NotContains(t, hostB.stopped, reviewer)
	engA.RetryTicket(ctx, tk.ID)
	assert.Equal(t, []ident.AgentID{reviewer}, hostA.stopped, "the owning host stops its agent once")
}
