package agents_test

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func background(nt *tickets.NewTicket) { nt.Background = true }

func TestBackgroundYieldsToNewAndQueuedWork(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSlot)
	first, _, p := f.startedAgent("in the slot", nil)
	f.do(first, fake.Command{Cmd: fake.CmdTurnStart})
	f.await(agents.EventSpawned, heldFor(p.Ticket))
	// A pass looking for urgent work sees the background ticket while
	// the normal slot is occupied. A feature arrives before the slot frees.
	listed, release := make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	defer resume()
	pause := sync.OnceFunc(func() { close(listed); <-release })
	f.racing.mu.Lock()
	f.racing.listed = func(ts []*tickets.Ticket) {
		for _, tk := range ts {
			if tk.Background {
				pause()
			}
		}
	}
	f.racing.mu.Unlock()
	f.file("older background", background)
	select {
	case <-listed:
	case <-f.ctx().Done():
		t.Fatal("scheduler never listed background work")
	}
	normal := f.file("feature", nil)
	f.ask(p)
	f.do(first, fake.Command{Cmd: fake.CmdTurnEnd})
	f.await(agents.EventState, toState(state.StateWaitingUser))
	require.True(t, f.mgr.Handled(f.ctx(), p.Agent))
	resume()
	assert.Equal(t, normal.ID, f.await(agents.EventSpawned, nil).Ticket)
}

func TestBackgroundParkedAtWeeklyCapAndResumedAfterReset(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSlot)
	s, _, p := f.startedAgent("paydown", background)
	f.turn(s, func() {
		f.do(s, fake.Command{Cmd: fake.CmdLimit, Window: "week", Weekly: true, Used: 80, ResetsAt: t0.Add(time.Minute).Unix()})
		assert.True(t, f.user(s).MidTurn)
		f.ask(p)
	})
	f.await(agents.EventParked, of(p.Agent))
	require.True(t, f.mgr.Limits()[0].BackgroundHeld)
	f.tell(p.Agent, "resume")
	_, _ = f.waitingAgent("feature", nil)
	assert.Equal(t, 1, f.pending(p.Agent))
	f.clock.Advance(time.Minute)
	resumed := f.session()
	assert.Equal(t, s.ID, resumed.ID)
	assert.Contains(t, f.user(resumed).Text, "resume")
	assert.False(t, f.mgr.Limits()[0].BackgroundHeld)
}

func TestBackgroundTurnYieldsBeforeItsNextMessage(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSlot)
	s, _, p := f.startedAgent("audit", background)
	f.do(s, fake.Command{Cmd: fake.CmdTurnStart})
	f.await(agents.EventState, toState(state.StateRefining))
	normal := f.file("feature", nil)
	yield := f.user(s)
	assert.True(t, yield.MidTurn)
	assert.Contains(t, yield.Text, "safe point")
	f.do(s, fake.Command{Cmd: fake.CmdTurnEnd})
	next := f.session()
	assert.Contains(t, f.user(next).Text, "feature")
	f.await(agents.EventParked, of(p.Agent))
	assert.True(t, f.mgr.IsParked(p.Agent))
	assert.Equal(t, normal.ID, f.agentFor(normal.ID).Ticket)
}

func TestBackgroundStartWaitsForResetWhileNormalStarts(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSlot)
	f.reportLimits(fake.Command{Cmd: fake.CmdLimit, Window: "week", Weekly: true, Used: 81, ResetsAt: t0.Add(time.Minute).Unix()})
	bg := f.file("audit", background)
	normal := f.file("feature", nil)
	require.Equal(t, normal.ID, f.await(agents.EventSpawned, nil).Ticket)
	s := f.session()
	f.user(s)
	a := f.agentFor(normal.ID)
	f.turn(s, func() { f.ask(ident.AgentPrincipal(a.ID, a.Ticket)) })
	f.await(agents.EventState, toState(state.StateWaitingUser))
	f.clock.Advance(time.Minute)
	assert.Equal(t, bg.ID, f.await(agents.EventSpawned, nil).Ticket)
}
