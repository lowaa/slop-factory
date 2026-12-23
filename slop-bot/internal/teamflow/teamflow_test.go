package teamflow

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"path/filepath"
	"sync"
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

var t0 = time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)

type recordedEffect struct {
	ticket ident.TicketID
	effect tickets.Effect
}

type effects struct {
	mu      sync.Mutex
	applied []recordedEffect
	msgs    []tickets.WorkflowMessage
	fail    func(effect tickets.Effect) error
	msgFail func() error
}

func (e *effects) WorkflowEffect(_ context.Context, id ident.TicketID, _ tickets.WorkflowEvent, _ *tickets.Workflow, effect tickets.Effect, _ []ident.TicketID) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.fail != nil {
		if err := e.fail(effect); err != nil {
			return err
		}
	}
	e.applied = append(e.applied, recordedEffect{ticket: id, effect: effect})
	return nil
}

func (e *effects) DeliverWorkflowMessage(_ context.Context, _ *tickets.Workflow, msg tickets.WorkflowMessage) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.msgFail != nil {
		if err := e.msgFail(); err != nil {
			return err
		}
	}
	e.msgs = append(e.msgs, msg)
	return nil
}

func (e *effects) appliedEffects() []recordedEffect {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]recordedEffect(nil), e.applied...)
}

// machineTickets is the local store as the slop-tickets server calls it:
// a ChangeWorkflow with a request id is recorded as that machine's write, so
// a repeated request id answers with the stored effects.
type machineTickets struct {
	*local.System
}

func (m machineTickets) ChangeWorkflow(ctx context.Context, by ident.Principal, id ident.TicketID, ch *tickets.WorkflowChange) (*tickets.WorkflowResult, error) {
	req := tickets.RequestID(ctx)
	if req == "" || !by.IsUser() {
		return m.System.ChangeWorkflow(ctx, by, id, ch)
	}
	raw, _ := json.Marshal(struct {
		By ident.Principal
		ID ident.TicketID
		Ch *tickets.WorkflowChange
	}{by, id, ch})
	sum := sha256.Sum256(raw)
	machine := m.System.ForMachine("test-machine", &local.Request{ID: req, Digest: hex.EncodeToString(sum[:])})
	return machine.ChangeWorkflow(ctx, by, id, ch)
}

type flowFixture struct {
	t      *testing.T
	tix    *local.System
	req    machineTickets
	st     *state.State
	flow   *Membership
	effect *effects
}

func newFlowFixture(t *testing.T) *flowFixture {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	clk := clock.NewFake(t0)
	log := slog.New(slog.DiscardHandler)
	st, err := state.Open(ctx, &state.Options{Path: filepath.Join(dir, "state.db"), Logger: log, Clock: clk})
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	tix, err := local.Open(ctx, &local.Options{Path: filepath.Join(dir, "tickets.db"), Config: tickets.Config{AgentsMaySetUrgent: true}, Logger: log, Clock: clk})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tix.Close() })
	eff := &effects{}
	req := machineTickets{tix}
	m := New(Options{
		Tickets: req, Journal: st.WorkflowJournal, Deliveries: st.WorkflowDeliveries,
		Sessions: st.WorkflowSessions, Effects: eff, Logger: log,
	})
	return &flowFixture{t: t, tix: tix, req: req, st: st, flow: m, effect: eff}
}

func (f *flowFixture) ticket(title string) ident.TicketID {
	f.t.Helper()
	tk, err := f.tix.Create(context.Background(), ident.UserPrincipal(), &tickets.NewTicket{Title: title})
	require.NoError(f.t, err)
	return tk.ID
}

func (f *flowFixture) ensureTask(id ident.TicketID, stage tickets.Stage) {
	f.t.Helper()
	_, err := f.tix.EnsureWorkflow(context.Background(), ident.UserPrincipal(), &tickets.Workflow{
		Ticket: id, Stage: stage, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask},
	})
	require.NoError(f.t, err)
}

func TestAnInstallationThatNeverUsedTheWorkflowIsUnchanged(t *testing.T) {
	t.Parallel()
	f := newFlowFixture(t)
	ctx := context.Background()
	id := f.ticket("ordinary ticket")

	in, err := f.flow.In(ctx, id)
	require.NoError(t, err)
	assert.False(t, in)
	wf, err := f.flow.Of(ctx, id)
	require.NoError(t, err)
	assert.Nil(t, wf)
	// Nothing has created a workflow row or a journal entry.
	_, err = f.tix.GetWorkflow(ctx, id)
	assert.ErrorIs(t, err, tickets.ErrNotFound)
	entries, err := f.st.WorkflowJournal.List(ctx)
	require.NoError(t, err)
	assert.Empty(t, entries)
	require.NoError(t, f.flow.Resume(ctx))
	_, err = f.tix.GetWorkflow(ctx, id)
	assert.ErrorIs(t, err, tickets.ErrNotFound)
}

