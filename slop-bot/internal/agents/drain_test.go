package agents_test

import (
	"context"
	"errors"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Tests of the daemon's drain (Manager.Stop): what it waits for, and what
// it does once its deadline has passed.

// onStop runs do on every stop the drain asks of agent's conversation,
// before the stop goes through; do is told how many came before.
func (f *fixture) onStop(agent ident.AgentID, do func(n int32)) {
	var calls atomic.Int32
	f.hooks.set(func(h *harnessHooks) {
		h.stop = func(id ident.AgentID) {
			if id == agent {
				do(calls.Add(1) - 1)
			}
		}
	})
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
	f.onStop(a.ID, func(n int32) {
		if n == 0 {
			cancel()
		}
	})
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
	f.onStop(a.ID, func(n int32) {
		if n == 0 {
			cancel()
			<-hung // the graceful stop never returns
		}
	})
	require.ErrorIs(t, f.mgr.Stop(ctx), context.Canceled)
	_, err := s.Await(f.ctx(), "never sent")
	require.ErrorContains(t, err, "session ended", "forced")
}

// A Stop that lands while another is draining waits for it, bounded by its
// own context, rather than returning nil at once.
func TestASecondStopWaitsForTheFirst(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, a := f.working("t")
	draining := make(chan struct{})
	f.onStop(a.ID, func(n int32) {
		if n == 0 {
			close(draining)
		}
	})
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

// stopPastTheGrace stops f's manager with a deadline already passed, moving
// the fake clock on until the drain gives up on what it still waits for.
func (f *fixture) stopPastTheGrace() error {
	f.t.Helper()
	return f.untilStopped(f.stopGivenUp())
}

// stopGivenUp starts a stop of f's manager with a deadline already passed,
// and gives its result.
func (f *fixture) stopGivenUp() <-chan error {
	gaveUp, cancel := context.WithCancel(f.ctx())
	cancel()
	stopped := make(chan error, 1)
	go func() { stopped <- f.mgr.Stop(gaveUp) }()
	return stopped
}

// untilStopped moves the fake clock on until the stop gives up on what it
// still waits for, and returns its error.
func (f *fixture) untilStopped(stopped <-chan error) error {
	for {
		select {
		case err := <-stopped:
			return err
		default:
			f.clock.Advance(agents.ForceStopGrace)
			runtime.Gosched()
		}
	}
}

// hangResumes makes every resume's harness start hang, past its context's
// end, until release is closed: entered is closed once one has begun.
func (f *fixture) hangResumes() (entered, release chan struct{}) {
	entered, release = make(chan struct{}), make(chan struct{})
	f.hooks.set(func(h *harnessHooks) {
		h.ignoresCancel = true
		h.start = func(_ context.Context, _ *harness.Workspace, resume *harness.ConversationRef) error {
			if resume == nil {
				return nil
			}
			close(entered)
			<-release
			return nil
		}
	})
	return entered, release
}

// A resume a start asked for (a recovery's, an unpark's) that hangs past
// the drain's cancel doesn't hold the start: it returns with the drain,
// whose fence then shuts the agent down with the rest, within the one
// grace, rather than the grace spent on the start and again on the agents.
// What the resume brings up late is stopped, not adopted.
func TestAStartsHungResumeIsTheAgentsToStopNotTheStarts(t *testing.T) {
	t.Parallel()
	for name, hang := range map[string]func(f *fixture) (entered, release chan struct{}){
		"a recovery": func(f *fixture) (chan struct{}, chan struct{}) {
			s, _ := f.working("t")
			entered, release := f.hangResumes()
			f.do(s, fake.Command{Cmd: fake.CmdExit, Code: 3})
			return entered, release
		},
		"an unpark": func(f *fixture) (chan struct{}, chan struct{}) {
			_, a1 := f.waitingAgent("first", nil)
			f.clock.Advance(time.Minute)
			_, _ = f.waitingAgent("second", nil)
			f.file("third", nil)
			f.await(agents.EventParked, of(a1.Agent))
			s3 := f.session()
			f.user(s3)
			f.clock.Advance(time.Minute)
			a3 := f.agentFor(f.ticketTitled("third"))
			f.turn(s3, func() { f.ask(ident.AgentPrincipal(a3.ID, a3.Ticket)) })
			f.await(agents.EventState, func(e *state.Event) bool { return e.Agent == a3.ID && toState(state.StateWaitingUser)(e) })
			entered, release := f.hangResumes()
			f.tell(a1.Agent, "CSV")
			return entered, release
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, twoLive)
			entered, release := hang(f)
			<-entered

			stopped := f.stopGivenUp()
			<-f.mgr.StartsSettled() // with the drain, the resume still hung
			err := f.untilStopped(stopped)
			require.ErrorContains(t, err, "work outlived the drain", "the agent's, reported")

			close(release)
			resumed := f.session()
			_, err = resumed.Await(f.ctx(), "never sent")
			require.ErrorContains(t, err, "session ended", "its conversation was stopped, not left running")
		})
	}
}

