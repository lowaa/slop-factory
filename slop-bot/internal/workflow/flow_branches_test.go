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

type failingEffects struct {
	effectErr error
	msgErr    error
}

func (f failingEffects) WorkflowEffect(context.Context, ident.TicketID, tickets.WorkflowEvent, *tickets.Workflow, tickets.Effect, []ident.TicketID) error {
	return f.effectErr
}

func (f failingEffects) DeliverWorkflowMessage(context.Context, *tickets.Workflow, tickets.WorkflowMessage) error {
	return f.msgErr
}

func TestHelpersAndNilGuards(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	eng := &Engine{}
	eng.SetEffects(noEffects{})
	var nilEng *Engine
	nilEng.SetEffects(noEffects{})

	ok, err := (&Engine{}).owns(ctx, "1", true)
	require.NoError(t, err)
	assert.True(t, ok)
	_, err = decodeChange("{}")
	require.ErrorIs(t, err, tickets.ErrInvalid)
	_, err = encodeChange(&tickets.WorkflowChange{})
	require.ErrorIs(t, err, tickets.ErrInvalid)
	_, err = decodePrincipal("{")
	require.Error(t, err)

	assert.True(t, terminalAlreadySatisfied(tickets.StageDone, tickets.WorkflowMarkDone{}))
	assert.True(t, terminalAlreadySatisfied(tickets.StageCancelled, tickets.WorkflowCancel{}))
	assert.False(t, terminalAlreadySatisfied(tickets.StageInReview, tickets.WorkflowMarkDone{}))

	assert.True(t, keepsPending(tickets.ErrOutcomeUnknown))
	assert.True(t, keepsPending(tickets.ErrUnreachable))
	assert.True(t, keepsPending(context.Canceled))
	assert.True(t, keepsPending(context.DeadlineExceeded))
	assert.False(t, keepsPending(errors.New("x")))

	assert.True(t, isDiscussionWait(&tickets.WorkflowRefusal{Reason: "waiting for the user's decision"}))
	assert.False(t, isDiscussionWait(errors.New("x")))

	wf, err := (&Engine{}).Of(ctx, "1")
	require.NoError(t, err)
	assert.Nil(t, wf)
	require.NoError(t, eng.deliverMessages(ctx, nil))
	assert.NoError(t, eng.deliverMessage(ctx, &tickets.Workflow{}, tickets.WorkflowMessage{ID: 0}))
	eng.syncSessions(ctx, nil)
	(&Engine{}).syncSessions(ctx, &tickets.Workflow{})
}

func TestOwnershipRejectsMissingAndUnclaimedTickets(t *testing.T) {
	t.Parallel()
	ctx, log, st, _, tix := openEngineTest(t)
	tk, err := tix.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "own"})
	require.NoError(t, err)
	eng := New(Options{Tickets: tix, Machine: "A", Logger: log,
		Journal: st.WorkflowJournal, Deliveries: st.WorkflowDeliveries, Sessions: st.WorkflowSessions,
		Effects: failingEffects{effectErr: errors.New("boom")}})
	_, err = eng.owns(ctx, "missing", true)
	require.Error(t, err)
	ok, err := eng.owns(ctx, tk.ID, true)
	require.NoError(t, err)
	assert.True(t, ok, "an unclaimed ticket can still be changed")
	ok, err = eng.owns(ctx, tk.ID, false)
	require.NoError(t, err)
	assert.False(t, ok, "an unclaimed ticket has no host to deliver for")
}

