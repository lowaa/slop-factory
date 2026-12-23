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

// aTicketWithMessage leaves one workflow message waiting on the row.
func aTicketWithMessage(t *testing.T, tix tickets.TicketingSystem) ident.TicketID {
	t.Helper()
	ctx := context.Background()
	user := ident.UserPrincipal()
	tk, err := tix.Create(ctx, user, &tickets.NewTicket{Title: "t", Status: tickets.StatusOpen})
	require.NoError(t, err)
	_, err = tix.ImportWorkflow(ctx, user, &tickets.Workflow{
		Ticket: tk.ID, Stage: tickets.StageDevWorking,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Dev: "dev", Lead: "lead"},
	})
	require.NoError(t, err)
	_, err = tix.ChangeWorkflow(ctx, ident.AgentPrincipal("dev", tk.ID), tk.ID, &tickets.WorkflowChange{
		Event: tickets.WorkflowSubmit{WorkflowEventBase: tickets.WorkflowEventBase{
			Who: tickets.Actor{Kind: tickets.ActorAgent, Agent: "dev"}},
			PRs: []tickets.PullRequest{{ID: "pr", Head: "h"}}},
		Message: &tickets.NewWorkflowMessage{Body: "HANDOVER"},
	})
	require.NoError(t, err)
	return tk.ID
}

// A refused close counts as pending: the ticket's messages stay held back by
// both RetryTicket and Resume until the user ends the discussion.
func TestDiscussionWaitingEntryHoldsMessagesUntilResolved(t *testing.T) {
	for _, retry := range []string{"RetryTicket", "Resume"} {
		t.Run(retry, func(t *testing.T) {
			ctx, log, st, _, tix := openEngineTest(t)
			user := ident.UserPrincipal()
			id := aTicketWithMessage(t, tix)
			status := tickets.StatusDiscussion
			_, err := tix.Update(ctx, user, id, &tickets.TicketChange{Status: &status})
			require.NoError(t, err)
			h := &tally{}
			eng := New(Options{Tickets: tix, Journal: st.WorkflowJournal,
				Sessions: st.WorkflowSessions, Effects: h, Logger: log})

			_, err = eng.Change(ctx, ident.AgentPrincipal("lead", id), id, &tickets.WorkflowChange{
				Event: tickets.WorkflowCancel{WorkflowEventBase: tickets.WorkflowEventBase{
					Who: tickets.Actor{Kind: tickets.ActorAgent, Agent: "lead"}}},
			})
			require.ErrorIs(t, err, tickets.ErrWorkflowRefused)
			entries, err := st.WorkflowJournal.ForTicket(ctx, id)
			require.NoError(t, err)
			require.Len(t, entries, 1)
			require.Equal(t, state.WorkflowWaiting, entries[0].State)

			retryNow := eng.RetryTicket
			if retry == "Resume" {
				retryNow = func(ctx context.Context, id ident.TicketID) { assert.NoError(t, eng.Resume(ctx)) }
			}
			retryNow(ctx, id)
			assert.Empty(t, h.messages, "messages wait for the discussion to end")

			inProgress := tickets.StatusInProgress
			_, err = tix.Update(ctx, user, id, &tickets.TicketChange{Status: &inProgress})
			require.NoError(t, err)
			retryNow(ctx, id)
			assert.Equal(t, []string{"HANDOVER"}, h.messages)
			entries, err = st.WorkflowJournal.ForTicket(ctx, id)
			require.NoError(t, err)
			assert.Empty(t, entries)
		})
	}
}

type failOnEffect struct {
	*tally
	fail tickets.Effect
}

func (f *failOnEffect) WorkflowEffect(ctx context.Context, id ident.TicketID, ev tickets.WorkflowEvent, wf *tickets.Workflow, e tickets.Effect, children []ident.TicketID) error {
	if e == f.fail {
		return errors.New("effect failed")
	}
	return f.tally.WorkflowEffect(ctx, id, ev, wf, e, children)
}

func seedEntry(t *testing.T, st *state.State, id ident.TicketID, requestID string, change *tickets.WorkflowChange, entry *state.WorkflowJournalEntry) {
	t.Helper()
	ctx := context.Background()
	changeJSON, err := encodeChange(change)
	require.NoError(t, err)
	principalJSON, err := encodePrincipal(ident.UserPrincipal())
	require.NoError(t, err)
	entry.RequestID = requestID
	entry.TicketID = id
	entry.Principal = principalJSON
	entry.Change = changeJSON
	require.NoError(t, st.WorkflowJournal.Put(ctx, entry))
}

