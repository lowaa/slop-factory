package agents_test

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/ticketsvc"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

var _ = slog.LevelInfo

type countTix struct {
	tickets.TicketingSystem
	wf, list, claims atomic.Int32
	mu               sync.Mutex
	block            chan struct{}
	entered          chan struct{}
	blockID          ident.TicketID
}

func (c *countTix) GetWorkflow(ctx context.Context, id ident.TicketID) (*tickets.Workflow, error) {
	c.wf.Add(1)
	return c.TicketingSystem.GetWorkflow(ctx, id)
}
func (c *countTix) ListWorkflows(ctx context.Context) ([]*tickets.Workflow, error) {
	c.list.Add(1)
	return c.TicketingSystem.ListWorkflows(ctx)
}
func (c *countTix) Claim(ctx context.Context, by ident.Principal, id ident.TicketID, m *tickets.Machine) (*tickets.Ticket, error) {
	c.claims.Add(1)
	return c.TicketingSystem.Claim(ctx, by, id, m)
}
func (c *countTix) ChangeWorkflow(ctx context.Context, by ident.Principal, id ident.TicketID, ch *tickets.WorkflowChange) (*tickets.WorkflowResult, error) {
	c.mu.Lock()
	b := c.block
	mine := b != nil && id == c.blockID
	c.mu.Unlock()
	if mine {
		c.entered <- struct{}{}
		<-b
	}
	return c.TicketingSystem.ChangeWorkflow(ctx, by, id, ch)
}

func (f *fixture) counted() *countTix {
	c := &countTix{entered: make(chan struct{}, 4)}
	f.restartWith(func() {
		c.TicketingSystem = f.racing.TicketingSystem
		f.racing.TicketingSystem = c
	})
	return c
}

// Workflow off, no rows: one scheduler pass over n open, queued tickets.
func TestZZSchedulerPassCallsWithWorkflowOff(t *testing.T) {
	f := newFixture(t, "harnesses: {claude-code: {}}\nconcurrency: {max_active: 1}\n")
	c := f.counted()
	for range 30 {
		_, err := f.tickets.Create(f.ctx(), ident.UserPrincipal(), &tickets.NewTicket{Title: "t", Assignee: "ada", Repos: []string{"app"}, Status: tickets.StatusOpen})
		require.NoError(t, err)
	}
	f.mgr.Evaluate(f.ctx())
	c.wf.Store(0)
	f.mgr.Evaluate(f.ctx())
	assert.Zero(t, c.wf.Load(), "GetWorkflow calls in one pass over 30 tickets")
}

// The epic's lead is on another host; the child is approved on this one.
func TestZZApprovalMessageToALeadOnAnotherHostIsLost(t *testing.T) {
	f := newFixture(t, sharedYAML+"workflow: {enabled: true}\nharnesses: {claude-code: {}}\n")
	ctx := f.ctx()
	tk, err := f.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "child"})
	require.NoError(t, err)
	_, err = f.tickets.Claim(ctx, ident.UserPrincipal(), tk.ID, &tickets.Machine{ID: machine})
	require.NoError(t, err)
	f.importWorkflow(ctx, &tickets.Workflow{Ticket: tk.ID, Stage: tickets.StageInReview, Parent: "999", Epic: "999",
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: "t999-lead-on-attic", PRs: []tickets.PullRequest{{ID: "pr", Head: "h"}}}})
	require.NoError(t, f.mgr.Decide(ctx, ident.UserPrincipal(), tk.ID, "approve", "", map[string]string{"pr": "h"}))
	wf, err := f.workflow(ctx, tk.ID)
	require.NoError(t, err)
	require.Len(t, wf.Messages, 1)
	assert.Zero(t, wf.DeliveredMessageID, "marked delivered, though no agent anywhere was told: %q", wf.Messages[0].Body)
}

