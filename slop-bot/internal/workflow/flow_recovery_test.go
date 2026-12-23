package workflow

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	clock "github.com/lowaa/go-server-kit/clock"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/local"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/sqlitex/sqlitextest"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

var errReviewerNotRunning = errors.New("reviewer is not running yet")

type hostAgent struct {
	ID   ident.AgentID
	Pool state.Pool
	Live bool
}

// testHost is the agent-side test double for the engine's Effects: it holds
// agent records and runtime sessions separately, so a restart leaves a record
// with no loaded agent, as slop-bot does when Resume runs before resumeAll.
type testHost struct {
	mu       sync.Mutex
	st       *state.State
	live     map[ident.TicketID]*hostAgent
	told     map[ident.AgentID][]string
	cleanups []ident.TicketID
	stopped  []ident.AgentID
	notices  []string
}

func newTestHost(st *state.State) *testHost {
	return &testHost{st: st, live: map[ident.TicketID]*hostAgent{}, told: map[ident.AgentID][]string{}}
}

func (h *testHost) liveAgent(id ident.TicketID) hostAgent {
	h.mu.Lock()
	defer h.mu.Unlock()
	if a := h.live[id]; a != nil {
		return *a
	}
	return hostAgent{}
}

func (h *testHost) toldMessages(id ident.AgentID) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return strings.Join(h.told[id], "\n")
}

func poolForStage(stage tickets.Stage) state.Pool {
	switch stage {
	case tickets.StageInReview, tickets.StageReviewing, tickets.StageApproved:
		return state.PoolReview
	case tickets.StageLeadIntake, tickets.StageLeadWorking:
		return state.PoolLead
	default:
		return state.PoolDev
	}
}

func (h *testHost) WorkflowEffect(ctx context.Context, id ident.TicketID, ev tickets.WorkflowEvent, _ *tickets.Workflow, effect tickets.Effect, _ []ident.TicketID) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	switch effect {
	case tickets.EffectStopLiveAgents:
		// Works from the agent record: Resume runs before agents are loaded.
		if a := h.live[id]; a != nil && a.Live {
			a.Live = false
			h.stopped = append(h.stopped, a.ID)
		}
	case tickets.EffectTellUserMergedWithoutReview:
		pr := ""
		if e, ok := ev.(tickets.WorkflowPRMerged); ok {
			pr = e.PR
		}
		body := fmt.Sprintf("Pull request %s on ticket %s was merged before the ticket was approved; the ticket is in merging unapproved.", pr, id)
		_, err := h.st.Messages.EnqueueOnce(ctx, &state.NewMessage{
			From: state.UserParty, To: state.UserParty, Kind: state.KindSystem, Body: body,
		})
		return err
	}
	return nil
}

func (h *testHost) TellUser(ctx context.Context, _ ident.TicketID, text string) error {
	h.mu.Lock()
	h.notices = append(h.notices, text)
	h.mu.Unlock()
	_, err := h.st.Messages.EnqueueOnce(ctx, &state.NewMessage{
		From: state.UserParty, To: state.UserParty, Kind: state.KindSystem, Body: text,
	})
	return err
}

func (h *testHost) DeliverWorkflowMessage(_ context.Context, wf *tickets.Workflow, msg tickets.WorkflowMessage) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	stage := wf.Stage
	if msg.Stage != "" {
		stage = tickets.Stage(msg.Stage)
	}
	want := poolForStage(stage)
	a := h.live[wf.Ticket]
	if a == nil || !a.Live {
		return errReviewerNotRunning
	}
	if a.Pool != want {
		// Never fall back to telling the old role's agent: the hand-over
		// belongs to the role the row names, and stays owed until it is up.
		return errReviewerNotRunning
	}
	h.told[a.ID] = append(h.told[a.ID], msg.Body)
	return nil
}

// kick is the test double for the scheduler: it starts the role the row
// names from the ticket's record, without needing the old agent loaded.
func (h *testHost) kick(ctx context.Context, eng *Engine, id ident.TicketID, reviewer ident.AgentID) {
	h.mu.Lock()
	if a := h.live[id]; a != nil && a.Pool == state.PoolDev && a.Live {
		a.Live = false
		h.live[id] = &hostAgent{ID: reviewer, Pool: state.PoolReview, Live: true}
	}
	h.mu.Unlock()
	_ = eng.Resume(ctx)
}

