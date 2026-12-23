package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/hosts"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

type fakeTickets struct {
	tickets.TicketingSystem
	ticket     *tickets.Ticket
	getErr     error
	wf         *tickets.Workflow
	wfErr      error
	page       *tickets.TicketPage
	listErr    error
	changeRes  *tickets.WorkflowResult
	changeErr  error
	changeCall int
}

func (f *fakeTickets) Get(context.Context, ident.TicketID) (*tickets.Ticket, error) {
	return f.ticket, f.getErr
}
func (f *fakeTickets) GetWorkflow(context.Context, ident.TicketID) (*tickets.Workflow, error) {
	return f.wf, f.wfErr
}
func (f *fakeTickets) List(context.Context, *tickets.Query) (*tickets.TicketPage, error) {
	return f.page, f.listErr
}
func (f *fakeTickets) ChangeWorkflow(context.Context, ident.Principal, ident.TicketID, *tickets.WorkflowChange) (*tickets.WorkflowResult, error) {
	f.changeCall++
	if f.changeRes != nil || f.changeErr != nil {
		return f.changeRes, f.changeErr
	}
	return &tickets.WorkflowResult{Workflow: &tickets.Workflow{Ticket: "T-1", Stage: tickets.StageDone}}, nil
}

type errEffects struct {
	effectErr  error
	deliverErr error
	msgs       []tickets.WorkflowMessage
}

func (e *errEffects) WorkflowEffect(context.Context, ident.TicketID, tickets.WorkflowEvent, *tickets.Workflow, tickets.Effect, []ident.TicketID) error {
	return e.effectErr
}
func (e *errEffects) DeliverWorkflowMessage(_ context.Context, _ *tickets.Workflow, m tickets.WorkflowMessage) error {
	e.msgs = append(e.msgs, m)
	return e.deliverErr
}