// The lead here closes a merged child that another host worked.
func TestZZLeadCannotCloseAChildWorkedOnAnotherHost(t *testing.T) {
	f := newFixture(t, sharedYAML+"workflow: {enabled: true}\nharnesses: {claude-code: {}}\n")
	ctx := f.ctx()
	epic, err := f.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "epic"})
	require.NoError(t, err)
	child, err := f.tickets.Create(ctx, ident.AgentPrincipal("lead", epic.ID), &tickets.NewTicket{Title: "child"})
	require.NoError(t, err)
	f.claimFromAttic(child.ID)
	f.importWorkflow(ctx, &tickets.Workflow{Ticket: child.ID, Stage: tickets.StageMerging, Parent: epic.ID, Epic: epic.ID,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: "lead", PRs: []tickets.PullRequest{{ID: "pr", Head: "h", Merged: true, MergedHead: "h"}}}})
	svc := ticketsvc.New(&ticketsvc.Options{Tickets: f.tickets, Config: f.limits, User: "ada", Machine: machine, Workflow: f.mgr.Flow()})
	done, note := tickets.StatusDone, "merged and checked"
	_, err = svc.Update(ctx, ident.AgentPrincipal("lead", epic.ID), child.ID, &tickets.TicketChange{Status: &done, Comment: &note}, nil)
	assert.NoError(t, err)
	if err != nil {
		assert.Empty(t, f.ticket(child.ID).Comments, "the refused edit wrote its comment")
	}
}

func zzReviewer(t *testing.T) (*fixture, *tickets.Ticket, *state.Agent, func(func())) {
	f := newFixture(t, roleCfg)
	f.reviews = feedbackReviews{[]state.Review{{URL: "https://example.test/pr/1", Head: "h1", State: "open"}}}
	f.restartWith(nil)
	ctx := context.Background()
	tk := f.workflowTask("x")
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	s1 := f.session()
	f.user(s1)
	dev := f.agentFor(tk.ID)
	f.roleTurn(s1, func() {
		require.NoError(t, f.mgr.Review(ctx, ident.AgentPrincipal(dev.ID, tk.ID), "submit", "https://example.test/pr/1", "ready"))
	})
	f.await(agents.EventFinished, of(dev.ID))
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	s2 := f.session()
	f.user(s2)
	return f, tk, f.agentFor(tk.ID), func(mid func()) { f.roleTurn(s2, mid) }
}

// The write of the reviewer's basis fails when it starts (only a warning).
func TestZZReviewerWithNoSavedBasisApprovesUnseenCommit(t *testing.T) {
	f, tk, rev, turn := zzReviewer(t)
	ctx := context.Background()
	err := f.stateDB.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		_, err := tx.NewRaw("DELETE FROM review_bases").Exec(ctx)
		return err
	})
	require.NoError(t, err)
	_, err = f.flowChange(ctx, tk.ID, tickets.WorkflowPRHeadMoved{WorkflowEventBase: feedbackSystem, PR: "https://example.test/pr/1", Head: "h2"}, nil)
	require.NoError(t, err)
	turn(func() { err = f.mgr.Review(ctx, ident.AgentPrincipal(rev.ID, tk.ID), "approve", "", "h1 looks good") })
	wf, _ := f.workflow(ctx, tk.ID)
	assert.Error(t, err, "stage %s approved %v", wf.Stage, wf.Ctx.Approved)
}

// A slow ticketing call for ticket A, and an event for A, hold up ticket B.
func TestZZASlowChangeStallsTheScheduler(t *testing.T) {
	f := newFixture(t, roleCfg)
	c := f.counted()
	ctx := context.Background()
	a, err := f.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "A"})
	require.NoError(t, err)
	f.importWorkflow(ctx, &tickets.Workflow{Ticket: a.ID, Stage: tickets.StageLeadIntake, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic}})
	release := make(chan struct{})
	c.mu.Lock()
	c.block, c.blockID = release, a.ID
	c.mu.Unlock()
	go func() {
		_, _ = f.mgr.Flow().Change(ctx, ident.UserPrincipal(), a.ID, &tickets.WorkflowChange{Event: tickets.WorkflowCancel{
			WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}}}})
	}()
	<-c.entered
	title := "A renamed"
	_, err = f.tickets.Update(ctx, ident.UserPrincipal(), a.ID, &tickets.TicketChange{Title: &title})
	require.NoError(t, err)
	b := f.workflowTask("B")
	spawned := func() bool {
		_, err := f.state.Agents.LiveForTicket(ctx, b.ID)
		return err == nil
	}
	got := assert.Eventually(t, spawned, 5*time.Second, 20*time.Millisecond, "B isn't started while A's call is in flight")
	close(release)
	if !got {
		require.Eventually(t, spawned, 5*time.Second, 20*time.Millisecond, "B starts once A's call ends")
		t.Log("B started only after A's call returned")
	}
}

