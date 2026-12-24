package agents_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// timingOut makes the first n starts hang until their context ends, saying
// so on entered once each has begun, so the test can run its clock past
// the start timeout; the rest start.
func (f *fixture) timingOut(n int32) <-chan struct{} {
	entered := make(chan struct{}, n)
	var starts atomic.Int32
	f.hooks.set(func(h *harnessHooks) {
		h.start = func(ctx context.Context, _ *harness.Workspace, _ *harness.ConversationRef) error {
			if starts.Add(1) > n {
				return nil
			}
			entered <- struct{}{}
			<-ctx.Done()
			return ctx.Err()
		}
	})
	return entered
}

// timesOut runs the clock past the start timeout of the start that has
// entered, and waits for it to fail.
func (f *fixture) timesOut(entered <-chan struct{}, ticket ident.TicketID) {
	f.t.Helper()
	f.timeOut(entered, ticket)
	f.mgr.WaitStarts()
}

// timeOut is timesOut without waiting for the start to settle, for a
// failure that may start the ticket again at once.
func (f *fixture) timeOut(entered <-chan struct{}, ticket ident.TicketID) {
	f.t.Helper()
	select {
	case <-entered:
	case <-f.ctx().Done():
		require.FailNow(f.t, "no start of ticket "+string(ticket)+" began")
	}
	f.clock.Advance(agents.DefaultStartTimeout)
	f.await(agents.EventSpawnFailed, func(e *state.Event) bool { return e.Ticket == ticket })
}

// waitsOut checks no start of ticket begins before its wait is over,
// across a pass of the scheduler.
func (f *fixture) waitsOut(entered <-chan struct{}, ticket ident.TicketID) {
	f.t.Helper()
	require.NoError(f.t, f.mgr.SchedulerPass(f.ctx()))
	// A start the pass began holds its place from then on.
	require.False(f.t, f.mgr.IsStarting(ticket), "started again before its wait was over")
	assert.Empty(f.t, entered)
	assert.Empty(f.t, f.ticket(ticket).ClaimedBy, "its claim let go for another host")
}

func (f *fixture) startTimeouts(ticket ident.TicketID) *state.StartTimeout {
	f.t.Helper()
	all, err := f.state.StartTimeouts.All(context.Background())
	require.NoError(f.t, err)
	return all[ticket]
}

func TestAStartThatTimesOutIsTriedAgainThenParked(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	entered := f.timingOut(agents.MaxStartTimeouts)
	tk := f.file("t", nil)
	for try := 1; try < agents.MaxStartTimeouts; try++ {
		f.timesOut(entered, tk.ID)
		now := f.ticket(tk.ID)
		assert.Equal(t, tickets.StatusPreparing, now.Status, "try %d: not parked", try)
		st := f.startTimeouts(tk.ID)
		require.NotNil(t, st, "try %d: counted", try)
		assert.Equal(t, try, st.Tries)
		assert.Equal(t, f.clock.Now().Add(agents.StartRetryFirst<<(try-1)), st.RetryAt, "try %d: the wait grows", try)
		f.waitsOut(entered, tk.ID)
		if try == 1 {
			f.restartWith(nil)
			f.waitsOut(entered, tk.ID)
		}
		f.clock.Advance(agents.StartRetryFirst << (try - 1))
	}
	f.timesOut(entered, tk.ID)
	told := f.await(agents.EventMisconfigure, func(e *state.Event) bool { return e.Ticket == tk.ID })
	assert.Contains(t, string(told.Payload), "ran out of time 3 times in a row")
	assert.Equal(t, tickets.StatusMisconfigured, f.ticket(tk.ID).Status)
	assert.Equal(t, 1, f.count(ofType("", agents.EventMisconfigure)))

	f.setStatus(tk.ID, tickets.StatusPreparing)
	f.mgr.Kick()
	f.await(agents.EventSpawned, func(e *state.Event) bool { return e.Ticket == tk.ID })
	f.user(f.session())
	f.mgr.WaitStarts()
	assert.Nil(t, f.startTimeouts(tk.ID))
}

func TestAStartThatSucceedsAfterATimeoutCountsAfresh(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	entered := f.timingOut(1)
	tk := f.file("t", nil)
	f.timesOut(entered, tk.ID)
	require.NotNil(t, f.startTimeouts(tk.ID))
	f.clock.Advance(agents.StartRetryFirst)
	f.await(agents.EventSpawned, func(e *state.Event) bool { return e.Ticket == tk.ID })
	f.user(f.session())
	f.mgr.WaitStarts()
	assert.Nil(t, f.startTimeouts(tk.ID))
}

func TestAStartThatFailsForARealReasonIsParkedAtOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	f.hooks.set(func(h *harnessHooks) {
		h.start = func(context.Context, *harness.Workspace, *harness.ConversationRef) error {
			return errors.New("no such binary")
		}
	})
	tk := f.file("t", nil)
	f.await(agents.EventMisconfigure, func(e *state.Event) bool { return e.Ticket == tk.ID })
	assert.Equal(t, tickets.StatusMisconfigured, f.ticket(tk.ID).Status)
	assert.Nil(t, f.startTimeouts(tk.ID), "not counted as a timeout")
}

func TestATicketTheUserChangesAfterATimeoutCountsAfresh(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	entered := f.timingOut(agents.MaxStartTimeouts)
	tk := f.file("t", nil)
	for try := 1; try < agents.MaxStartTimeouts; try++ {
		if try > 1 {
			f.clock.Advance(f.startTimeouts(tk.ID).RetryAt.Sub(f.clock.Now()))
		}
		f.timesOut(entered, tk.ID)
	}
	// Requeued by the user, between starts, with the tries nearly used up.
	// The requeue ends the wait as well as the count, but its end is run
	// too, in case the start comes only once the wait is over.
	wait := f.startTimeouts(tk.ID).RetryAt.Sub(f.clock.Now())
	f.setStatus(tk.ID, tickets.StatusOpen)
	f.clock.Advance(wait)
	f.timesOut(entered, tk.ID)
	assert.Equal(t, tickets.StatusOpen, f.ticket(tk.ID).Status, "not parked")
	st := f.startTimeouts(tk.ID)
	require.NotNil(t, st)
	assert.Equal(t, 1, st.Tries)
}

// A park the ticket server can't take keeps the count: the start after
// the outage is still the last try, not the first of a fresh run.
func TestATimedOutStartThatCantBeParkedKeepsItsCount(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	entered := f.timingOut(agents.MaxStartTimeouts + 1)
	tk := f.file("t", nil)
	for try := 1; try < agents.MaxStartTimeouts; try++ {
		f.timesOut(entered, tk.ID)
		f.clock.Advance(f.startTimeouts(tk.ID).RetryAt.Sub(f.clock.Now()))
	}
	// Its claim kept through the outage, the next start may come at once.
	failed, heal := f.racing.updatesAway(tk.ID)
	f.timeOut(entered, tk.ID)
	<-failed
	assert.Equal(t, tickets.StatusPreparing, f.ticket(tk.ID).Status, "not parked in the outage")
	heal()
	f.timesOut(entered, tk.ID)
	f.await(agents.EventMisconfigure, func(e *state.Event) bool { return e.Ticket == tk.ID })
	assert.Equal(t, tickets.StatusMisconfigured, f.ticket(tk.ID).Status)
}
