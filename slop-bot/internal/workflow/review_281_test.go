package workflow

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func byUser() tickets.WorkflowEventBase {
	return tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}}
}

// Of several devs who worked a ticket, the current one is the latest.
func TestReview281TheCurrentDevStaysTheLatest(t *testing.T) {
	ctx, log, st, _, tix := openEngineTest(t)
	tk, err := tix.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "t", Status: tickets.StatusOpen})
	require.NoError(t, err)
	wf := &tickets.Workflow{Ticket: tk.ID, Stage: tickets.StageDevWorking, Ctx: tickets.WorkflowCtx{
		Kind: tickets.WorkflowTask, Dev: "dev-now", Workers: []ident.AgentID{"dev-1", "dev-2", "dev-3", "dev-now"}}}
	eng := New(Options{Tickets: tix, Journal: st.WorkflowJournal, Sessions: st.WorkflowSessions, Logger: log})
	for i := range 20 {
		eng.syncSessions(ctx, wf)
		got, err := st.WorkflowSessions.LatestForRole(ctx, tk.ID, "dev")
		require.NoError(t, err)
		require.Equal(t, ident.AgentID("dev-now"), got, "after sync %d", i+1)
	}
}

// A lead that also worked a child task keeps its role on the epic, and the
// task's roles are still rebuilt.
func TestReview281ALeadWhoWorkedATask(t *testing.T) {
	ctx, log, st, _, tix := openEngineTest(t)
	eng := New(Options{Tickets: tix, Journal: st.WorkflowJournal, Sessions: st.WorkflowSessions, Logger: log})
	eng.syncSessions(ctx, &tickets.Workflow{Ticket: "1", Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic, Lead: "lead"}})
	eng.syncSessions(ctx, &tickets.Workflow{Ticket: "2", Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: "lead", Dev: "dev", Workers: []ident.AgentID{"dev", "lead"}}})
	task, err := st.WorkflowSessions.ForTicket(ctx, "2")
	require.NoError(t, err)
	assert.Contains(t, task, ident.AgentID("dev"), "%v", task)
	epic, err := st.WorkflowSessions.LatestForRole(ctx, "1", "lead")
	require.NoError(t, err)
	assert.Equal(t, ident.AgentID("lead"), epic)
}

func TestReview281TimesSurviveASave(t *testing.T) {
	ctx, _, st, _, _ := openEngineTest(t)
	require.NoError(t, st.WorkflowJournal.Put(ctx, &state.WorkflowJournalEntry{RequestID: "r", TicketID: "1", Principal: "{}", Change: "{}"}))
	e, err := st.WorkflowJournal.Get(ctx, "r")
	require.NoError(t, err)
	assert.Equal(t, 2026, e.CreatedAt.Year(), e.CreatedAt.String())
	require.NoError(t, st.WorkflowJournal.Save(ctx, e))
	again, err := st.WorkflowJournal.Get(ctx, "r")
	require.NoError(t, err)
	assert.Equal(t, e.CreatedAt, again.CreatedAt)
}

type blockOn struct {
	ticket   ident.TicketID
	entered  chan struct{}
	let      chan struct{}
	stopped  map[ident.TicketID]int
	onEffect func(ident.TicketID)
}

func (b *blockOn) WorkflowEffect(_ context.Context, id ident.TicketID, _ tickets.WorkflowEvent, _ *tickets.Workflow, _ tickets.Effect, _ []ident.TicketID) error {
	b.stopped[id]++
	if b.onEffect != nil {
		b.onEffect(id)
	}
	return nil
}
func (b *blockOn) DeliverWorkflowMessage(context.Context, *tickets.Workflow, tickets.WorkflowMessage) error {
	return nil
}