// Another host's ticket in review.
func TestZZAnotherHostsReviewIsClaimedOverAndOver(t *testing.T) {
	f := newFixture(t, sharedYAML+"harnesses: {claude-code: {}}\n")
	c := f.counted()
	ctx := f.ctx()
	tk, err := f.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "theirs", Assignee: "ada", Status: tickets.StatusOpen})
	require.NoError(t, err)
	f.claimFromAttic(tk.ID)
	f.setStatus(tk.ID, tickets.StatusInProgress)
	f.importWorkflow(ctx, &tickets.Workflow{Ticket: tk.ID, Stage: tickets.StageReviewing, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Reviewer: "r", PRs: []tickets.PullRequest{{ID: "p", Head: "h"}}}})
	c.claims.Store(0)
	c.wf.Store(0)
	f.mgr.Kick()
	time.Sleep(2 * time.Second)
	t.Logf("claims in 2s: %d, GetWorkflow: %d", c.claims.Load(), c.wf.Load())
	assert.Zero(t, c.claims.Load())
}

// The lead waits on the user's answer when a child is approved.
func TestZZAHandOverAnswersTheLeadsQuestion(t *testing.T) {
	f := newFixture(t, roleCfg)
	ctx := context.Background()
	epic := f.workflowEpic("E")
	f.await(agents.EventSpawned, heldFor(epic.ID))
	f.mgr.WaitStarts()
	s := f.session()
	f.user(s)
	lead := f.agentFor(epic.ID)
	f.roleTurn(s, func() {
		_, err := f.mgr.Ask(ctx, ident.AgentPrincipal(lead.ID, epic.ID), "drop the old table?", nil, "")
		require.NoError(t, err)
	})
	require.Equal(t, 1, f.openAsks(lead.ID))
	child, err := f.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "child"})
	require.NoError(t, err)
	_, err = f.tickets.Claim(ctx, ident.UserPrincipal(), child.ID, &tickets.Machine{ID: machine})
	require.NoError(t, err)
	f.importWorkflow(ctx, &tickets.Workflow{Ticket: child.ID, Stage: tickets.StageInReview, Parent: epic.ID, Epic: epic.ID,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: lead.ID, PRs: []tickets.PullRequest{{ID: "pr", Head: "h"}}}})
	require.NoError(t, f.mgr.Decide(ctx, ident.UserPrincipal(), child.ID, "approve", "", map[string]string{"pr": "h"}))
	assert.Equal(t, 1, f.openAsks(lead.ID), "approving a child answered the lead's question to the user")
}

// git can't say whether the branch has commits; the dev says there is no PR.
func TestZZNoPRIsTakenWhenTheBranchCannotBeRead(t *testing.T) {
	f := newFixture(t, roleCfg)
	ctx := context.Background()
	tk := f.workflowTask("x")
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	s1 := f.session()
	f.user(s1)
	dev := f.agentFor(tk.ID)
	f.wts.mu.Lock()
	f.wts.describeErr = errors.New("git: index.lock")
	f.wts.mu.Unlock()
	var err error
	f.roleTurn(s1, func() {
		err = f.mgr.Review(ctx, ident.AgentPrincipal(dev.ID, tk.ID), "submit", "", "nothing to review")
	})
	wf, _ := f.workflow(ctx, tk.ID)
	assert.Error(t, err, "stage %s, NoPR %v", wf.Stage, wf.Ctx.NoPR)
}

// ticketRoutes.create files the ticket, then its workflow row, in two calls.
// This is a scheduler pass landing between them.
func TestZZATaskWhoseRowComesAfterTheSchedulerIsAnEpic(t *testing.T) {
	f := newFixture(t, roleCfg)
	ctx := f.ctx()
	tk, err := f.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "task", Assignee: "ada", Repos: []string{"app"}, Status: tickets.StatusOpen})
	require.NoError(t, err)
	f.await(agents.EventSpawned, heldFor(tk.ID))
	wf, err := f.mgr.Flow().Ensure(ctx, &tickets.Workflow{Ticket: tk.ID, Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: "lead"}})
	require.NoError(t, err, "the route isn't told")
	assert.Equal(t, tickets.WorkflowTask, wf.Ctx.Kind)
}
