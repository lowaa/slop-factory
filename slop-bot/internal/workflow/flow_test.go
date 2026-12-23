package workflow

import (
	"context"
	"encoding/json"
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

type refuseTickets struct{ *local.System }

func (r refuseTickets) ChangeWorkflow(context.Context, ident.Principal, ident.TicketID, *tickets.WorkflowChange) (*tickets.WorkflowResult, error) {
	return nil, &tickets.WorkflowRefusal{Stage: tickets.StageDevReady, Event: tickets.WorkflowEventMarkDone, Reason: "refused replay"}
}

type effectRecorder struct {
	mu   []tickets.Effect
	msgs []tickets.WorkflowMessage
}

func (r *effectRecorder) WorkflowEffect(_ context.Context, _ ident.TicketID, _ tickets.WorkflowEvent, _ *tickets.Workflow, effect tickets.Effect, _ []ident.TicketID) error {
	r.mu = append(r.mu, effect)
	return nil
}
func (r *effectRecorder) DeliverWorkflowMessage(_ context.Context, _ *tickets.Workflow, msg tickets.WorkflowMessage) error {
	r.msgs = append(r.msgs, msg)
	return nil
}

func TestReplayRefusalAfterAppliedKeepsOwedEffects(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := t.TempDir()
	clk := clock.NewFake(time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC))
	log := slog.New(slog.DiscardHandler)
	st, err := state.Open(ctx, &state.Options{Path: filepath.Join(dir, "state.db"), Logger: log, Clock: clk})
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	tix, err := local.Open(ctx, &local.Options{Path: filepath.Join(dir, "tickets.db"), Logger: log, Clock: clk})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tix.Close() })
	u := ident.UserPrincipal()
	tk, err := tix.Create(ctx, u, &tickets.NewTicket{Title: "pending effects"})
	require.NoError(t, err)
	_, err = tix.EnsureWorkflow(ctx, u, &tickets.Workflow{
		Ticket: tk.ID, Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: "lead"},
	})
	require.NoError(t, err)
	change := &tickets.WorkflowChange{Event: tickets.WorkflowMarkDone{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}}}}
	// The transition reached ticketing without its effects being applied.
	_, err = tix.ChangeWorkflow(ctx, u, tk.ID, change)
	require.NoError(t, err)
	changeJSON, err := encodeChange(change)
	require.NoError(t, err)
	principalJSON, err := encodePrincipal(u)
	require.NoError(t, err)
	meta, err := json.Marshal(journalMeta{FromStage: tickets.StageDevReady, TargetStage: tickets.StageDone, Effects: []string{"stop_live_agents"}})
	require.NoError(t, err)
	entry := &state.WorkflowJournalEntry{RequestID: "lost-reply", TicketID: tk.ID, Principal: principalJSON, Change: changeJSON, State: state.WorkflowPending, Meta: meta}
	require.NoError(t, st.WorkflowJournal.Put(ctx, entry))
	rec := &effectRecorder{}
	eng := New(Options{Tickets: refuseTickets{tix}, Journal: st.WorkflowJournal, Deliveries: st.WorkflowDeliveries,
		Sessions: st.WorkflowSessions, Effects: rec, Logger: log})
	require.NoError(t, eng.Resume(ctx))
	assert.Equal(t, []tickets.Effect{tickets.EffectStopLiveAgents}, rec.mu)
	left, err := st.WorkflowJournal.List(ctx)
	require.NoError(t, err)
	assert.Empty(t, left, "journal is cleared after the owed effect is applied")
}