func openEngineTest(t *testing.T) (context.Context, *slog.Logger, *state.State, string, *local.System) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	clk := clock.NewFake(time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC))
	log := slog.New(slog.DiscardHandler)
	statePath := filepath.Join(dir, "state.db")
	st, err := state.Open(ctx, &state.Options{Path: statePath, Logger: log, Clock: clk})
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	tix, err := local.Open(ctx, &local.Options{Path: filepath.Join(dir, "tickets.db"), Logger: log, Clock: clk})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tix.Close() })
	return ctx, log, st, statePath, tix
}

// slop-bot dies after ticketing took the submit, before the hand-over.
func TestCrashBetweenSubmitAndHandover(t *testing.T) {
	t.Parallel()
	ctx, log, st, _, tix := openEngineTest(t)
	tk, err := tix.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "x"})
	require.NoError(t, err)
	dev := ident.AgentID("t1-dev")
	_, err = tix.ImportWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{
		Ticket: tk.ID, Stage: tickets.StageDevWorking,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Dev: dev},
	})
	require.NoError(t, err)
	by := ident.AgentPrincipal(dev, tk.ID)
	_, err = tix.ChangeWorkflow(ctx, by, tk.ID, &tickets.WorkflowChange{
		Event: tickets.WorkflowSubmit{
			WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorAgent, Agent: dev}},
			PRs:               []tickets.PullRequest{{ID: "https://example.test/pr/1", Head: "h1"}},
		},
		Message: &tickets.NewWorkflowMessage{Body: "Review ticket: HANDOVER"},
	})
	require.NoError(t, err)

	host := newTestHost(st)
	// The dev agent's record survived the crash; no agent is loaded yet.
	host.live[tk.ID] = &hostAgent{ID: dev, Pool: state.PoolDev, Live: true}
	eng := New(Options{
		Tickets: tix, Journal: st.WorkflowJournal, Deliveries: st.WorkflowDeliveries,
		Sessions: st.WorkflowSessions, Effects: host, Logger: log,
	})
	// Resume runs before any agent does: it must not hand the message to dev
	// and mark it delivered.
	require.NoError(t, eng.Resume(ctx))
	assert.NotContains(t, host.toldMessages(dev), "Review ticket: HANDOVER")
	wf, err := tix.GetWorkflow(ctx, tk.ID)
	require.NoError(t, err)
	require.NotEmpty(t, wf.Messages)
	delivered, err := st.WorkflowDeliveries.Delivered(ctx, tk.ID, wf.Messages[0].ID)
	require.NoError(t, err)
	assert.False(t, delivered, "the hand-over is still owed until a reviewer starts")

	reviewer := ident.AgentID("t1-review")
	ok := assert.Eventually(t, func() bool {
		host.kick(ctx, eng, tk.ID, reviewer)
		a := host.liveAgent(tk.ID)
		return a.Live && a.ID != dev && a.Pool == state.PoolReview
	}, 5*time.Second, 50*time.Millisecond, "no reviewer ever started")
	require.True(t, ok)
	a := host.liveAgent(tk.ID)
	assert.NotEqual(t, dev, a.ID)
	assert.Equal(t, state.PoolReview, a.Pool)
	assert.NotContains(t, host.cleanups, tk.ID)
	assert.NotContains(t, host.toldMessages(dev), "Review ticket: HANDOVER")
	assert.Contains(t, host.toldMessages(a.ID), "Review ticket: HANDOVER")
	wf, err = tix.GetWorkflow(ctx, tk.ID)
	require.NoError(t, err)
	delivered, err = st.WorkflowDeliveries.Delivered(ctx, tk.ID, wf.Messages[0].ID)
	require.NoError(t, err)
	assert.True(t, delivered)
}

// stop_live_agents also runs during Resume, from the agent record.
func TestStopLiveTaskWorksFromRecord(t *testing.T) {
	t.Parallel()
	ctx, log, st, _, tix := openEngineTest(t)
	tk, err := tix.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "stop"})
	require.NoError(t, err)
	dev := ident.AgentID("t2-dev")
	_, err = tix.ImportWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{
		Ticket: tk.ID, Stage: tickets.StageDevWorking,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Dev: dev},
	})
	require.NoError(t, err)
	host := newTestHost(st)
	host.live[tk.ID] = &hostAgent{ID: dev, Pool: state.PoolDev, Live: true}
	// No runtime agent loaded: the effect has to work from the record.
	eng := New(Options{
		Tickets: tix, Journal: st.WorkflowJournal, Deliveries: st.WorkflowDeliveries,
		Sessions: st.WorkflowSessions, Effects: host, Logger: log,
	})
	_, err = eng.Change(ctx, ident.UserPrincipal(), tk.ID, &tickets.WorkflowChange{
		Event: tickets.WorkflowCancel{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}}},
	})
	require.NoError(t, err)
	a := host.liveAgent(tk.ID)
	assert.False(t, a.Live, "the live record is stopped by the effect")
	assert.Contains(t, host.stopped, dev)
}

