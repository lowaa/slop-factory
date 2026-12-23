package workflow

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

type tally struct {
	effects  []tickets.Effect
	messages []string
}

func (h *tally) WorkflowEffect(_ context.Context, _ ident.TicketID, _ tickets.WorkflowEvent, _ *tickets.Workflow, e tickets.Effect, _ []ident.TicketID) error {
	h.effects = append(h.effects, e)
	return nil
}
func (h *tally) DeliverWorkflowMessage(_ context.Context, _ *tickets.Workflow, m tickets.WorkflowMessage) error {
	h.messages = append(h.messages, m.Body)
	return nil
}

// A ticket moves to another host after the first one has delivered its
// messages and told the user: the new host has nothing left to do.
func TestReview281bAMovedTicketRepeatsNothing(t *testing.T) {
	ctx, log, stA, _, tix := openEngineTest(t)
	stB := openStateOnly(t, log)
	user := ident.UserPrincipal()
	tk, err := tix.Create(ctx, user, &tickets.NewTicket{Title: "t", Status: tickets.StatusOpen})
	require.NoError(t, err)
	_, err = tix.ImportWorkflow(ctx, user, &tickets.Workflow{Ticket: tk.ID, Stage: tickets.StageDevWorking,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Dev: "dev"}})
	require.NoError(t, err)
	_, err = tix.Claim(ctx, user, tk.ID, &tickets.Machine{ID: "A"})
	require.NoError(t, err)
	a, b := &tally{}, &tally{}
	engA := New(Options{Tickets: tix, Journal: stA.WorkflowJournal, Deliveries: stA.WorkflowDeliveries, Sessions: stA.WorkflowSessions, Effects: a, Machine: "A", Logger: log})
	engB := New(Options{Tickets: tix, Journal: stB.WorkflowJournal, Deliveries: stB.WorkflowDeliveries, Sessions: stB.WorkflowSessions, Effects: b, Machine: "B", Logger: log})
	_, err = engA.Change(ctx, ident.AgentPrincipal("dev", tk.ID), tk.ID, &tickets.WorkflowChange{
		Event: tickets.WorkflowSubmit{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorAgent, Agent: "dev"}},
			PRs: []tickets.PullRequest{{ID: "pr", Head: "h"}}},
		Message: &tickets.NewWorkflowMessage{Body: "HANDOVER"}})
	require.NoError(t, err)
	_, err = engA.Change(ctx, user, tk.ID, &tickets.WorkflowChange{Event: tickets.WorkflowPRMerged{
		WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorSystem}}, PR: "pr", Head: "h"}})
	require.NoError(t, err)
	require.Equal(t, []string{"HANDOVER"}, a.messages)
	require.Contains(t, a.effects, tickets.EffectTellUserMergedWithoutReview)

	_, err = tix.Release(ctx, user, tk.ID, "A")
	require.NoError(t, err)
	_, err = tix.Claim(ctx, user, tk.ID, &tickets.Machine{ID: "B"})
	require.NoError(t, err)
	engB.RetryTicket(ctx, tk.ID)
	require.NoError(t, engB.Resume(ctx))
	assert.Empty(t, b.messages, "already delivered by host A")
	assert.Empty(t, b.effects, "the user was told by host A")
}

// The other way round: what the first host hadn't got to is done by the new one.
func TestReview281bAMovedTicketFinishesWhatIsOwed(t *testing.T) {
	ctx, log, _, _, tix := openEngineTest(t)
	stB := openStateOnly(t, log)
	user := ident.UserPrincipal()
	tk, err := tix.Create(ctx, user, &tickets.NewTicket{Title: "t", Status: tickets.StatusOpen})
	require.NoError(t, err)
	_, err = tix.ImportWorkflow(ctx, user, &tickets.Workflow{Ticket: tk.ID, Stage: tickets.StageDevWorking,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Dev: "dev"}})
	require.NoError(t, err)
	_, err = tix.ChangeWorkflow(ctx, ident.AgentPrincipal("dev", tk.ID), tk.ID, &tickets.WorkflowChange{
		Event: tickets.WorkflowSubmit{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorAgent, Agent: "dev"}},
			PRs: []tickets.PullRequest{{ID: "pr", Head: "h"}}},
		Message: &tickets.NewWorkflowMessage{Body: "HANDOVER"}})
	require.NoError(t, err)
	_, err = tix.Claim(ctx, user, tk.ID, &tickets.Machine{ID: "B"})
	require.NoError(t, err)
	b := &tally{}
	engB := New(Options{Tickets: tix, Journal: stB.WorkflowJournal, Deliveries: stB.WorkflowDeliveries, Sessions: stB.WorkflowSessions, Effects: b, Machine: "B", Logger: log})
	engB.RetryTicket(ctx, tk.ID)
	assert.Equal(t, []string{"HANDOVER"}, b.messages)
}
