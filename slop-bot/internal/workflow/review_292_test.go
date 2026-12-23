package workflow

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func mergedUnreviewed(t *testing.T, claim ident.MachineID) (tickets.TicketingSystem, ident.TicketID, func(ident.MachineID, *tally) *Engine) {
	ctx, log, st, _, tix := openEngineTest(t)
	user := ident.UserPrincipal()
	tk, err := tix.Create(ctx, user, &tickets.NewTicket{Title: "t", Status: tickets.StatusOpen})
	require.NoError(t, err)
	_, err = tix.ImportWorkflow(ctx, user, &tickets.Workflow{Ticket: tk.ID, Stage: tickets.StageDevWorking,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Dev: "dev"}})
	require.NoError(t, err)
	if claim != "" {
		_, err = tix.Claim(ctx, user, tk.ID, &tickets.Machine{ID: claim})
		require.NoError(t, err)
	}
	return tix, tk.ID, func(m ident.MachineID, h *tally) *Engine {
		return New(Options{Tickets: tix, Journal: st.WorkflowJournal, Sessions: st.WorkflowSessions, Effects: h, Machine: m, Logger: log})
	}
}

func submitAndMerge(t *testing.T, eng *Engine, id ident.TicketID) {
	_, err := eng.Change(t.Context(), ident.AgentPrincipal("dev", id), id, &tickets.WorkflowChange{
		Event: tickets.WorkflowSubmit{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorAgent, Agent: "dev"}},
			PRs: []tickets.PullRequest{{ID: "pr", Head: "h"}}},
		Message: &tickets.NewWorkflowMessage{Body: "HANDOVER"}})
	require.NoError(t, err)
	_, err = eng.Change(t.Context(), ident.UserPrincipal(), id, &tickets.WorkflowChange{Event: tickets.WorkflowPRMerged{
		WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorSystem}}, PR: "pr", Head: "h"}})
	require.NoError(t, err)
}

// A slop-bot on its own keeps its tickets in a local file and claims nothing.
// A restart must not repeat what it has done.
func TestASingleHostRepeatsNothingAfterARestart(t *testing.T) {
	_, id, engine := mergedUnreviewed(t, "")
	before, after := &tally{}, &tally{}
	submitAndMerge(t, engine("", before), id)
	assert.Equal(t, []string{"HANDOVER"}, before.messages, "delivered once, also without a restart")
	restarted := engine("", after)
	require.NoError(t, restarted.Resume(t.Context()))
	restarted.RetryTicket(t.Context(), id)
	assert.Empty(t, after.messages)
	assert.Empty(t, after.effects)
}

// The claim goes while an effect is being carried out: what was done isn't
// done again on every later event.
type onEffect struct {
	*tally
	do func()
}

func (o *onEffect) WorkflowEffect(ctx context.Context, id ident.TicketID, ev tickets.WorkflowEvent, wf *tickets.Workflow, e tickets.Effect, kids []ident.TicketID) error {
	err := o.tally.WorkflowEffect(ctx, id, ev, wf, e, kids)
	o.do()
	return err
}

func TestAClaimLostDuringAnEffectDoesNotRepeatIt(t *testing.T) {
	tix, id, engine := mergedUnreviewed(t, "A")
	h := &tally{}
	eng := engine("A", h)
	_, err := eng.Change(t.Context(), ident.AgentPrincipal("dev", id), id, &tickets.WorkflowChange{
		Event: tickets.WorkflowSubmit{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorAgent, Agent: "dev"}},
			PRs: []tickets.PullRequest{{ID: "pr", Head: "h"}}}})
	require.NoError(t, err)
	eng.SetEffects(&onEffect{tally: h, do: func() {
		_, _ = tix.Release(t.Context(), ident.UserPrincipal(), id, "A")
	}})
	_, _ = eng.Change(t.Context(), ident.UserPrincipal(), id, &tickets.WorkflowChange{Event: tickets.WorkflowPRMerged{
		WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorSystem}}, PR: "pr", Head: "h"}})
	for range 3 {
		eng.RetryTicket(t.Context(), id)
	}
	n := 0
	for _, e := range h.effects {
		if e == tickets.EffectTellUserMergedWithoutReview {
			n++
		}
	}
	assert.Equal(t, 1, n, "times the user was told")
}