// Resume read its list before another caller finished one of the entries.
func TestReview281ResumeDoesNotRepeatAFinishedEffect(t *testing.T) {
	ctx, log, st, _, tix := openEngineTest(t)
	b := &blockOn{stopped: map[ident.TicketID]int{}}
	eng := New(Options{Tickets: tix, Journal: st.WorkflowJournal, Deliveries: st.WorkflowDeliveries, Sessions: st.WorkflowSessions, Effects: b, Logger: log})
	change, err := encodeChange(&tickets.WorkflowChange{Event: tickets.WorkflowCancel{WorkflowEventBase: byUser()}})
	require.NoError(t, err)
	by, err := encodePrincipal(ident.UserPrincipal())
	require.NoError(t, err)
	var ids []ident.TicketID
	for _, r := range []string{"first", "second"} {
		tk, err := tix.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: r, Status: tickets.StatusOpen})
		require.NoError(t, err)
		_, err = tix.EnsureWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{Ticket: tk.ID, Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}})
		require.NoError(t, err)
		ids = append(ids, tk.ID)
		require.NoError(t, st.WorkflowJournal.Put(ctx, &state.WorkflowJournalEntry{RequestID: r, TicketID: tk.ID, Principal: by, Change: change,
			State: state.WorkflowEffects, Effects: []string{string(tickets.EffectStopLiveAgents)}}))
	}
	// While Resume is on the first entry, an event for the second ticket
	// finishes its entry.
	b.onEffect = func(id ident.TicketID) {
		if id == ids[0] {
			eng.RetryTicket(ctx, ids[1])
		}
	}
	require.NoError(t, eng.Resume(ctx))
	assert.Equal(t, 1, b.stopped[ids[1]])
}

// The user's console is on one host, the ticket is worked on another.
func TestReview281TheUserCancelsATicketAnotherHostWorks(t *testing.T) {
	ctx, log, stA, _, tix := openEngineTest(t)
	stB := openStateOnly(t, log)
	tk, err := tix.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "t", Status: tickets.StatusOpen})
	require.NoError(t, err)
	_, err = tix.EnsureWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{Ticket: tk.ID, Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}})
	require.NoError(t, err)
	_, err = tix.Claim(ctx, ident.UserPrincipal(), tk.ID, &tickets.Machine{ID: "A"})
	require.NoError(t, err)
	a, b := &blockOn{stopped: map[ident.TicketID]int{}}, &blockOn{stopped: map[ident.TicketID]int{}}
	engA := New(Options{Tickets: tix, Journal: stA.WorkflowJournal, Deliveries: stA.WorkflowDeliveries, Sessions: stA.WorkflowSessions, Effects: a, Machine: "A", Logger: log})
	engB := New(Options{Tickets: tix, Journal: stB.WorkflowJournal, Deliveries: stB.WorkflowDeliveries, Sessions: stB.WorkflowSessions, Effects: b, Machine: "B", Logger: log})
	_, err = engB.Change(ctx, ident.UserPrincipal(), tk.ID, &tickets.WorkflowChange{Event: tickets.WorkflowCancel{WorkflowEventBase: byUser()}})
	require.NoError(t, err, "the user may cancel from any host")
	engA.RetryTicket(ctx, tk.ID) // the ticket event reaches the host that has it
	assert.Equal(t, 1, a.stopped[tk.ID], "the host with the agent stops it")
	assert.Zero(t, b.stopped[tk.ID])
}

// An epic's children are often on different hosts.
func TestReview281CancellingAnEpicWithAChildOnAnotherHost(t *testing.T) {
	ctx, log, st, _, tix := openEngineTest(t)
	var ids []ident.TicketID
	for range 2 {
		tk, err := tix.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "child", Status: tickets.StatusOpen})
		require.NoError(t, err)
		_, err = tix.EnsureWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{Ticket: tk.ID, Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}})
		require.NoError(t, err)
		ids = append(ids, tk.ID)
	}
	_, err := tix.Claim(ctx, ident.UserPrincipal(), ids[0], &tickets.Machine{ID: "B"})
	require.NoError(t, err)
	eng := New(Options{Tickets: tix, Journal: st.WorkflowJournal, Deliveries: st.WorkflowDeliveries, Sessions: st.WorkflowSessions, Effects: noEffects{}, Machine: "A", Logger: log})
	err = eng.cancelChildren(ctx, ids)
	assert.NoError(t, err)
	for _, id := range ids {
		wf, err := tix.GetWorkflow(ctx, id)
		require.NoError(t, err)
		assert.Equal(t, tickets.StageCancelled, wf.Stage, "child %s", id)
	}

}