func TestMembershipAnswersFromTheTicketingWorkflowRow(t *testing.T) {
	t.Parallel()
	f := newFlowFixture(t)
	ctx := context.Background()
	id := f.ticket("explicit workflow ticket")
	f.ensureTask(id, tickets.StageDevReady)

	in, err := f.flow.In(ctx, id)
	require.NoError(t, err)
	assert.True(t, in, "teamflow answers from the row in ticketing")
	wf, err := f.flow.Of(ctx, id)
	require.NoError(t, err)
	require.NotNil(t, wf)
	assert.Equal(t, tickets.StageDevReady, wf.Stage)
}

func TestAnnotateSaysOnlyWhatAWorkflowRowSays(t *testing.T) {
	t.Parallel()
	f := newFlowFixture(t)
	ctx := context.Background()
	_ = f.ticket("epic")
	child := f.ticket("child")
	f.ensureTask(child, tickets.StageDevReady)
	wf, err := f.tix.GetWorkflow(ctx, child)
	require.NoError(t, err)
	// ImportWorkflow can set the parent link; EnsureWorkflow already sets it
	// for a child task filed under its parent.
	require.Equal(t, ident.TicketID(""), Parent(wf))
	ch := &tickets.TicketChange{Status: new(tickets.StatusDone)}
	require.NoError(t, f.flow.Annotate(ctx, ident.UserPrincipal(), child, ch))
	assert.True(t, ch.InWorkflow)
	assert.Empty(t, ch.ParentTicket)

	other := f.ticket("outside")
	ch = &tickets.TicketChange{Status: new(tickets.StatusDone), ParentTicket: "1", InWorkflow: true}
	require.NoError(t, f.flow.Annotate(ctx, ident.UserPrincipal(), other, ch))
	assert.False(t, ch.InWorkflow, "no row means not in the workflow")
	assert.Empty(t, ch.ParentTicket)
}

func TestDurableEffectSurvivesAFailureAndIsAppliedOnce(t *testing.T) {
	t.Parallel()
	f := newFlowFixture(t)
	ctx := context.Background()
	id := f.ticket("close me")
	f.ensureTask(id, tickets.StageDevReady)

	fails := 1
	f.effect.fail = func(effect tickets.Effect) error {
		if effect == tickets.EffectStopLiveAgents && fails > 0 {
			fails--
			return errors.New("slop-bot stopped before the effect")
		}
		return nil
	}
	_, err := f.flow.Change(ctx, ident.UserPrincipal(), id, &tickets.WorkflowChange{
		Event: tickets.WorkflowMarkDone{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}}},
	})
	require.Error(t, err)
	// The transition itself committed in ticketing; only the effect is owed.
	wf, err := f.tix.GetWorkflow(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, tickets.StageDone, wf.Stage)
	entries, err := f.st.WorkflowJournal.List(ctx)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, state.WorkflowEffects, entries[0].State)
	assert.Equal(t, 0, entries[0].Applied)

	require.NoError(t, f.flow.Resume(ctx))
	applied := f.effect.appliedEffects()
	require.Len(t, applied, 1)
	assert.Equal(t, tickets.EffectStopLiveAgents, applied[0].effect)
	entries, err = f.st.WorkflowJournal.List(ctx)
	require.NoError(t, err)
	assert.Empty(t, entries)
	wf, err = f.tix.GetWorkflow(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, tickets.StageDone, wf.Stage)
}

func TestCloseRefusedInDiscussionIsRetriedOnceResolved(t *testing.T) {
	t.Parallel()
	f := newFlowFixture(t)
	ctx := context.Background()
	id := f.ticket("in discussion")
	_, err := f.tix.ImportWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{
		Ticket: id, Stage: tickets.StageDevWorking,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Dev: "dev-1", Lead: "lead-1"},
	})
	require.NoError(t, err)
	discussion := tickets.StatusDiscussion
	_, err = f.tix.Update(ctx, ident.UserPrincipal(), id, &tickets.TicketChange{Status: &discussion})
	require.NoError(t, err)

	agentBy := ident.AgentPrincipal("lead-1", id)
	agentActor := tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorAgent, Agent: "lead-1"}}
	_, err = f.flow.Change(ctx, agentBy, id, &tickets.WorkflowChange{
		Event: tickets.WorkflowCancel{WorkflowEventBase: agentActor},
	})
	require.ErrorIs(t, err, tickets.ErrWorkflowRefused)
	assert.Contains(t, err.Error(), "waiting for the user's decision")
	wf, err := f.tix.GetWorkflow(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, tickets.StageDevWorking, wf.Stage, "the refused close changed nothing")
	entries, err := f.st.WorkflowJournal.ForTicket(ctx, id)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, state.WorkflowWaiting, entries[0].State)

	// The user resolves the discussion, then the journal retries the close.
	inProgress := tickets.StatusInProgress
	_, err = f.tix.Update(ctx, ident.UserPrincipal(), id, &tickets.TicketChange{Status: &inProgress})
	require.NoError(t, err)
	f.flow.RetryTicket(ctx, id)
	wf, err = f.tix.GetWorkflow(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, tickets.StageCancelled, wf.Stage)
	applied := f.effect.appliedEffects()
	require.Len(t, applied, 1)
	assert.Equal(t, tickets.EffectStopLiveAgents, applied[0].effect)
	entries, err = f.st.WorkflowJournal.ForTicket(ctx, id)
	require.NoError(t, err)
	assert.Empty(t, entries)
}

