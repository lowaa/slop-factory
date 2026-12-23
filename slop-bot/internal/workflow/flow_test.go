package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	clock "github.com/lowaa/go-server-kit/clock"

	"github.com/lowaa/slop-factory/slop-bot/internal/hosts"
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

type gatedTickets struct {
	*local.System
	n             atomic.Int32
	done, release chan struct{}
}

func (g *gatedTickets) ChangeWorkflow(ctx context.Context, by ident.Principal, id ident.TicketID, ch *tickets.WorkflowChange) (*tickets.WorkflowResult, error) {
	res, err := g.System.ChangeWorkflow(ctx, by, id, ch)
	if g.n.Add(1) == 1 {
		close(g.done)
		<-g.release
	}
	return res, err
}

func TestResumeRacesAChangeInFlight(t *testing.T) {
	ctx := context.Background()
	dir, clk, log := t.TempDir(), clock.NewFake(time.Unix(1, 0)), slog.New(slog.DiscardHandler)
	st, err := state.Open(ctx, &state.Options{Path: filepath.Join(dir, "s.db"), Logger: log, Clock: clk})
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	sys, err := local.Open(ctx, &local.Options{Path: filepath.Join(dir, "t.db"), Logger: log, Clock: clk})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sys.Close() })
	tk, err := sys.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "t"})
	require.NoError(t, err)
	_, err = sys.EnsureWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{Ticket: tk.ID, Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}})
	require.NoError(t, err)
	g := &gatedTickets{System: sys, done: make(chan struct{}), release: make(chan struct{})}
	e := New(Options{Tickets: g, Journal: st.WorkflowJournal, Deliveries: st.WorkflowDeliveries, Sessions: st.WorkflowSessions, Effects: noEffects{}, Logger: log})
	got := make(chan error, 1)
	go func() {
		_, err := e.Change(ctx, ident.UserPrincipal(), tk.ID, &tickets.WorkflowChange{Event: tickets.WorkflowMarkDone{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}}}})
		got <- err
	}()
	<-g.done
	require.NoError(t, e.Resume(ctx))
	entries, err := st.WorkflowJournal.List(ctx)
	require.NoError(t, err)
	assert.Len(t, entries, 1, "Resume took over an entry whose call is still in flight")
	close(g.release)
	assert.NoError(t, <-got)
}

type slowTickets struct {
	tickets.TicketingSystem
	entered, release chan struct{}
}

func (z slowTickets) GetWorkflow(context.Context, ident.TicketID) (*tickets.Workflow, error) {
	return nil, tickets.ErrNotFound
}
func (z slowTickets) ChangeWorkflow(context.Context, ident.Principal, ident.TicketID, *tickets.WorkflowChange) (*tickets.WorkflowResult, error) {
	close(z.entered)
	<-z.release
	return nil, errors.New("late")
}

// The scheduler's loop calls RetryTicket for each feed event.
func TestRetryTicketIgnoresItsContext(t *testing.T) {
	st, err := state.Open(t.Context(), &state.Options{Path: filepath.Join(t.TempDir(), "s.db"), Logger: slog.New(slog.DiscardHandler), Clock: clock.NewFake(time.Unix(1, 0))})
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	z := slowTickets{entered: make(chan struct{}), release: make(chan struct{})}
	e := New(Options{Tickets: z, Journal: st.WorkflowJournal, Logger: slog.New(slog.DiscardHandler)})
	changed := make(chan struct{})
	go func() {
		defer close(changed)
		_, _ = e.Change(context.Background(), ident.UserPrincipal(), "1", &tickets.WorkflowChange{Event: tickets.WorkflowMarkDone{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}}}})
	}()
	<-z.entered
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	back := make(chan struct{})
	go func() { e.RetryTicket(ctx, "1"); close(back) }()
	select {
	case <-back:
	case <-time.After(2 * time.Second):
		t.Error("RetryTicket is stuck behind another call's network request with its context cancelled")
	}
	close(z.release)
	<-changed
	<-back
}

// Two slop-bots sharing one ticketing server, each with its own state.db:
// only the host holding the ticket's claim acts on its workflow.
func TestOnlyHostWithTicketDeliversAndActs(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := t.TempDir()
	clk := clock.NewFake(time.Unix(1, 0))
	log := slog.New(slog.DiscardHandler)
	sys, err := local.Open(ctx, &local.Options{Path: filepath.Join(dir, "tickets.db"), Logger: log, Clock: clk})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sys.Close() })
	u := ident.UserPrincipal()
	tk, err := sys.Create(ctx, u, &tickets.NewTicket{Title: "shared"})
	require.NoError(t, err)
	_, err = sys.EnsureWorkflow(ctx, u, &tickets.Workflow{Ticket: tk.ID, Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}})
	require.NoError(t, err)
	_, err = sys.Claim(ctx, u, tk.ID, &tickets.Machine{ID: "m1"})
	require.NoError(t, err)
	// The row carries a message and a stop effect for both engines to reconcile.
	_, err = sys.ChangeWorkflow(ctx, u, tk.ID, &tickets.WorkflowChange{
		Event:   tickets.WorkflowMarkDone{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}}},
		Message: &tickets.NewWorkflowMessage{Kind: "outbox", Body: "note"},
	})
	require.NoError(t, err)

	open := func(machine ident.MachineID) (*Engine, *effectRecorder) {
		st, err := state.Open(ctx, &state.Options{Path: filepath.Join(dir, string(machine)+".db"), Logger: log, Clock: clk})
		require.NoError(t, err)
		t.Cleanup(func() { _ = st.Close() })
		rec := &effectRecorder{}
		return New(Options{Tickets: sys, Journal: st.WorkflowJournal, Deliveries: st.WorkflowDeliveries,
			Sessions: st.WorkflowSessions, Effects: rec, Machine: machine, Logger: log}), rec
	}
	owner, ownerRec := open("m1")
	other, otherRec := open("m2")
	require.NoError(t, owner.Resume(ctx))
	require.NoError(t, other.Resume(ctx))
	assert.Len(t, ownerRec.msgs, 1, "the ticket's host delivers its workflow message")
	assert.Empty(t, otherRec.msgs, "another host must not deliver the same message")

	_, err = other.Change(ctx, u, tk.ID, &tickets.WorkflowChange{
		Event: tickets.WorkflowReopen{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}}},
	})
	require.ErrorIs(t, err, hosts.ErrElsewhere)
}
