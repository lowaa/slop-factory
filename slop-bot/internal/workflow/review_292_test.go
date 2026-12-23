package workflow

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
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
	moved := false
	eng.SetEffects(&onEffect{tally: h, do: func() {
		if moved {
			return
		}
		moved = true
		_, err := tix.Release(t.Context(), ident.UserPrincipal(), id, "A")
		require.NoError(t, err)
		_, err = tix.Claim(t.Context(), ident.UserPrincipal(), id, &tickets.Machine{ID: "B"})
		require.NoError(t, err)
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

// The claim goes while a hand-over message is being delivered: retrying the
// journal entry must not deliver that message again on every event.
type onMessage struct {
	*tally
	do func()
}

func (o *onMessage) DeliverWorkflowMessage(ctx context.Context, wf *tickets.Workflow, msg tickets.WorkflowMessage) error {
	err := o.tally.DeliverWorkflowMessage(ctx, wf, msg)
	o.do()
	return err
}

func TestAClaimLostDuringMessageDeliveryDoesNotRepeatIt(t *testing.T) {
	tix, id, engine := mergedUnreviewed(t, "A")
	h := &tally{}
	eng := engine("A", h)
	_, err := eng.Change(t.Context(), ident.AgentPrincipal("dev", id), id, &tickets.WorkflowChange{
		Event: tickets.WorkflowSubmit{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorAgent, Agent: "dev"}},
			PRs: []tickets.PullRequest{{ID: "pr", Head: "h"}}}})
	require.NoError(t, err)
	moved := false
	eng.SetEffects(&onMessage{tally: h, do: func() {
		if moved {
			return
		}
		moved = true
		_, err := tix.Release(t.Context(), ident.UserPrincipal(), id, "A")
		require.NoError(t, err)
		_, err = tix.Claim(t.Context(), ident.UserPrincipal(), id, &tickets.Machine{ID: "B"})
		require.NoError(t, err)
	}})
	_, _ = eng.Change(t.Context(), ident.UserPrincipal(), id, &tickets.WorkflowChange{
		Event: tickets.WorkflowPRMerged{
			WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorSystem}}, PR: "pr", Head: "h"},
		Message: &tickets.NewWorkflowMessage{Body: "AFTER"}})
	for range 3 {
		eng.RetryTicket(t.Context(), id)
	}
	n := 0
	for _, m := range h.messages {
		if m == "AFTER" {
			n++
		}
	}
	assert.Equal(t, 1, n, "times the message was delivered")
}

// A transient progress write failure after an effect must not make the next
// retry apply that effect again because the row is missing its key.
type failProgressOnce struct {
	tickets.TicketingSystem
	fail bool
}

func (f *failProgressOnce) RecordWorkflowProgress(ctx context.Context, by ident.Principal, id ident.TicketID, machine ident.MachineID, progress *tickets.WorkflowProgress) (*tickets.Workflow, error) {
	if f.fail && progress != nil && len(progress.AppliedEffects) > 0 {
		f.fail = false
		return nil, errors.New("temporary ticketing failure")
	}
	return f.TicketingSystem.RecordWorkflowProgress(ctx, by, id, machine, progress)
}

