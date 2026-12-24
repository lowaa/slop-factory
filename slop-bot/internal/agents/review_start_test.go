package agents_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/fake"
	"github.com/lowaa/slop-factory/harness/testwait"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// startHold holds one ticket's next start at a point of the test's choosing,
// and says when a review is waiting on it.
type startHold struct {
	mu       sync.Mutex
	ticket   ident.TicketID
	reached  chan struct{}
	release  chan struct{}
	waiting  chan struct{}
	reachOne sync.Once
	waitOne  sync.Once
	freeOne  sync.Once
}

func newStartHold(f *fixture) *startHold {
	h := &startHold{reached: make(chan struct{}), release: make(chan struct{}), waiting: make(chan struct{})}
	f.t.Cleanup(h.free)
	f.mgr.OnStartBusy(func(id ident.TicketID) {
		if h.is(id) {
			h.waitOne.Do(func() { close(h.waiting) })
		}
	})
	return h
}

// arm holds ticket's next start from now on.
func (h *startHold) arm(ticket ident.TicketID) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.ticket = ticket
}

func (h *startHold) is(id ident.TicketID) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.ticket != "" && h.ticket == id
}

// hold is the start's side, in the harness's Send: for the armed ticket's
// reviewer, it blocks until free, and reports err.
func (h *startHold) hold(f *fixture, agent ident.AgentID, err error) error {
	a, gErr := f.state.Agents.Get(context.Background(), agent)
	if gErr != nil || a.Pool != state.PoolReview || !h.is(a.Ticket) {
		return nil
	}
	h.reachOne.Do(func() { close(h.reached) })
	<-h.release
	return err
}

func (h *startHold) free() { h.freeOne.Do(func() { close(h.release) }) }

// reviewing has a task's dev submit, and arms hold for its reviewer's start.
func (f *fixture) reviewing(h *startHold, title string) *tickets.Ticket {
	f.t.Helper()
	tk := f.workflowTask(title)
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	s := f.session()
	f.user(s)
	dev := f.agentFor(tk.ID)
	h.arm(tk.ID)
	f.roleTurn(s, func() {
		require.NoError(f.t, f.mgr.Review(f.ctx(), ident.AgentPrincipal(dev.ID, tk.ID), "submit", "https://example.test/pr/1", "ready"))
	})
	f.await(agents.EventFinished, of(dev.ID))
	return tk
}

// review runs an approve as agent on ticket, on its own goroutine.
func (f *fixture) review(ctx context.Context, agent ident.AgentID, ticket ident.TicketID) <-chan error {
	done := make(chan error, 1)
	go func() { done <- f.mgr.Review(ctx, ident.AgentPrincipal(agent, ticket), "approve", "", "looks good") }()
	return done
}

// A reviewer's approve can come before its start's last steps, which follow
// the kick-off: it waits for them, rather than be refused as starting, and
// nothing they do waits on it.
func TestAReviewWaitsForItsAgentsStartToSettle(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	h := newStartHold(f)
	// Held once the harness has the kick-off: the start's last steps follow.
	f.hooks.set(func(hk *harnessHooks) { hk.sent = func(id ident.AgentID) { _ = h.hold(f, id, nil) } })
	tk := f.reviewing(h, "Waits")
	testwait.Recv(t, "the reviewer's kick-off", h.reached)
	sRev := f.session()
	assert.Contains(t, f.user(sRev).Text, "Review ticket")
	reviewer := f.agentFor(tk.ID)

	f.do(sRev, fake.Command{Cmd: fake.CmdTurnStart})
	done := f.review(f.ctx(), reviewer.ID, tk.ID)
	testwait.Recv(t, "the approve to wait on the start", h.waiting)
	h.free()
	err, _ := testwait.Recv(t, "the approve", done)
	require.NoError(t, err)
	f.do(sRev, fake.Command{Cmd: fake.CmdTurnEnd})
	wf, err := f.workflow(f.ctx(), tk.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StageApproved, wf.Stage)
}

// The approve's own context ends its wait.
func TestAReviewsWaitForAStartEndsWithItsContext(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	h := newStartHold(f)
	// Held once the harness has the kick-off: the start's last steps follow.
	f.hooks.set(func(hk *harnessHooks) { hk.sent = func(id ident.AgentID) { _ = h.hold(f, id, nil) } })
	tk := f.reviewing(h, "Gives up")
	testwait.Recv(t, "the reviewer's kick-off", h.reached)
	reviewer := f.agentFor(tk.ID)

	ctx, cancel := context.WithCancel(f.ctx())
	done := f.review(ctx, reviewer.ID, tk.ID)
	testwait.Recv(t, "the approve to wait on the start", h.waiting)
	cancel()
	err, _ := testwait.Recv(t, "the approve", done)
	require.ErrorIs(t, err, context.Canceled)
	h.free()
	f.mgr.WaitStarts()
	wf, err := f.workflow(f.ctx(), tk.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StageReviewing, wf.Stage, "nothing was approved")
}

// A start that fails while the approve waits on it leaves no agent to
// approve: the approve is refused, not left waiting.
func TestAReviewWaitingOnAStartThatFailsIsRefused(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	h := newStartHold(f)
	// The kick-off's Send is held, then fails: the agent is live meanwhile.
	broken := errors.New("the harness went away")
	f.hooks.set(func(hk *harnessHooks) {
		hk.send = func(_ context.Context, id ident.AgentID, _ *harness.Message) error { return h.hold(f, id, broken) }
	})
	tk := f.reviewing(h, "Fails")
	testwait.Recv(t, "the reviewer's kick-off", h.reached)
	reviewer := f.agentFor(tk.ID)
	require.Equal(t, state.PoolReview, reviewer.Pool)

	done := f.review(f.ctx(), reviewer.ID, tk.ID)
	testwait.Recv(t, "the approve to wait on the start", h.waiting)
	h.free()
	err, _ := testwait.Recv(t, "the approve", done)
	require.ErrorIs(t, err, agents.ErrNoLiveAgent)
	assert.NotErrorIs(t, err, agents.ErrNotMovable, "not told to try again")
}