// The user is told twice when the progress write after the effect fails.
func TestUserToldTwice(t *testing.T) {
	t.Parallel()
	ctx, log, st, statePath, tix := openEngineTest(t)
	tk, err := tix.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "t", Status: tickets.StatusOpen})
	require.NoError(t, err)
	_, err = tix.ImportWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{
		Ticket: tk.ID, Stage: tickets.StageInReview,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, PRs: []tickets.PullRequest{{ID: "pr", Head: "h"}}},
	})
	require.NoError(t, err)
	host := newTestHost(st)
	eng := New(Options{
		Tickets: tix, Journal: st.WorkflowJournal, Deliveries: st.WorkflowDeliveries,
		Sessions: st.WorkflowSessions, Effects: host, Logger: log,
	})
	raw, err := sqlitex.Open(ctx, &sqlitex.Options{Path: statePath, Migrations: state.Migrations(), Logger: log})
	require.NoError(t, err)
	require.NoError(t, sqlitextest.Exec(t, raw, "CREATE TRIGGER inject_failure BEFORE UPDATE ON workflow_journal WHEN NEW.applied > 0 BEGIN SELECT RAISE(ABORT, 'injected failure'); END"))
	require.NoError(t, raw.Close())
	_, err = eng.Change(ctx, ident.UserPrincipal(), tk.ID, &tickets.WorkflowChange{
		Event: tickets.WorkflowPRMerged{
			WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorSystem}},
			PR:                "pr", Head: "h",
		},
	})
	require.Error(t, err)
	entries, err := st.WorkflowJournal.List(ctx)
	require.NoError(t, err)
	require.Len(t, entries, 1, "the effect progress write failed, so the entry is still owed")

	raw, err = sqlitex.Open(ctx, &sqlitex.Options{Path: statePath, Migrations: state.Migrations(), Logger: log})
	require.NoError(t, err)
	require.NoError(t, sqlitextest.Exec(t, raw, "DROP TRIGGER inject_failure"))
	require.NoError(t, raw.Close())

	restarted := New(Options{
		Tickets: tix, Journal: st.WorkflowJournal, Deliveries: st.WorkflowDeliveries,
		Sessions: st.WorkflowSessions, Effects: host, Logger: log,
	})
	require.NoError(t, restarted.Resume(ctx))
	msgs, err := st.Messages.Log(ctx, &state.LogQuery{Party: state.UserParty, Limit: 100})
	require.NoError(t, err)
	n := 0
	for _, m := range msgs {
		if strings.Contains(m.Body, "was merged before the ticket was approved") {
			n++
		}
	}
	assert.Equal(t, 1, n)
}

// A journal entry whose transition ticketing already moved past is ended,
// not left waiting for a look forever, and the user is told once.
func TestStaleJournalEntryEndsAndTellsUserOnce(t *testing.T) {
	t.Parallel()
	ctx, log, st, _, tix := openEngineTest(t)
	u := ident.UserPrincipal()
	tk, err := tix.Create(ctx, u, &tickets.NewTicket{Title: "stale"})
	require.NoError(t, err)
	_, err = tix.ImportWorkflow(ctx, u, &tickets.Workflow{
		Ticket: tk.ID, Stage: tickets.StageCancelled,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask},
	})
	require.NoError(t, err)
	ch := &tickets.WorkflowChange{Event: tickets.WorkflowMarkDone{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}}}}
	chJSON, err := encodeChange(ch)
	require.NoError(t, err)
	byJSON, err := encodePrincipal(u)
	require.NoError(t, err)
	host := newTestHost(st)
	eng := New(Options{
		Tickets: tix, Journal: st.WorkflowJournal, Deliveries: st.WorkflowDeliveries,
		Sessions: st.WorkflowSessions, Effects: host, Logger: log,
	})
	entry := &state.WorkflowJournalEntry{
		RequestID: "stale", TicketID: tk.ID, Principal: byJSON, Change: chJSON,
		State: state.WorkflowPending,
		Meta:  []byte(`{"from_stage":"in_review","target_stage":"done","effects":["stop_live_agents"]}`),
	}
	require.NoError(t, st.WorkflowJournal.Put(ctx, entry))
	_, ok, err := eng.recoverApplied(ctx, entry, ch, tickets.ErrWorkflowRefused)
	require.Error(t, err)
	require.True(t, ok)
	_, err = st.WorkflowJournal.Get(ctx, entry.RequestID)
	require.ErrorIs(t, err, state.ErrNotFound)
	require.NoError(t, eng.Resume(ctx))
	host.mu.Lock()
	assert.Len(t, host.notices, 1)
	host.mu.Unlock()
}

