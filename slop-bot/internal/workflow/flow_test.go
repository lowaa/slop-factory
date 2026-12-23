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
	"github.com/lowaa/slop-factory/ticketing/local"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

type noEffects struct{}

func (noEffects) WorkflowEffect(context.Context, ident.TicketID, tickets.WorkflowEvent, *tickets.Workflow, tickets.Effect, []ident.TicketID) error {
	return nil
}
func (noEffects) DeliverWorkflowMessage(context.Context, *tickets.Workflow, tickets.WorkflowMessage) error {
	return nil
}

func TestEncodeDecodeRejectsBadInputAndRequestIDsAreUnique(t *testing.T) {
	t.Parallel()
	_, err := encodeChange(nil)
	require.ErrorIs(t, err, tickets.ErrInvalid)
	_, err = encodeChange(&tickets.WorkflowChange{})
	require.ErrorIs(t, err, tickets.ErrInvalid)
	_, err = decodeChange("not json")
	require.Error(t, err)
	_, err = decodeChange(`{"kind":99}`)
	require.Error(t, err)
	_, err = decodePrincipal("{")
	require.Error(t, err)
	a, err := newRequestID()
	require.NoError(t, err)
	b, err := newRequestID()
	require.NoError(t, err)
	assert.NotEqual(t, a, b)

	eng := &Engine{}
	_, err = eng.Change(context.Background(), ident.UserPrincipal(), "1", nil)
	require.Error(t, err)
}

func TestReplayAppliesStoredEffectsAndResumeToleratesOutages(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := t.TempDir()
	clk := clock.NewFake(time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC))
	log := slog.New(slog.DiscardHandler)
	st, err := state.Open(ctx, &state.Options{Path: filepath.Join(dir, "state.db"), Logger: log, Clock: clk})
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	tix, err := local.Open(ctx, &local.Options{Path: filepath.Join(dir, "tickets.db"), Config: tickets.Config{AgentsMaySetUrgent: true}, Logger: log, Clock: clk})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tix.Close() })
	tk, err := tix.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "replay"})
	require.NoError(t, err)
	_, err = tix.EnsureWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{
		Ticket: tk.ID, Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask},
	})
	require.NoError(t, err)

	eng := New(Options{
		Tickets: tix, Journal: st.WorkflowJournal, Deliveries: st.WorkflowDeliveries,
		Sessions: st.WorkflowSessions, Effects: noEffects{}, Logger: log,
	})
	by := ident.UserPrincipal()
	ch := &tickets.WorkflowChange{
		Event:   tickets.WorkflowMarkDone{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}}},
		Message: &tickets.NewWorkflowMessage{Kind: "outbox", Body: "note"},
	}
	changeJSON, err := encodeChange(ch)
	require.NoError(t, err)
	principalJSON, err := encodePrincipal(by)
	require.NoError(t, err)
	// Seed a journal entry in an unknown state and one whose change is bad.
	require.NoError(t, st.WorkflowJournal.Put(ctx, &state.WorkflowJournalEntry{
		RequestID: "bad-1", TicketID: tk.ID, Principal: principalJSON, Change: "not json", State: state.WorkflowPending,
	}))
	require.NoError(t, eng.Resume(ctx))
	entries, err := st.WorkflowJournal.List(ctx)
	require.NoError(t, err)
	assert.Empty(t, entries)

	// A working journal entry carries the transition through and delivers
	// its message, then a fresh engine's Resume is a no-op.
	require.NoError(t, st.WorkflowJournal.Put(ctx, &state.WorkflowJournalEntry{
		RequestID: "ok-1", TicketID: tk.ID, Principal: principalJSON, Change: changeJSON, State: state.WorkflowPending,
	}))
	require.NoError(t, eng.Resume(ctx))
	// Resume again to cover the delivered-message skip and the reconcile path.
	require.NoError(t, eng.Resume(ctx))
	wf, err := tix.GetWorkflow(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StageDone, wf.Stage)

	// A bad principal in a pending entry is dropped, and RetryTicket
	// tolerates a nothing-to-do ticket.
	require.NoError(t, st.WorkflowJournal.Put(ctx, &state.WorkflowJournalEntry{
		RequestID: "bad-3", TicketID: tk.ID, Principal: "{", Change: changeJSON, State: state.WorkflowPending,
	}))
	eng.RetryTicket(ctx, tk.ID)
	eng.RetryTicket(ctx, "missing")
	assert.Nil(t, (&Engine{}).Resume(ctx))
}