// A resume that ignores the drain's cancellation and is still running when
// the drain gives up on it can't bring an agent's conversation up after
// the drain has stopped the ones it had: it is stopped instead. A resume is
// the case that matters: a spawn's kick-off fails on its ended context and
// cleans up, but a resume carries on. It is the agent's work, reported as
// the agent's: the start that asked for it returned with the drain.
func TestAStartThatOutlivesTheDrainIsStoppedNotAdopted(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	f.waitingAgent("t", nil)
	require.NoError(t, f.mgr.Stop(f.ctx()))
	entered, release := make(chan struct{}), make(chan struct{})
	f.hooks.set(func(h *harnessHooks) {
		h.ignoresCancel = true
		h.start = func(context.Context, *harness.Workspace, *harness.ConversationRef) error {
			close(entered)
			<-release
			return nil
		}
	})
	f.startAgain()
	<-entered
	err := f.stopPastTheGrace()
	require.ErrorContains(t, err, "work outlived the drain")

	close(release)
	resumed := f.session()
	_, err = resumed.Await(f.ctx(), "never sent")
	require.ErrorContains(t, err, "session ended", "its conversation was stopped, not left running")
}

// A sweep's hand-back whose resume hangs past the drain is the agent's
// work, reported as the agent's (the sweep itself returns with the drain);
// Exited closes only once it has gone, so the daemon doesn't close
// state.db under it.
func TestASweepsHungResumeIsReportedAndExitedWaitsForIt(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "agents: {attach_lease: 30s}\n")
	s, a := f.working("t")
	f.attached(s, a, &agents.AttachRequest{})
	inSweep, release := make(chan struct{}), make(chan struct{})
	// The sweep hands the expired attach back; its resume's start is held.
	f.hooks.set(func(h *harnessHooks) {
		h.start = func(context.Context, *harness.Workspace, *harness.ConversationRef) error {
			close(inSweep)
			<-release
			return errors.New("released")
		}
	})
	f.clock.Advance(time.Hour) // the lease expires, and the sweeper ticks
	<-inSweep
	err := f.stopPastTheGrace()
	require.ErrorContains(t, err, "work outlived the drain")
	select {
	case <-f.mgr.Exited():
		require.FailNow(t, "exited with the sweep's resume still in flight")
	default:
	}
	close(release)
	<-f.mgr.Exited()
}

// A spawn the fence turns away has made its agent's record and worktrees
// already: it is cleaned up as a start cut short by the stop is, released
// with its worktrees removed and its ticket not parked, or the record would
// keep the ticket from ever getting an agent.
func TestASpawnTurnedAwayByTheFenceLeavesNoLiveAgent(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	entered, release := make(chan struct{}), make(chan struct{})
	f.hooks.set(func(h *harnessHooks) {
		h.ignoresCancel = true
		h.start = func(context.Context, *harness.Workspace, *harness.ConversationRef) error {
			close(entered)
			<-release
			return nil
		}
	})
	tk := f.file("t", nil)
	<-entered
	require.ErrorContains(t, f.stopPastTheGrace(), "starts still in flight")
	close(release)
	f.mgr.WaitStarts()

	f.noLiveAgent(tk.ID)
	f.wts.mu.Lock()
	cleaned := append([]ident.TicketID(nil), f.wts.cleanups...)
	f.wts.mu.Unlock()
	assert.Equal(t, []ident.TicketID{tk.ID}, cleaned, "its worktrees were cleaned up")
	assert.NotEqual(t, tickets.StatusMisconfigured, f.ticket(tk.ID).Status, "not a ticket that can't run")
}