// An entry with some effects applied holds the ticket's messages back.
func TestPartWayEffectsHoldMessagesBack(t *testing.T) {
	ctx, log, st, _, tix := openEngineTest(t)
	id := aTicketWithMessage(t, tix)
	change := &tickets.WorkflowChange{Event: tickets.WorkflowPRMerged{
		WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorSystem}}, PR: "pr", Head: "h"}}
	seedEntry(t, st, id, "part-way", change, &state.WorkflowJournalEntry{
		State: state.WorkflowEffects, Applied: 1,
		Effects: []string{string(tickets.EffectStopLiveAgents), string(tickets.EffectTellUserMergedWithoutReview)},
	})
	h := &failOnEffect{tally: &tally{}, fail: tickets.EffectTellUserMergedWithoutReview}
	eng := New(Options{Tickets: tix, Journal: st.WorkflowJournal,
		Sessions: st.WorkflowSessions, Effects: h, Logger: log})
	eng.RetryTicket(ctx, id)
	assert.Empty(t, h.messages, "effects are part-way done, so the messages wait")

	h.fail = ""
	eng.RetryTicket(ctx, id)
	assert.Equal(t, []string{"HANDOVER"}, h.messages)
}

// A plain pending entry applied nothing, so it does not hold messages back.
func TestPendingEntryDoesNotHoldMessagesBack(t *testing.T) {
	ctx, log, st, _, tix := openEngineTest(t)
	id := aTicketWithMessage(t, tix)
	change := &tickets.WorkflowChange{Event: tickets.WorkflowCancel{
		WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}}}}
	seedEntry(t, st, id, "pending", change, &state.WorkflowJournalEntry{State: state.WorkflowPending})
	h := &tally{}
	eng := New(Options{Tickets: &unreachableTickets{TicketingSystem: tix}, Journal: st.WorkflowJournal,
		Sessions: st.WorkflowSessions, Effects: h, Logger: log})
	eng.RetryTicket(ctx, id)
	assert.Equal(t, []string{"HANDOVER"}, h.messages)
	entries, err := st.WorkflowJournal.ForTicket(ctx, id)
	require.NoError(t, err)
	assert.Len(t, entries, 1, "the pending entry stays for a later retry")
}

type unreachableTickets struct{ tickets.TicketingSystem }

func (unreachableTickets) ChangeWorkflow(context.Context, ident.Principal, ident.TicketID, *tickets.WorkflowChange) (*tickets.WorkflowResult, error) {
	return nil, tickets.ErrUnreachable
}

// An entry whose effects have not started holds nothing back either.
func TestEffectsNotStartedDoNotHoldMessagesBack(t *testing.T) {
	ctx, log, st, _, tix := openEngineTest(t)
	id := aTicketWithMessage(t, tix)
	change := &tickets.WorkflowChange{Event: tickets.WorkflowPRMerged{
		WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorSystem}}, PR: "pr", Head: "h"}}
	seedEntry(t, st, id, "unstarted", change, &state.WorkflowJournalEntry{
		State: state.WorkflowEffects, Applied: 0,
		Effects: []string{string(tickets.EffectTellUserMergedWithoutReview)},
	})
	h := &failOnEffect{tally: &tally{}, fail: tickets.EffectTellUserMergedWithoutReview}
	eng := New(Options{Tickets: tix, Journal: st.WorkflowJournal,
		Sessions: st.WorkflowSessions, Effects: h, Logger: log})
	eng.RetryTicket(ctx, id)
	assert.Equal(t, []string{"HANDOVER"}, h.messages)
}

// Resume must finish effects owed on the row even with no journal entry left
// behind by a crash or a claim move.
func TestResumeFinishesPendingRowEffects(t *testing.T) {
	t.Parallel()
	ctx, log, st, _, tix := openEngineTest(t)
	user := ident.UserPrincipal()
	tk, err := tix.Create(ctx, user, &tickets.NewTicket{Title: "t", Status: tickets.StatusOpen})
	require.NoError(t, err)
	_, err = tix.ImportWorkflow(ctx, user, &tickets.Workflow{
		Ticket: tk.ID, Stage: tickets.StageDevWorking,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Dev: "dev", MergedWithoutReview: true,
			PRs: []tickets.PullRequest{{ID: "pr", Head: "h", Merged: true}}},
	})
	require.NoError(t, err)
	_, err = tix.Claim(ctx, user, tk.ID, &tickets.Machine{ID: "A"})
	require.NoError(t, err)
	h := &tally{}
	eng := New(Options{Tickets: tix, Journal: st.WorkflowJournal, Sessions: st.WorkflowSessions,
		Effects: h, Machine: "A", Logger: log})
	require.NoError(t, eng.Resume(ctx))
	assert.Equal(t, []tickets.Effect{tickets.EffectTellUserMergedWithoutReview}, h.effects)
	wf, err := tix.GetWorkflow(ctx, tk.ID)
	require.NoError(t, err)
	assert.Contains(t, wf.AppliedEffects, mergedWithoutReviewKey(tk.ID))
	require.NoError(t, eng.Resume(ctx))
	assert.Equal(t, []tickets.Effect{tickets.EffectTellUserMergedWithoutReview}, h.effects, "a recorded key is not repeated")
}