// The owning host works the row's effects out on RetryTicket, runs each
// once, and an agent still cannot change a ticket claimed by another host.
func TestRetryTicketRowEffectsRunOnce(t *testing.T) {
	t.Parallel()
	ctx, log, st, _, tix := openEngineTest(t)
	u := ident.UserPrincipal()
	tk, err := tix.Create(ctx, u, &tickets.NewTicket{Title: "effects"})
	require.NoError(t, err)
	_, err = tix.ImportWorkflow(ctx, u, &tickets.Workflow{
		Ticket: tk.ID, Stage: tickets.StageCancelled,
		Ctx: tickets.WorkflowCtx{
			Kind: tickets.WorkflowTask, MergedWithoutReview: true,
			PRs: []tickets.PullRequest{{ID: "pr1", Head: "h1", Merged: true, MergedHead: "h1", Closed: true}},
		},
	})
	require.NoError(t, err)
	_, err = tix.Claim(ctx, u, tk.ID, &tickets.Machine{ID: "A"})
	require.NoError(t, err)
	host := newTestHost(st)
	host.live[tk.ID] = &hostAgent{ID: "a1", Pool: state.PoolDev, Live: true}
	eng := New(Options{
		Tickets: tix, Journal: st.WorkflowJournal, Deliveries: st.WorkflowDeliveries,
		Sessions: st.WorkflowSessions, Effects: host, Machine: "A", Logger: log,
	})
	eng.RetryTicket(ctx, tk.ID)
	eng.RetryTicket(ctx, tk.ID)
	host.mu.Lock()
	assert.Equal(t, []ident.AgentID{"a1"}, host.stopped)
	host.mu.Unlock()

	// Same-host PRClosed marks the effect so a later retry does not repeat it.
	closedTk, err := tix.Create(ctx, u, &tickets.NewTicket{Title: "closed"})
	require.NoError(t, err)
	_, err = tix.ImportWorkflow(ctx, u, &tickets.Workflow{
		Ticket: closedTk.ID, Stage: tickets.StageApproved,
		Ctx: tickets.WorkflowCtx{
			Kind: tickets.WorkflowTask, Approved: map[string]string{"pr1": "h1"},
			PRs: []tickets.PullRequest{{ID: "pr1", Head: "h1"}},
		},
	})
	require.NoError(t, err)
	_, err = eng.Change(ctx, u, closedTk.ID, &tickets.WorkflowChange{
		Event: tickets.WorkflowPRClosed{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorSystem}}, PR: "pr1"},
	})
	require.NoError(t, err)
	eng.RetryTicket(ctx, closedTk.ID)

	// An agent is still tied to the host that holds the claim.
	tied, err := tix.Create(ctx, u, &tickets.NewTicket{Title: "tied"})
	require.NoError(t, err)
	_, err = tix.ImportWorkflow(ctx, u, &tickets.Workflow{
		Ticket: tied.ID, Stage: tickets.StageDevWorking,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Dev: "dev1"},
	})
	require.NoError(t, err)
	_, err = tix.Claim(ctx, u, tied.ID, &tickets.Machine{ID: "B"})
	require.NoError(t, err)
	_, err = eng.Change(ctx, ident.AgentPrincipal("dev1", tied.ID), tied.ID, &tickets.WorkflowChange{
		Event: tickets.WorkflowSubmit{
			WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorAgent, Agent: "dev1"}},
			PRs:               []tickets.PullRequest{{ID: "pr", Head: "h"}},
		},
	})
	require.ErrorIs(t, err, tickets.ErrClaimed)
}
