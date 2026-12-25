package agents_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/fake"
	"github.com/lowaa/slop-factory/harness/testwait"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// freeRunning is newFixture, named by the tests that must keep the scheduler
// running by itself, as the daemon's does: those of a restart, a drain and
// the concurrency limits, where its passes overlap the starts, parks and
// stops they decide about. Under -race they are what finds a race between
// the two, which a stepped scheduler (newSteppedFixture) can't show. Don't
// step one to cure a flake: find out what it raced.
func freeRunning(t *testing.T, cfgYAML string) *fixture {
	t.Helper()
	return newFixture(t, cfgYAML)
}

// unseen files a ticket for the user that no pass has seen, nor any is about
// to: a pass has just listed the tickets without it, and nothing has asked
// for another. What starts it is what comes next.
func (f *fixture) unseen(title string) *tickets.Ticket {
	f.t.Helper()
	f.startsOver()
	listed, release := make(chan struct{}), make(chan struct{})
	f.racing.afterLists(func([]*tickets.Ticket) {
		listed <- struct{}{}
		<-release
	})
	nextList := func() {
		select {
		case <-listed:
		case <-f.ctx().Done():
			require.FailNow(f.t, "no pass came")
		}
	}
	f.mgr.Kick()
	nextList()
	for f.mgr.KicksPending() > 0 {
		release <- struct{}{}
		nextList()
	}
	f.racing.afterLists(nil)
	tk, err := f.tickets.Create(f.ctx(), ident.UserPrincipal(), &tickets.NewTicket{Title: title, Assignee: "ada", Repos: []string{"app"}})
	require.NoError(f.t, err)
	release <- struct{}{}
	return tk
}

// As the daemon makes it, a manager's scheduler makes its passes unasked:
// for a ticket's event, for a kick, and when its own timer says.
func TestTheSchedulerMakesItsOwnPasses(t *testing.T) {
	t.Parallel()
	f := freeRunning(t, "")
	starts := func(tk *tickets.Ticket) {
		f.await(agents.EventSpawned, heldFor(tk.ID))
		f.user(f.session())
		f.startSettled(tk.ID)
	}

	starts(f.unseen("by its event"))

	f.racing.dontSend(tickets.EventCreated)
	kicked := f.unseen("by a kick")
	f.mgr.Kick()
	starts(kicked)

	timed := f.unseen("by the timer")
	f.clock.Advance(agents.ReconcileEvery)
	starts(timed)
}

// Stepped, neither a ticket's event, a kick nor a timer makes a pass: the
// next one asked for sees to them all, and is one pass.
func TestASteppedSchedulerWaitsToBeAsked(t *testing.T) {
	t.Parallel()
	f := newSteppedFixture(t, oneSlot)
	f.pass() // the one Start asks for
	lists := f.racing.countLists(nil)

	first := f.file("first", nil)
	f.clock.Advance(agents.ReconcileEvery)
	second := f.file("second", nil)
	assert.Zero(t, lists.Load(), "no pass has looked for work")
	assert.Zero(t, f.count(ofType("", agents.EventSpawned)))

	f.pass()
	assert.Equal(t, int32(1), lists.Load(), "one pass, not one for each")
	f.await(agents.EventSpawned, heldFor(first.ID))
	s := f.session()
	a := f.kickedOff(s, first.ID)
	by := ident.AgentPrincipal(a.ID, first.ID)
	f.turnBegun(s, by)
	f.ask(by)
	f.do(s, fake.Command{Cmd: fake.CmdTurnEnd})
	f.await(agents.EventState, func(e *state.Event) bool { return e.Agent == a.ID && toState(state.StateWaitingUser)(e) })
	f.startsOver()
	f.noLiveAgent(second.ID)

	f.pass()
	f.await(agents.EventSpawned, heldFor(second.ID))
}

// countingTickets counts the calls a scheduler pass should make few of, and
// holds a workflow change to blockID, once block is set, until it is closed.
type countingTickets struct {
	tickets.TicketingSystem
	wf, claims atomic.Int32
	mu         sync.Mutex
	block      chan struct{}
	entered    chan struct{}
	blockID    ident.TicketID
}

func (c *countingTickets) GetWorkflow(ctx context.Context, id ident.TicketID) (*tickets.Workflow, error) {
	c.wf.Add(1)
	return c.TicketingSystem.GetWorkflow(ctx, id)
}

func (c *countingTickets) Claim(ctx context.Context, by ident.Principal, id ident.TicketID, m *tickets.Machine) (*tickets.Ticket, error) {
	c.claims.Add(1)
	return c.TicketingSystem.Claim(ctx, by, id, m)
}

func (c *countingTickets) ChangeWorkflow(ctx context.Context, by ident.Principal, id ident.TicketID, ch *tickets.WorkflowChange) (*tickets.WorkflowResult, error) {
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

// counted has the manager see its ticketing system through a countingTickets.
func (f *fixture) counted() *countingTickets {
	c := &countingTickets{entered: make(chan struct{}, 4)}
	f.restartWith(func() {
		c.TicketingSystem = f.racing.TicketingSystem
		f.racing.TicketingSystem = c
	})
	return c
}

// With the workflow off, over tickets that wait for the one slot.
func TestAPassReadsNoWorkflowPerWaitingTicket(t *testing.T) {
	t.Parallel()
	f := newSteppedFixture(t, "harnesses: {claude-code: {}}\nconcurrency: {max_active: 1}\n")
	c := f.counted()
	for range 30 {
		_, err := f.tickets.Create(f.ctx(), ident.UserPrincipal(), &tickets.NewTicket{Title: "t", Assignee: "ada", Repos: []string{"app"}, Status: tickets.StatusOpen})
		require.NoError(t, err)
	}
	f.pass()
	f.startsOver()
	c.wf.Store(0)
	f.pass()
	// The one agent running may report meanwhile, which reads its own row.
	assert.Less(t, int(c.wf.Load()), 5, "GetWorkflow calls, which don't grow with the 30 tickets")
}

// A change to ticket A is held in the ticketing system, and an event for A
// comes meanwhile.
func TestASlowWorkflowChangeHoldsUpNoOtherTicket(t *testing.T) {
	t.Parallel()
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
	// Released on a failure too, so A's call isn't left blocked through the
	// fixture's cleanup.
	released := sync.OnceFunc(func() { close(release) })
	t.Cleanup(released)
	testwait.Until(t, "B to start while A's call is in flight", spawned)
	released()
}

func TestAPassTriesNoClaimOnAnotherHostsReview(t *testing.T) {
	t.Parallel()
	f := newSteppedFixture(t, sharedYAML+"harnesses: {claude-code: {}}\n")
	c := f.counted()
	ctx := f.ctx()
	tk, err := f.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "theirs", Assignee: "ada", Status: tickets.StatusOpen})
	require.NoError(t, err)
	f.claimFromAttic(tk.ID)
	f.setStatus(tk.ID, tickets.StatusInProgress)
	f.importWorkflow(ctx, &tickets.Workflow{Ticket: tk.ID, Stage: tickets.StageReviewing, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Reviewer: "r", PRs: []tickets.PullRequest{{ID: "p", Head: "h"}}}})
	c.claims.Store(0)
	f.pass()
	f.startsOver() // a start claims its ticket off the scheduler's goroutine
	assert.Zero(t, c.claims.Load())
}
