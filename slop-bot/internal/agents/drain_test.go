package agents_test

import (
	"context"
	"runtime"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/ident"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/tickets"
)

// Tests of the daemon's drain (Manager.Stop): what it waits for, what it
// refuses to start, and what it does once its deadline has passed.

// onStop runs f the first time the drain asks agent's conversation to stop:
// the drain has reached the agents by then, and the socket, which outlives
// them, can still bring work.
func (f *fixture) onStop(agent ident.AgentID, do func()) {
	var fired atomic.Bool
	f.hooks.set(func(h *harnessHooks) {
		h.stop = func(id ident.AgentID) {
			if id == agent && fired.CompareAndSwap(false, true) {
				do()
			}
		}
	})
}

// A message that arrives as the drain reaches an idle agent must not start
// a turn the drain then waits for (and, past its deadline, kills): it waits
// in the slot queue for the next start.
func TestATellDuringTheDrainWaitsForTheNextStart(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, tk, agent := f.openAndStarted("t")
	f.turn(s, func() { f.ask(agent) })
	f.await(agents.EventState, toState(state.StateWaitingUser))

	told := make(chan error, 1)
	f.onStop(agent.Agent, func() {
		_, err := f.mgr.Tell(context.Background(), ident.UserPrincipal(), string(agent.Agent), "late message", false)
		told <- err
	})
	delivered := make(chan *fake.Report, 1)
	go func() {
		// Ends with the session, unless the drain delivers the tell.
		if r, err := s.Await(context.Background(), fake.RepUser); err == nil {
			delivered <- r
		}
	}()
	stopped := make(chan error, 1)
	go func() { stopped <- f.mgr.Stop(f.ctx()) }()
	require.NoError(t, <-told)
	select {
	case err := <-stopped:
		require.NoError(t, err)
	case r := <-delivered:
		require.FailNow(t, "the drain started a turn", "delivered %q", r.Text)
	}
	assert.Equal(t, 1, f.pending(agent.Agent), "the message waits")
	assert.Equal(t, []ident.TicketID{tk.ID}, f.queuedTickets(state.PoolNormal), "in the slot queue, for the next start")

	f.restartWith(nil)
	resumed := f.session()
	assert.Contains(t, f.user(resumed).Text, "late message", "the next start delivers it")
}

// Past its deadline the drain kills what it was waiting for, and says so:
// an agent stuck mid-turn is killed, not recorded as crashed, and resumed
// by the next start, told its turn may have been cut short. A second Stop
// reports what the first did, rather than nil while the first's work may
// still be under way.
func TestADrainPastItsDeadlineKillsTheAgentAndReportsIt(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, a := f.working("t")
	ctx, cancel := context.WithCancel(f.ctx())
	// The deadline passes as the drain waits for the turn to end.
	f.onStop(a.ID, cancel)
	err := f.mgr.Stop(ctx)
	require.ErrorIs(t, err, context.Canceled)
	_, err = s.Await(f.ctx(), "never sent")
	require.ErrorContains(t, err, "session ended", "the agent stuck mid-turn was killed")

	require.ErrorIs(t, f.mgr.Stop(f.ctx()), context.Canceled, "a second Stop reports the first's result")
	back, err := f.state.Agents.Get(f.ctx(), a.ID)
	require.NoError(t, err)
	assert.Nil(t, back.EndedAt)
	assert.Equal(t, state.StateRefining, back.State, "killed by the drain, not crashed")

	f.startAgain()
	resumed := f.session()
	assert.Equal(t, s.ID, resumed.ID)
	assert.Contains(t, f.user(resumed).Text, "slop-bot restarted")
}