func TestATransientProgressFailureDoesNotRepeatAnEffect(t *testing.T) {
	ctx, log, st, _, tix := openEngineTest(t)
	user := ident.UserPrincipal()
	tk, err := tix.Create(ctx, user, &tickets.NewTicket{Title: "t", Status: tickets.StatusOpen})
	require.NoError(t, err)
	_, err = tix.ImportWorkflow(ctx, user, &tickets.Workflow{Ticket: tk.ID, Stage: tickets.StageDevWorking,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Dev: "dev"}})
	require.NoError(t, err)
	_, err = tix.Claim(ctx, user, tk.ID, &tickets.Machine{ID: "A"})
	require.NoError(t, err)
	h := &tally{}
	fp := &failProgressOnce{TicketingSystem: tix, fail: true}
	eng := New(Options{Tickets: fp, Journal: st.WorkflowJournal,
		Sessions: st.WorkflowSessions, Effects: h, Machine: "A", Logger: log})
	_, err = eng.Change(ctx, ident.AgentPrincipal("dev", tk.ID), tk.ID, &tickets.WorkflowChange{
		Event: tickets.WorkflowSubmit{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorAgent, Agent: "dev"}},
			PRs: []tickets.PullRequest{{ID: "pr", Head: "h"}}}})
	require.NoError(t, err)
	_, err = eng.Change(ctx, user, tk.ID, &tickets.WorkflowChange{Event: tickets.WorkflowPRMerged{
		WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorSystem}}, PR: "pr", Head: "h"}})
	require.Error(t, err, "the transient progress write failed")
	fp.fail = true
	eng.RetryTicket(ctx, tk.ID) // another transient failure leaves the entry to retry
	fp.fail = true
	require.NoError(t, eng.Resume(ctx), "a restarted host also leaves the pending entry to retry")
	for range 3 {
		eng.RetryTicket(ctx, tk.ID)
	}
	n := 0
	for _, e := range h.effects {
		if e == tickets.EffectTellUserMergedWithoutReview {
			n++
		}
	}
	assert.Equal(t, 1, n, "times the effect ran")
}

// A retry that finds the effect key already on the row doesn't repeat it.
func TestAnAppliedEffectAlreadyOnTheRowIsSkipped(t *testing.T) {
	ctx, log, st, _, tix := openEngineTest(t)
	user := ident.UserPrincipal()
	tk, err := tix.Create(ctx, user, &tickets.NewTicket{Title: "t", Status: tickets.StatusOpen})
	require.NoError(t, err)
	_, err = tix.ImportWorkflow(ctx, user, &tickets.Workflow{Ticket: tk.ID, Stage: tickets.StageDevWorking,
		Ctx:            tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Dev: "dev"},
		AppliedEffects: []string{mergedWithoutReviewKey(tk.ID)}})
	require.NoError(t, err)
	_, err = tix.Claim(ctx, user, tk.ID, &tickets.Machine{ID: "A"})
	require.NoError(t, err)
	change := &tickets.WorkflowChange{Event: tickets.WorkflowPRMerged{
		WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorSystem}}, PR: "pr", Head: "h"}}
	changeJSON, err := encodeChange(change)
	require.NoError(t, err)
	principalJSON, err := encodePrincipal(user)
	require.NoError(t, err)
	entry := &state.WorkflowJournalEntry{RequestID: "already-on-row", TicketID: tk.ID, Principal: principalJSON,
		Change: changeJSON, State: state.WorkflowEffects, Applied: 1,
		Effects: []string{string(tickets.EffectTellUserMergedWithoutReview)}}
	require.NoError(t, st.WorkflowJournal.Put(ctx, entry))
	h := &tally{}
	eng := New(Options{Tickets: tix, Journal: st.WorkflowJournal, Sessions: st.WorkflowSessions,
		Effects: h, Machine: "A", Logger: log})
	_, err = eng.runEntry(ctx, entry)
	require.NoError(t, err)
	assert.Empty(t, h.effects, "the effect already recorded on the row is not repeated")
}