// A late start the fence turns away whose conversation won't stop (the
// driver's kill failed, the harness still there) keeps its worktrees: they
// aren't cleaned up under a harness still working in them, and its record
// is left for the next start. Exited waits while the start is still stopping
// its conversation.
func TestAFencedStartWhoseHarnessWontStopKeepsItsWorktrees(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	entered, release := make(chan struct{}), make(chan struct{})
	killing, failKill := make(chan struct{}), make(chan struct{})
	f.hooks.set(func(h *harnessHooks) {
		h.ignoresCancel = true
		h.start = func(context.Context, *harness.Workspace, *harness.ConversationRef) error {
			close(entered)
			<-release
			return nil
		}
		h.forceFails = func() error {
			close(killing)
			<-failKill
			return errors.New("the kill timed out")
		}
	})
	tk := f.file("t", nil)
	<-entered
	require.ErrorContains(t, f.stopPastTheGrace(), "starts still in flight")
	close(release)
	s := f.session()
	<-killing
	select {
	case <-f.mgr.Exited():
		require.FailNow(t, "exited while the late start was still stopping its conversation")
	default:
	}
	close(failKill)
	f.mgr.WaitStarts()

	f.wts.mu.Lock()
	cleaned := append([]ident.TicketID(nil), f.wts.cleanups...)
	f.wts.mu.Unlock()
	assert.Empty(t, cleaned, "no cleanup under a harness still running")
	_, err := s.Do(f.ctx(), fake.Command{Cmd: fake.CmdText, Text: "still here"})
	require.NoError(t, err, "the harness is still there")
	_ = f.agentFor(tk.ID) // its record is left live, for the next start
	<-f.mgr.Exited()
}

// The record a fenced start keeps for a harness that wouldn't stop says
// which conversation it is, so the next start resumes it (or adopts a
// lasting session) instead of taking it for one that never started and
// cleaning up the worktrees the harness may still be in.
func TestARestartResumesAFencedStartWhoseHarnessWouldntStop(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	entered, release := make(chan struct{}), make(chan struct{})
	f.hooks.set(func(h *harnessHooks) {
		h.ignoresCancel = true
		h.start = func(_ context.Context, _ *harness.Workspace, resume *harness.ConversationRef) error {
			if resume == nil {
				close(entered)
				<-release
			}
			return nil
		}
		h.forceFails = func() error { return errors.New("the kill timed out") }
	})
	tk := f.file("t", nil)
	<-entered
	require.ErrorContains(t, f.stopPastTheGrace(), "starts still in flight")
	close(release)
	late := f.session()
	f.mgr.WaitStarts()

	f.hooks.set(func(h *harnessHooks) { h.forceFails, h.start = nil, nil })
	f.startAgain()
	resumed := f.session()
	assert.True(t, resumed.Resumed)
	assert.Equal(t, late.ID, resumed.ID, "the conversation the fenced start left running")
	f.wts.mu.Lock()
	cleaned := append([]ident.TicketID(nil), f.wts.cleanups...)
	f.wts.mu.Unlock()
	assert.Empty(t, cleaned, "its worktrees weren't cleaned up")
	assert.Nil(t, f.agentFor(tk.ID).EndedAt)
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
	f.onStop(agent.Agent, func(n int32) {
		if n > 0 {
			return
		}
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
	f.onStop(b.ID, func(n int32) {
		if n > 0 {
			return
		}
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

// A clean Stop leaves the slotScheduler stopped as it returns: the daemon
// goes on to close state.db without waiting for Exited, and a tell through
// the socket, which outlives the agents, must find nothing to write. (Its
// closing from watchExit instead, a moment later, is a race this pins the
// contract against but can't catch every time.)
func TestACleanStopEndsTheSlotScheduler(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	_, a := f.waitingAgent("t", nil)
	require.NoError(t, f.mgr.Stop(f.ctx()))

	assert.True(t, f.mgr.SlotSchedulerStopped())
	_, err := f.mgr.Tell(f.ctx(), ident.UserPrincipal(), string(a.Agent), "after the stop", false)
	require.NoError(t, err, "queued in the inbox, for the next start")
	assert.Empty(t, f.queuedTickets(state.PoolNormal), "no slot queue write")
}

// A record left stale (a failed write not put right before the daemon
// stopped) says the agent is mid-work when its process has gone. A restart
// doesn't take the record's word for a running process: it resumes the
// conversation by its id, told its last turn may have been cut short, as
// it would after a crash.
func TestARestartResumesAnAgentWhoseStaleRecordSaysItWasWorking(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, a := f.waitingAgent("t", nil)
	f.restartWith(func() {
		_, err := f.state.Agents.SetState(context.Background(), &state.Transition{Agent: a.Agent, To: state.StateWorking, Reason: "a stale record"})
		require.NoError(t, err)
	})

	resumed := f.session()
	assert.True(t, resumed.Resumed)
	assert.Equal(t, s.ID, resumed.ID, "the same conversation, by its id")
	assert.Contains(t, f.user(resumed).Text, "your last turn may have been cut short")
}