// A conversation whose graceful stop doesn't return (a harness that
// ignores it, a driver blocked) is forced once the deadline has passed:
// the drain is bounded by its ctx, not by the harness.
func TestAGracefulStopThatHangsIsForcedPastTheDeadline(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, a := f.working("t")
	ctx, cancel := context.WithCancel(f.ctx())
	hung := make(chan struct{})
	t.Cleanup(func() { close(hung) })
	// Only the first stop, the graceful one, hangs.
	f.onStop(a.ID, func() {
		cancel()
		<-hung
	})
	require.ErrorIs(t, f.mgr.Stop(ctx), context.Canceled)
	_, err := s.Await(f.ctx(), "never sent")
	require.ErrorContains(t, err, "session ended", "forced")
}

// An ended agent's cleanup still running when the deadline passes is
// waited for, ForceStopGrace more, and reported if it outlasts that: the
// daemon closes the stores it writes to next.
func TestADrainPastItsDeadlineWaitsOutAnEndingAgentsCleanup(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	_, a := f.working("t")
	inCleanup, release := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(release) })
	f.wts.mu.Lock()
	f.wts.beforeCleanup = func() { close(inCleanup); <-release }
	f.wts.mu.Unlock()
	f.setStatus(a.Ticket, tickets.StatusCancelled)
	<-inCleanup

	gaveUp, cancel := context.WithCancel(f.ctx())
	cancel()
	stopped := make(chan error, 1)
	go func() { stopped <- f.mgr.Stop(gaveUp) }()
	// The grace runs on the fake clock: moved on until Stop gives up.
	for {
		select {
		case err := <-stopped:
			require.ErrorIs(t, err, context.Canceled)
			require.ErrorContains(t, err, "still being cleaned up", "waited for, then reported")
			return
		default:
			f.clock.Advance(agents.ForceStopGrace)
			runtime.Gosched()
		}
	}
}

// A Stop that lands while another is draining waits for it, bounded by its
// own context, rather than returning nil at once.
func TestASecondStopWaitsForTheFirst(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, a := f.working("t")
	draining := make(chan struct{})
	f.onStop(a.ID, func() { close(draining) })
	first := make(chan error, 1)
	go func() { first <- f.mgr.Stop(f.ctx()) }()
	<-draining

	gaveUp, cancel := context.WithCancel(f.ctx())
	cancel()
	require.ErrorIs(t, f.mgr.Stop(gaveUp), context.Canceled, "the first is still waiting on the turn")
	f.do(s, fake.Command{Cmd: fake.CmdTurnEnd})
	require.NoError(t, <-first)
	require.NoError(t, f.mgr.Stop(f.ctx()))
}

// A hand-back that lands once the drain has begun is refused, before it
// lets go of the lease: finishing or resuming the agent then would write
// to databases the daemon is about to close. The attach stands, so the
// CLI's reconnect hands it back to the next daemon.
func TestAHandBackDuringTheDrainIsLeftForTheNextStart(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, a := f.working("t")
	f.attached(s, a, &agents.AttachRequest{})
	require.NoError(t, f.mgr.Done(f.ctx(), ident.AgentPrincipal(a.ID, a.Ticket), "by hand"))
	// Another agent, whose stop shows the drain under way.
	other, b := f.working("other")
	handedBack := make(chan error, 1)
	f.onStop(b.ID, func() {
		_, err := f.mgr.HandBack(context.Background(), a.ID, holder, "the person quit the TUI")
		handedBack <- err
	})
	stopped := make(chan error, 1)
	go func() { stopped <- f.mgr.Stop(f.ctx()) }()
	require.ErrorIs(t, <-handedBack, agents.ErrStopping)
	f.do(other, fake.Command{Cmd: fake.CmdTurnEnd})
	require.NoError(t, <-stopped)
	back, err := f.state.Agents.Get(f.ctx(), a.ID)
	require.NoError(t, err)
	require.NotNil(t, back.Lease, "the attach still holds its lease")
	assert.Nil(t, back.EndedAt)

	m := f.restarted()
	out, err := m.HandBack(f.ctx(), a.ID, holder, "the person quit the TUI")
	require.NoError(t, err)
	assert.Equal(t, agents.Finished, out)
	f.await(agents.EventFinished, of(a.ID))
}