func TestRetrySkippedBehindASlowChangeLandsWhenItUnlocks(t *testing.T) {
	t.Parallel()
	ctx, log, st, _, tix := openEngineTest(t)
	user := ident.UserPrincipal()
	tk, err := tix.Create(ctx, user, &tickets.NewTicket{Title: "t", Status: tickets.StatusOpen})
	require.NoError(t, err)
	_, err = tix.ImportWorkflow(ctx, user, &tickets.Workflow{
		Ticket: tk.ID, Stage: tickets.StageDevWorking,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Dev: "dev", Lead: "lead"},
	})
	require.NoError(t, err)
	status := tickets.StatusDiscussion
	_, err = tix.Update(ctx, user, tk.ID, &tickets.TicketChange{Status: &status})
	require.NoError(t, err)
	eng := New(Options{Tickets: tix, Journal: st.WorkflowJournal, Sessions: st.WorkflowSessions,
		Effects: &tally{}, Logger: log})
	_, err = eng.Change(ctx, ident.AgentPrincipal("lead", tk.ID), tk.ID, &tickets.WorkflowChange{
		Event: tickets.WorkflowCancel{WorkflowEventBase: tickets.WorkflowEventBase{
			Who: tickets.Actor{Kind: tickets.ActorAgent, Agent: "lead"}}},
	})
	require.ErrorIs(t, err, tickets.ErrWorkflowRefused)
	inProgress := tickets.StatusInProgress
	_, err = tix.Update(ctx, user, tk.ID, &tickets.TicketChange{Status: &inProgress})
	require.NoError(t, err)

	unlock, err := eng.lockTicket(ctx, tk.ID)
	require.NoError(t, err)
	eng.RetryTicket(ctx, tk.ID)
	entries, err := st.WorkflowJournal.ForTicket(ctx, tk.ID)
	require.NoError(t, err)
	require.Len(t, entries, 1, "the busy lock skipped the retry")
	unlock()
	entries, err = st.WorkflowJournal.ForTicket(ctx, tk.ID)
	require.NoError(t, err)
	assert.Empty(t, entries, "the retry ran once the lock was free")
}

type leadEffects struct {
	tally
	delivered []string
	roles     map[string]string
}

func (e *leadEffects) WorkflowMessageRole(_ *tickets.Workflow, msg tickets.WorkflowMessage) string {
	return e.roles[msg.Body]
}

func (e *leadEffects) DeliverWorkflowMessage(_ context.Context, _ *tickets.Workflow, msg tickets.WorkflowMessage) error {
	e.delivered = append(e.delivered, msg.Body)
	return nil
}

func TestEpicHostDeliversItsChildsLeadMessage(t *testing.T) {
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
	_, err = tix.Claim(ctx, user, epic.ID, &tickets.Machine{ID: "epic-host"})
	require.NoError(t, err)
	_, err = tix.Claim(ctx, user, child.ID, &tickets.Machine{ID: "task-host"})
	require.NoError(t, err)
	_, err = tix.ChangeWorkflow(ctx, user, child.ID, &tickets.WorkflowChange{
		Event: tickets.WorkflowPRMerged{WorkflowEventBase: tickets.WorkflowEventBase{
			Who: tickets.Actor{Kind: tickets.ActorSystem}}, PR: "pr", Head: "h"},
		Message: &tickets.NewWorkflowMessage{Body: "LEAD NOTE"},
	})
	require.NoError(t, err)
	eff := &leadEffects{roles: map[string]string{"LEAD NOTE": "lead"}}
	eng := New(Options{Tickets: tix, Journal: st.WorkflowJournal, Sessions: st.WorkflowSessions,
		Effects: eff, Machine: "epic-host", Logger: log})
	require.NoError(t, eng.Resume(ctx))
	assert.Equal(t, []string{"LEAD NOTE"}, eff.delivered)
	wf, err := tix.GetWorkflow(ctx, child.ID)
	require.NoError(t, err)
	assert.EqualValues(t, 1, wf.DeliveredMessageID)
}
