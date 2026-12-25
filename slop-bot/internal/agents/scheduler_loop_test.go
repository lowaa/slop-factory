package agents_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/fake"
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