func TestJournalBranchesAndRecovery(t *testing.T) {
	t.Parallel()
	ctx, log, st, _, tix := openEngineTest(t)
	u := ident.UserPrincipal()
	tk, err := tix.Create(ctx, u, &tickets.NewTicket{Title: "rec"})
	require.NoError(t, err)
	_, err = tix.ImportWorkflow(ctx, u, &tickets.Workflow{
		Ticket: tk.ID, Stage: tickets.StageDone,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask},
	})
	require.NoError(t, err)
	ch := &tickets.WorkflowChange{Event: tickets.WorkflowMarkDone{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}}}}
	chJSON, err := encodeChange(ch)
	require.NoError(t, err)
	byJSON, err := encodePrincipal(u)
	require.NoError(t, err)
	rec := &effectRecorder{}
	eng := New(Options{Tickets: tix, Journal: st.WorkflowJournal, Deliveries: st.WorkflowDeliveries,
		Sessions: st.WorkflowSessions, Effects: rec, Logger: log})

	// Unknown journal state is dropped.
	_, err = eng.runEntry(ctx, &state.WorkflowJournalEntry{RequestID: "unknown", TicketID: tk.ID, Principal: byJSON, Change: chJSON, State: "weird"})
	require.Error(t, err)

	// A row already at the predicted stage recovers the owed effects.
	meta := []byte(`{"from_stage":"in_review","target_stage":"done","effects":["stop_live_agents"]}`)
	entry := &state.WorkflowJournalEntry{
		RequestID: "recover", TicketID: tk.ID, Principal: byJSON, Change: chJSON,
		State: state.WorkflowPending, Meta: meta,
	}
	require.NoError(t, st.WorkflowJournal.Put(ctx, entry))
	res, ok, err := eng.recoverApplied(ctx, entry, ch, tickets.ErrWorkflowRefused)
	require.NoError(t, err)
	require.True(t, ok)
	require.NotNil(t, res)
	assert.Equal(t, []tickets.Effect{tickets.EffectStopLiveAgents}, rec.mu)

	// Malformed meta is an error, not a silent skip.
	badMeta := &state.WorkflowJournalEntry{RequestID: "badmeta", TicketID: tk.ID, Meta: []byte("{")}
	_, _, err = eng.recoverApplied(ctx, badMeta, ch, tickets.ErrWorkflowRefused)
	require.Error(t, err)
	_, _, err = eng.recoverApplied(ctx, badMeta, ch, errors.New("not refused"))
	require.NoError(t, err)
	emptyMeta := &state.WorkflowJournalEntry{RequestID: "emptymeta", TicketID: tk.ID}
	_, ok, err = eng.recoverApplied(ctx, emptyMeta, ch, tickets.ErrWorkflowRefused)
	require.NoError(t, err)
	assert.False(t, ok)

	// A row that moved somewhere unexpected ends the entry instead of
	// waiting forever; the user is told by hosts that can notify them.
	movedTk, err := tix.Create(ctx, u, &tickets.NewTicket{Title: "moved"})
	require.NoError(t, err)
	_, err = tix.ImportWorkflow(ctx, u, &tickets.Workflow{
		Ticket: movedTk.ID, Stage: tickets.StageCancelled,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask},
	})
	require.NoError(t, err)
	moved := &state.WorkflowJournalEntry{
		RequestID: "moved", TicketID: movedTk.ID, Principal: byJSON, Change: chJSON,
		State: state.WorkflowPending, Meta: meta,
	}
	require.NoError(t, st.WorkflowJournal.Put(ctx, moved))
	_, ok, err = eng.recoverApplied(ctx, moved, ch, tickets.ErrWorkflowRefused)
	require.Error(t, err)
	assert.True(t, ok)
	_, err = st.WorkflowJournal.Get(ctx, moved.RequestID)
	assert.ErrorIs(t, err, state.ErrNotFound)

	// A refusal that is not a discussion wait drops the entry.
	handled := &state.WorkflowJournalEntry{RequestID: "drop", TicketID: tk.ID, State: state.WorkflowPending}
	require.NoError(t, st.WorkflowJournal.Put(ctx, handled))
	err = eng.handleChangeError(ctx, handled, &tickets.WorkflowRefusal{Reason: "other"})
	require.Error(t, err)
	handled = &state.WorkflowJournalEntry{RequestID: "wait", TicketID: tk.ID, State: state.WorkflowPending}
	require.NoError(t, st.WorkflowJournal.Put(ctx, handled))
	err = eng.handleChangeError(ctx, handled, &tickets.WorkflowRefusal{Reason: "waiting for the user's decision"})
	require.Error(t, err)

	// An effects entry whose ticket row vanished is dropped.
	require.NoError(t, st.WorkflowJournal.Put(ctx, &state.WorkflowJournalEntry{
		RequestID: "gone", TicketID: "missing", Principal: byJSON, Change: chJSON, State: state.WorkflowEffects,
	}))
	gone, err := st.WorkflowJournal.ForTicket(ctx, "missing")
	require.NoError(t, err)
	require.NotEmpty(t, gone)
	_, err = eng.runEffects(ctx, gone[0], ch)
	require.Error(t, err)
}