func openState(t *testing.T) *state.State {
	t.Helper()
	st, err := state.Open(t.Context(), &state.Options{
		Path:   filepath.Join(t.TempDir(), "state.db"),
		Logger: slog.New(slog.DiscardHandler),
		Clock:  clock.NewFake(time.Unix(100, 0)),
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestEngineNilAndErrorBranches(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	var nilEngine *Engine
	nilEngine.SetEffects(&errEffects{})
	assert.NoError(t, nilEngine.Resume(ctx))
	nilEngine.RetryTicket(ctx, "T-1")
	assert.NoError(t, nilEngine.deleteEntry(ctx, "r"))

	e := New(Options{})
	e.SetEffects(&errEffects{})
	assert.Error(t, func() error { _, err := e.Change(ctx, ident.UserPrincipal(), "T-1", nil); return err }())
	e = New(Options{Tickets: &fakeTickets{}, Journal: openState(t).WorkflowJournal})
	assert.ErrorIs(t, func() error {
		_, err := e.Change(ctx, ident.UserPrincipal(), "T-1", &tickets.WorkflowChange{})
		return err
	}(), tickets.ErrInvalid)
	assert.ErrorIs(t, func() error {
		_, err := e.Change(ctx, ident.UserPrincipal(), "T-1", nil)
		return err
	}(), tickets.ErrInvalid)
	wf, err := e.Of(ctx, "T-1")
	assert.NoError(t, err)
	assert.Nil(t, wf)

	fts := &fakeTickets{getErr: errors.New("boom"), wfErr: errors.New("boom"), listErr: errors.New("boom")}
	e = New(Options{Tickets: fts, Logger: slog.New(slog.DiscardHandler)})
	_, err = e.Change(ctx, ident.UserPrincipal(), "T-1", &tickets.WorkflowChange{Event: tickets.WorkflowMarkDone{}})
	require.NoError(t, err)
	assert.Equal(t, 1, fts.changeCall, "no journal means a direct ticketing call")
	assert.NoError(t, e.Resume(ctx))
	e.RetryTicket(ctx, "T-1")
	_, err = e.Of(ctx, "T-1")
	assert.Error(t, err)
}

func TestBadJournalPayloadsAreDroppedAndReported(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := openState(t)
	e := New(Options{Tickets: &fakeTickets{}, Journal: st.WorkflowJournal, Logger: slog.New(slog.DiscardHandler)})
	bad := &state.WorkflowJournalEntry{RequestID: "bad-change", TicketID: "T-1", State: state.WorkflowPending, Change: "not json"}
	_, err := e.runEntry(ctx, bad)
	assert.Error(t, err)
	unknown := &state.WorkflowJournalEntry{RequestID: "unknown", TicketID: "T-1", State: "weird", Change: `{}`}
	_, err = e.runEntry(ctx, unknown)
	assert.Error(t, err)

	_, err = decodePrincipal("{")
	assert.Error(t, err)
	_, err = decodeChange("not json")
	assert.Error(t, err)
	_, err = decodeChange(`{}`)
	assert.ErrorIs(t, err, tickets.ErrInvalid)
	_, err = encodePrincipal(ident.UserPrincipal())
	assert.NoError(t, err)

	metaBad := &state.WorkflowJournalEntry{RequestID: "meta-bad", TicketID: "T-1", State: state.WorkflowEffects,
		Principal: `{}`, Change: `{}`, Effects: []string{string(tickets.EffectStopLiveAgents)}, Meta: json.RawMessage(`{`)}
	ch, err := decodeChange(`{}`)
	assert.Nil(t, ch)
	assert.Error(t, err)
	ch = &tickets.WorkflowChange{Event: tickets.WorkflowMarkDone{}}
	err = e.applyEntry(ctx, metaBad, ch, &tickets.Workflow{Ticket: "T-1"})
	assert.Error(t, err)

	badPrincipal := &state.WorkflowJournalEntry{RequestID: "bad-principal", TicketID: "T-1", State: state.WorkflowPending, Principal: "{", Change: "not json"}
	_, err = e.runPending(ctx, badPrincipal, ch)
	assert.Error(t, err)
}

func TestRecoverAppliedHandlesRefusedReplayVariants(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := openState(t)
	wf := &tickets.Workflow{Ticket: "T-1", Stage: tickets.StageDevReady, Messages: []tickets.WorkflowMessage{{Kind: "outbox", Body: "hi"}}}
	fts := &fakeTickets{wf: wf}
	e := New(Options{Tickets: fts, Journal: st.WorkflowJournal, Deliveries: st.WorkflowDeliveries, Effects: &errEffects{}, Logger: slog.New(slog.DiscardHandler)})
	entry := &state.WorkflowJournalEntry{RequestID: "r1", TicketID: "T-1", State: state.WorkflowPending,
		Principal: `{"kind":0}`, Change: `{}`}
	ch := &tickets.WorkflowChange{Event: tickets.WorkflowMarkDone{}}
	// Not a refusal is handled elsewhere.
	_, ok, err := e.recoverApplied(ctx, entry, ch, errors.New("plain"))
	assert.False(t, ok)
	assert.NoError(t, err)
	// Missing row.
	fts.wf = nil
	fts.wfErr = tickets.ErrNotFound
	_, ok, err = e.recoverApplied(ctx, entry, ch, &tickets.WorkflowRefusal{Reason: "refused"})
	assert.False(t, ok)
	assert.NoError(t, err)
	// No meta from stage.
	fts.wf = wf
	fts.wfErr = nil
	_, ok, err = e.recoverApplied(ctx, entry, ch, &tickets.WorkflowRefusal{Reason: "refused"})
	assert.False(t, ok)
	assert.NoError(t, err)
	require.NoError(t, st.WorkflowJournal.Put(ctx, entry))
	// Malformed meta is surfaced.
	entry.Meta = json.RawMessage(`{`)
	_, ok, err = e.recoverApplied(ctx, entry, ch, &tickets.WorkflowRefusal{Reason: "refused"})
	assert.True(t, ok)
	assert.Error(t, err)
	// Stage moved somewhere unexpected waits.
	entry.Meta = json.RawMessage(`{"from_stage":"dev_ready","target_stage":"done"}`)
	wf.Stage = tickets.StageInReview
	_, ok, err = e.recoverApplied(ctx, entry, ch, &tickets.WorkflowRefusal{Reason: "refused"})
	assert.True(t, ok)
	assert.Error(t, err)
	// Stage already at predicted target applies effects.
	entry.Meta = json.RawMessage(`{"from_stage":"dev_ready","target_stage":"dev_ready","effects":["stop_live_agents"]}`)
	wf.Stage = tickets.StageDevReady
	_, ok, err = e.recoverApplied(ctx, entry, ch, &tickets.WorkflowRefusal{Reason: "refused"})
	assert.True(t, ok)
	assert.NoError(t, err)
}

func TestCancelChildrenHandlesEveryChildState(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	fts := &fakeTickets{wf: &tickets.Workflow{Ticket: "T-1", Stage: tickets.StageDevWorking}}
	e := New(Options{Tickets: fts, Logger: slog.New(slog.DiscardHandler)})
	// NotFound child skips.
	fts.wfErr = tickets.ErrNotFound
	assert.NoError(t, e.cancelChildren(ctx, []ident.TicketID{"T-gone"}))
	// Read error returns.
	fts.wfErr = errors.New("boom")
	assert.Error(t, e.cancelChildren(ctx, []ident.TicketID{"T-1"}))
	// Done child skips.
	fts.wfErr = nil
	fts.wf = &tickets.Workflow{Ticket: "T-1", Stage: tickets.StageDone}
	assert.NoError(t, e.cancelChildren(ctx, []ident.TicketID{"T-1"}))
	// Refused cancel is fine.
	fts.wf = &tickets.Workflow{Ticket: "T-1", Stage: tickets.StageDevWorking}
	fts.changeErr = &tickets.WorkflowRefusal{Reason: "no"}
	assert.NoError(t, e.cancelChildren(ctx, []ident.TicketID{"T-1"}))
	// Any other error returns.
	fts.changeErr = errors.New("boom")
	assert.Error(t, e.cancelChildren(ctx, []ident.TicketID{"T-1"}))
	// Success.
	fts.changeErr = nil
	fts.changeRes = nil
	assert.NoError(t, e.cancelChildren(ctx, []ident.TicketID{"T-1"}))
}

func TestEffectsAndMessageDeliveryErrorsKeepTheJournal(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := openState(t)
	wf := &tickets.Workflow{Ticket: "T-1", Stage: tickets.StageDone,
		Messages: []tickets.WorkflowMessage{{ID: 7, Kind: "outbox", Body: "note"}}}
	fts := &fakeTickets{wf: wf}
	eff := &errEffects{effectErr: errors.New("effect failed")}
	e := New(Options{Tickets: fts, Journal: st.WorkflowJournal, Deliveries: st.WorkflowDeliveries, Effects: eff})
	entry := &state.WorkflowJournalEntry{RequestID: "r1", TicketID: "T-1", State: state.WorkflowEffects,
		Change: `{}`, Effects: []string{string(tickets.EffectStopLiveAgents)}, Meta: json.RawMessage(`{}`)}
	require.NoError(t, st.WorkflowJournal.Put(ctx, entry))
	ch := &tickets.WorkflowChange{Event: tickets.WorkflowMarkDone{}}
	err := e.applyEntry(ctx, entry, ch, wf)
	assert.Error(t, err)
	// Now the effect succeeds but delivery fails; the journal remains.
	eff.effectErr = nil
	eff.deliverErr = errors.New("delivery failed")
	err = e.applyEntry(ctx, entry, ch, wf)
	assert.Error(t, err)
	// Delivered marker makes the second delivery skip.
	eff.deliverErr = nil
	eff.msgs = nil
	assert.NoError(t, e.deliverMessage(ctx, wf, wf.Messages[0]))
	assert.Len(t, eff.msgs, 1)
	assert.NoError(t, e.deliverMessage(ctx, wf, wf.Messages[0]))
	assert.Len(t, eff.msgs, 1)
	// runEffects reports a missing row and drops the entry.
	fts.wfErr = tickets.ErrNotFound
	_, err = e.runEffects(ctx, entry, ch)
	require.Error(t, err)
	assert.ErrorIs(t, err, tickets.ErrNotFound)
	assert.NoError(t, e.deliverMessages(ctx, nil))
}

func TestSyncSessionsAndDeliveryHandlesRoles(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := openState(t)
	e := New(Options{Sessions: st.WorkflowSessions, Logger: slog.New(slog.DiscardHandler)})
	wf := &tickets.Workflow{Ticket: "T-1", Ctx: tickets.WorkflowCtx{
		Kind: tickets.WorkflowEpic, Lead: "lead1", Dev: "dev1", Reviewer: "rev1", Workers: []ident.AgentID{"w1", "dev1", ""},
	}}
	e.syncSessions(ctx, wf)
	roles, err := st.WorkflowSessions.ForTicket(ctx, "T-1")
	require.NoError(t, err)
	assert.Equal(t, map[ident.AgentID]string{"lead1": "lead", "dev1": "dev", "rev1": "review", "w1": "dev"}, roles)
	e.syncSessions(ctx, &tickets.Workflow{Ticket: "T-2", Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: "epic-lead"}})
	roles, err = st.WorkflowSessions.ForTicket(ctx, "T-2")
	require.NoError(t, err)
	assert.Empty(t, roles, "a task's lead belongs to its epic")
	e.syncSessions(ctx, nil)
}

func TestHandleChangeErrorAndRefusalClassification(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := openState(t)
	e := New(Options{Journal: st.WorkflowJournal})
	entry := &state.WorkflowJournalEntry{RequestID: "r1", TicketID: "T-1", State: state.WorkflowPending}
	require.NoError(t, st.WorkflowJournal.Put(ctx, entry))
	wait := &tickets.WorkflowRefusal{Reason: "waiting for the user's decision"}
	assert.True(t, isDiscussionWait(wait))
	assert.False(t, isDiscussionWait(&tickets.WorkflowRefusal{Reason: "no"}))
	assert.Error(t, e.handleChangeError(ctx, entry, wait))
	assert.Equal(t, state.WorkflowWaiting, entry.State)
	plain := errors.New("refused")
	assert.Error(t, e.handleChangeError(ctx, entry, plain))
	assert.True(t, keepsPending(tickets.ErrOutcomeUnknown))
	assert.True(t, keepsPending(tickets.ErrUnreachable))
	assert.True(t, keepsPending(context.Canceled))
	assert.True(t, keepsPending(context.DeadlineExceeded))
	assert.False(t, keepsPending(plain))
}

func TestOwnershipChecksReportOtherHostAndErrors(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	fts := &fakeTickets{ticket: &tickets.Ticket{ID: "T-1", ClaimedBy: "m1"}}
	e := New(Options{Tickets: fts, Machine: "m2"})
	ok, err := e.owned(ctx, "T-1")
	assert.NoError(t, err)
	assert.False(t, ok)
	assert.ErrorIs(t, e.refuseOtherHost(ctx, "T-1"), hosts.ErrElsewhere)
	e.machine = "m1"
	ok, err = e.owned(ctx, "T-1")
	assert.NoError(t, err)
	assert.True(t, ok)
	assert.NoError(t, e.refuseOtherHost(ctx, "T-1"))
	fts.getErr = errors.New("boom")
	_, err = e.owned(ctx, "T-1")
	assert.Error(t, err)
	assert.Error(t, e.refuseOtherHost(ctx, "T-1"))
	fts.getErr = tickets.ErrNotFound
	ok, err = e.owned(ctx, "T-1")
	assert.NoError(t, err)
	assert.True(t, ok)
	assert.NoError(t, e.refuseOtherHost(ctx, "T-1"))
	// runJournalEntry refuses another host's ticket.
	fts.getErr = nil
	fts.ticket = &tickets.Ticket{ID: "T-1", ClaimedBy: "m1"}
	e = New(Options{Tickets: fts, Machine: "m2"})
	err = e.runJournalEntry(ctx, &state.WorkflowJournalEntry{RequestID: "r1", TicketID: "T-1"})
	assert.Error(t, err)
}

func TestLocalTicketRecordIDAndEncodeHelpers(t *testing.T) {
	t.Parallel()
	// encodeChange returns bytes for a real event and rejects a missing one.
	raw, err := encodeChange(&tickets.WorkflowChange{Event: tickets.WorkflowMarkDone{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}}}})
	require.NoError(t, err)
	ch, err := decodeChange(raw)
	require.NoError(t, err)
	assert.NotNil(t, ch.Event)
	raw, err = encodePrincipal(ident.AgentPrincipal("a1", "T-1"))
	require.NoError(t, err)
	p, err := decodePrincipal(raw)
	require.NoError(t, err)
	assert.Equal(t, ident.AgentID("a1"), p.Agent)
	_, err = encodeChange(nil)
	assert.ErrorIs(t, err, tickets.ErrInvalid)
}