func TestUserCancelEpicWithChildrenCancelsTheChildren(t *testing.T) {
	t.Parallel()
	f := newFlowFixture(t)
	ctx := context.Background()
	epic := f.ticket("epic")
	child := f.ticket("child")
	_, err := f.tix.EnsureWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{
		Ticket: epic, Stage: tickets.StageLeadIntake,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic, OpenChildren: []ident.TicketID{child}},
	})
	require.NoError(t, err)
	_, err = f.tix.EnsureWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{
		Ticket: child, Stage: tickets.StageDevReady, Parent: epic,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask},
	})
	require.NoError(t, err)

	_, err = f.flow.Change(ctx, ident.UserPrincipal(), epic, &tickets.WorkflowChange{
		Event: tickets.WorkflowCancel{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}}, WithChildren: true},
	})
	require.NoError(t, err)
	ewf, err := f.tix.GetWorkflow(ctx, epic)
	require.NoError(t, err)
	assert.Equal(t, tickets.StageCancelled, ewf.Stage)
	cwf, err := f.tix.GetWorkflow(ctx, child)
	require.NoError(t, err)
	assert.Equal(t, tickets.StageCancelled, cwf.Stage)
	entries, err := f.st.WorkflowJournal.List(ctx)
	require.NoError(t, err)
	assert.Empty(t, entries)
}

func TestMessagesAreDeliveredOnceAndRebuiltFromTheWorkflowRowOnRestart(t *testing.T) {
	t.Parallel()
	f := newFlowFixture(t)
	ctx := context.Background()
	id := f.ticket("message row")
	f.ensureTask(id, tickets.StageDevReady)

	// Fail the delivery once: the transition is committed, the message is
	// on the workflow row, and the journal still owes its delivery.
	failDelivery := true
	f.effect.fail = func(effect tickets.Effect) error { return nil }
	_ = failDelivery
	f2eff := &effects{fail: func(effect tickets.Effect) error { return nil }}
	f2eff.msgFail = func() error {
		if failDelivery {
			failDelivery = false
			return errors.New("crashed before delivering the message")
		}
		return nil
	}
	f.flow.SetEffects(f2eff)
	msg := &tickets.NewWorkflowMessage{Kind: "outbox", Body: "for the person"}
	_, err := f.flow.Change(ctx, ident.UserPrincipal(), id, &tickets.WorkflowChange{
		Event:   tickets.WorkflowMarkDone{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}}},
		Message: msg,
	})
	require.Error(t, err)
	wf, err := f.tix.GetWorkflow(ctx, id)
	require.NoError(t, err)
	require.Len(t, wf.Messages, 1)
	assert.Empty(t, f2eff.msgs)

	// A fresh service (a restart) rebuilds the delivery from the workflow
	// row and delivers the message once.
	restartEff := &effects{}
	restart := New(Options{
		Tickets: f.req, Journal: f.st.WorkflowJournal, Deliveries: f.st.WorkflowDeliveries,
		Sessions: f.st.WorkflowSessions, Effects: restartEff, Logger: slog.New(slog.DiscardHandler),
	})
	require.NoError(t, restart.Resume(ctx))
	require.Len(t, restartEff.msgs, 1)
	assert.Equal(t, "for the person", restartEff.msgs[0].Body)
	// Delivered once: another resume sends nothing.
	require.NoError(t, restart.Resume(ctx))
	assert.Len(t, restartEff.msgs, 1)
}

func TestRoleJournalIsRebuiltFromTheRowWithoutTouchingWorkersOrApproved(t *testing.T) {
	t.Parallel()
	f := newFlowFixture(t)
	ctx := context.Background()
	id := f.ticket("journal rebuild")
	approved := map[string]string{"pr-1": "head-1"}
	_, err := f.tix.ImportWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{
		Ticket: id, Stage: tickets.StageReviewing,
		Ctx: tickets.WorkflowCtx{
			Kind: tickets.WorkflowTask, Dev: "dev-1", Reviewer: "rev-1",
			Workers: []ident.AgentID{"dev-1"}, Approved: approved,
		},
	})
	require.NoError(t, err)
	require.NoError(t, f.flow.Resume(ctx))
	before, err := f.tix.GetWorkflow(ctx, id)
	require.NoError(t, err)
	roles, err := f.st.WorkflowSessions.ForTicket(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, "dev", roles["dev-1"])
	assert.Equal(t, "review", roles["rev-1"])
	after, err := f.tix.GetWorkflow(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, before.Ctx.Workers, after.Ctx.Workers)
	assert.Equal(t, before.Ctx.Approved, after.Ctx.Approved)
}