func TestEffectsErrorsAndCancelChildren(t *testing.T) {
	t.Parallel()
	ctx, log, st, _, tix := openEngineTest(t)
	u := ident.UserPrincipal()
	parent, err := tix.Create(ctx, u, &tickets.NewTicket{Title: "parent"})
	require.NoError(t, err)
	child, err := tix.Create(ctx, u, &tickets.NewTicket{Title: "child"})
	require.NoError(t, err)
	doneChild, err := tix.Create(ctx, u, &tickets.NewTicket{Title: "done"})
	require.NoError(t, err)
	for _, c := range []struct {
		tk    ident.TicketID
		stage tickets.Stage
	}{{child.ID, tickets.StageDevReady}, {doneChild.ID, tickets.StageDone}} {
		_, err = tix.ImportWorkflow(ctx, u, &tickets.Workflow{
			Ticket: c.tk, Stage: c.stage, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask},
		})
		require.NoError(t, err)
	}
	claimed, err := tix.Create(ctx, u, &tickets.NewTicket{Title: "claimed"})
	require.NoError(t, err)
	_, err = tix.ImportWorkflow(ctx, u, &tickets.Workflow{
		Ticket: claimed.ID, Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask},
	})
	require.NoError(t, err)
	_, err = tix.Claim(ctx, u, claimed.ID, &tickets.Machine{ID: "B"})
	require.NoError(t, err)
	eng := New(Options{Tickets: tix, Machine: "A", Logger: log,
		Journal: st.WorkflowJournal, Deliveries: st.WorkflowDeliveries, Sessions: st.WorkflowSessions})

	// Missing and finished children are skipped; a child claimed by another
	// host is still cancelled because the user may move it from any host.
	require.NoError(t, eng.cancelChildren(ctx, []ident.TicketID{"missing", doneChild.ID, child.ID}))
	require.NoError(t, eng.cancelChildren(ctx, []ident.TicketID{claimed.ID}))
	claimedWF, err := eng.Of(ctx, claimed.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StageCancelled, claimedWF.Stage)
	// The parent ticket is needed only so its id is not the focus here.
	_ = parent

	// An effect error keeps the journal entry and is reported.
	ch := &tickets.WorkflowChange{Event: tickets.WorkflowMarkDone{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}}}}
	chJSON, err := encodeChange(ch)
	require.NoError(t, err)
	byJSON, err := encodePrincipal(u)
	require.NoError(t, err)
	entry := &state.WorkflowJournalEntry{
		RequestID: "eff-fail", TicketID: child.ID, Principal: byJSON, Change: chJSON,
		State: state.WorkflowEffects, Effects: []string{string(tickets.EffectStopLiveAgents)},
	}
	require.NoError(t, st.WorkflowJournal.Put(ctx, entry))
	wf, err := eng.Of(ctx, child.ID)
	require.NoError(t, err)
	require.NotNil(t, wf)
	errEng := New(Options{Tickets: tix, Journal: st.WorkflowJournal, Deliveries: st.WorkflowDeliveries,
		Sessions: st.WorkflowSessions, Effects: failingEffects{effectErr: errors.New("boom"), msgErr: errors.New("boom")}, Logger: log})
	err = errEng.applyEntry(ctx, entry, ch, wf)
	require.Error(t, err)
	// Bad meta in an effects entry is an error.
	entry.Meta = []byte("{")
	err = errEng.applyEntry(ctx, entry, ch, wf)
	require.Error(t, err)

	// A message delivery error is reported by reconcile.
	wfWithMsg := &tickets.Workflow{Ticket: child.ID, Messages: []tickets.WorkflowMessage{{ID: 1, Body: "x"}}}
	require.Error(t, errEng.deliverMessages(ctx, wfWithMsg))
	errEng.reconcileTicket(ctx, child.ID)
	require.Error(t, errEng.deliverMessage(ctx, &tickets.Workflow{}, tickets.WorkflowMessage{ID: 0}))
}