// A claim moved after a transient failure: retrying the applied effect's key
// on the row is refused, so the entry ends instead of living on.
func TestAClaimLostWhileRetryingAnAppliedEffectEndsTheEntry(t *testing.T) {
	ctx, log, st, _, tix := openEngineTest(t)
	user := ident.UserPrincipal()
	tk, err := tix.Create(ctx, user, &tickets.NewTicket{Title: "t", Status: tickets.StatusOpen})
	require.NoError(t, err)
	_, err = tix.ImportWorkflow(ctx, user, &tickets.Workflow{Ticket: tk.ID, Stage: tickets.StageDevWorking,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Dev: "dev"}})
	require.NoError(t, err)
	_, err = tix.Claim(ctx, user, tk.ID, &tickets.Machine{ID: "A"})
	require.NoError(t, err)
	h := &tally{}
	fp := &failProgressOnce{TicketingSystem: tix, fail: true}
	eng := New(Options{Tickets: fp, Journal: st.WorkflowJournal, Sessions: st.WorkflowSessions,
		Effects: h, Machine: "A", Logger: log})
	_, err = eng.Change(ctx, ident.AgentPrincipal("dev", tk.ID), tk.ID, &tickets.WorkflowChange{
		Event: tickets.WorkflowSubmit{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorAgent, Agent: "dev"}},
			PRs: []tickets.PullRequest{{ID: "pr", Head: "h"}}}})
	require.NoError(t, err)
	_, err = eng.Change(ctx, user, tk.ID, &tickets.WorkflowChange{Event: tickets.WorkflowPRMerged{
		WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorSystem}}, PR: "pr", Head: "h"}})
	require.Error(t, err)
	_, err = tix.Release(ctx, user, tk.ID, "A")
	require.NoError(t, err)
	_, err = tix.Claim(ctx, user, tk.ID, &tickets.Machine{ID: "B"})
	require.NoError(t, err)
	eng.RetryTicket(ctx, tk.ID)
	left, err := st.WorkflowJournal.ForTicket(ctx, tk.ID)
	require.NoError(t, err)
	assert.Empty(t, left, "the refused entry is ended")
	assert.Len(t, h.effects, 1, "the effect is not repeated")
}

// Two effects in one entry: the claim goes during the first, but the live
// agents on this host still have to be stopped before the entry ends.
func TestAClaimLostDuringAnEffectStillStopsLiveAgents(t *testing.T) {
	ctx, log, st, _, tix := openEngineTest(t)
	user := ident.UserPrincipal()
	tk, err := tix.Create(ctx, user, &tickets.NewTicket{Title: "t", Status: tickets.StatusOpen})
	require.NoError(t, err)
	_, err = tix.ImportWorkflow(ctx, user, &tickets.Workflow{Ticket: tk.ID, Stage: tickets.StageDevWorking,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Dev: "dev"}})
	require.NoError(t, err)
	_, err = tix.Claim(ctx, user, tk.ID, &tickets.Machine{ID: "A"})
	require.NoError(t, err)
	change := &tickets.WorkflowChange{Event: tickets.WorkflowPRMerged{
		WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorSystem}}, PR: "pr", Head: "h"}}
	changeJSON, err := encodeChange(change)
	require.NoError(t, err)
	principalJSON, err := encodePrincipal(user)
	require.NoError(t, err)
	entry := &state.WorkflowJournalEntry{RequestID: "two-effects", TicketID: tk.ID, Principal: principalJSON,
		Change: changeJSON, State: state.WorkflowEffects,
		Effects: []string{string(tickets.EffectTellUserMergedWithoutReview), string(tickets.EffectStopLiveAgents)}}
	require.NoError(t, st.WorkflowJournal.Put(ctx, entry))
	h := &tally{}
	moved := false
	eng := New(Options{Tickets: tix, Journal: st.WorkflowJournal, Sessions: st.WorkflowSessions, Machine: "A", Logger: log,
		Effects: &onEffect{tally: h, do: func() {
			if moved {
				return
			}
			moved = true
			_, err := tix.Release(ctx, user, tk.ID, "A")
			require.NoError(t, err)
			_, err = tix.Claim(ctx, user, tk.ID, &tickets.Machine{ID: "B"})
			require.NoError(t, err)
		}}})
	_, err = eng.runEntry(ctx, entry)
	require.NoError(t, err)
	assert.Equal(t, []tickets.Effect{tickets.EffectTellUserMergedWithoutReview, tickets.EffectStopLiveAgents}, h.effects)
	left, err := st.WorkflowJournal.List(ctx)
	require.NoError(t, err)
	assert.Empty(t, left, "the entry ended once its local agents were stopped")
}
