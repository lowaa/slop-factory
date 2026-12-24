package agents

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/teamflow"
	"github.com/lowaa/slop-factory/slop-bot/internal/worktree"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// These take a decision made of several conditions and vary one at a time,
// so each is shown to count on its own. The outer tests mostly meet them all
// at once.

// knownTickets is a ticketing system with these tickets, counting claims.
type knownTickets struct {
	tickets.TicketingSystem
	byID      map[ident.TicketID]*tickets.Ticket
	failGet   map[ident.TicketID]error
	workflows map[ident.TicketID]*tickets.Workflow
	claims    int
}

func (k *knownTickets) Get(ctx context.Context, id ident.TicketID) (*tickets.Ticket, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := k.failGet[id]; err != nil {
		return nil, err
	}
	if t, ok := k.byID[id]; ok {
		return t, nil
	}
	return nil, tickets.ErrNotFound
}

func (k *knownTickets) Claim(context.Context, ident.Principal, ident.TicketID, *tickets.Machine) (*tickets.Ticket, error) {
	k.claims++
	return nil, tickets.ErrClaimed
}

func (k *knownTickets) GetWorkflow(_ context.Context, id ident.TicketID) (*tickets.Workflow, error) {
	if wf, ok := k.workflows[id]; ok {
		cp := *wf
		return &cp, nil
	}
	return nil, tickets.ErrNotFound
}

func withTickets(m *Manager, ts ...*tickets.Ticket) *knownTickets {
	k := &knownTickets{byID: map[ident.TicketID]*tickets.Ticket{}, workflows: map[ident.TicketID]*tickets.Workflow{}}
	for _, t := range ts {
		k.byID[t.ID] = t
	}
	m.opts.Tickets = k
	m.wire()
	return k
}

// published puts st in place of what a's running machine published, once it
// has: its first status comes as its actor starts.
func published(t *testing.T, a *agent, st agentfsm.Status) {
	t.Helper()
	a.handled(t.Context())
	a.status.Store(&st)
}

func workflowRow(t *testing.T, m *Manager, w *tickets.Workflow) {
	t.Helper()
	m.cfg().Workflow.Enabled = true
	k, ok := m.opts.Tickets.(*knownTickets)
	if !ok {
		k = &knownTickets{byID: map[ident.TicketID]*tickets.Ticket{}, workflows: map[ident.TicketID]*tickets.Workflow{}}
		fillWorkflowFromTickets(k, m.opts.Tickets)
		m.opts.Tickets = k
		m.wire()
	}
	if k.workflows == nil {
		k.workflows = map[ident.TicketID]*tickets.Workflow{}
	}
	if w.Ctx.Kind == "" {
		w.Ctx.Kind = tickets.WorkflowTask
	}
	cp := *w
	k.workflows[w.Ticket] = &cp
}

// fillWorkflowFromTickets keeps a ticket a test put in knownTickets ahead of
// wiring the workflow onto it.
func fillWorkflowFromTickets(k *knownTickets, ts tickets.TicketingSystem) {
	if prev, ok := ts.(*knownTickets); ok {
		for id, tk := range prev.byID {
			k.byID[id] = tk
		}
		for id, wf := range prev.workflows {
			k.workflows[id] = wf
		}
	}
}

func workflowOf(t *testing.T, m *Manager, w *tickets.Workflow) {
	t.Helper()
	workflowRow(t, m, w)
}

func wfKind(k string) tickets.WorkflowKind {
	if k == "epic" {
		return tickets.WorkflowEpic
	}
	return tickets.WorkflowTask
}

func TestWhatAnAgentIsDoingForADrain(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		st   agentfsm.Status
		want Doing
	}{
		"ended":                {agentfsm.Status{Ended: true}, DoingEnd},
		"ending":               {agentfsm.Status{Ending: true}, DoingEnd},
		"finishing":            {agentfsm.Status{Finishing: true}, DoingEnd},
		"attached":             {agentfsm.Status{Held: true}, DoingAttached},
		"in a turn":            {agentfsm.Status{Turning: true}, DoingTurn},
		"a person in it":       {agentfsm.Status{RefusedAt: t0Park}, DoingPersonIn},
		"resuming":             {agentfsm.Status{Resuming: true}, DoingStart},
		"starting":             {agentfsm.Status{State: state.StateStarting}, DoingStart},
		"idle, so it can park": {agentfsm.Status{State: state.StateIdle}, DoingPause},
	} {
		assert.Equal(t, tc.want, doing(&tc.st), name)
	}
}

func TestOnlyTheRunningConversationIsCurrent(t *testing.T) {
	t.Parallel()
	a := idleAgent("a1", t0Park)
	a.session().gen = 1
	_, ok := a.currentSession(1)
	assert.True(t, ok)
	_, ok = a.currentSession(2)
	assert.False(t, ok, "another conversation's")
	a.setSession(nil)
	_, ok = a.currentSession(1)
	assert.False(t, ok, "none runs")
}

func TestAnEventForAClosedAgentSaysItIsntRunning(t *testing.T) {
	t.Parallel()
	a, _ := runningAgent(t)
	require.NoError(t, a.actor.Close(t.Context()))
	assert.ErrorIs(t, a.fire(t.Context(), agentfsm.Tell{When: a.now()}), ErrNoLiveAgent)
}

func TestStoppingAConversationThatIsGoneDoesNothing(t *testing.T) {
	t.Parallel()
	a := idleAgent("a1", t0Park)
	conv := newStopConv(false)
	s := &session{conv: conv, exited: make(chan struct{})}
	close(s.exited)
	a.setSession(s)
	a.stopConv(nil, agentfsm.StopConv{}) // no work: it starts none
	a.setSession(nil)
	a.stopConv(nil, agentfsm.StopConv{})
	assert.Empty(t, conv.stops)
}

func TestAnAutomaticMoveIsDueOnlyOnceAHoldHasLasted(t *testing.T) {
	t.Parallel()
	a, clk := runningAgent(t)
	m := a.mgr()
	m.cfg().Agents.AutoMove = config.AutoMove{After: config.Duration(time.Hour), To: []string{"codex"}}
	assert.False(t, m.moveDue("claude-code"), "not held")
	m.reportLimit(t.Context(), "claude-code", &harness.Limit{Window: "week", UsedPercent: 100, ResetsAt: clk.Now().Add(9 * time.Hour)})
	assert.False(t, m.moveDue("claude-code"), "held for less than agents.auto_move.after")
	clk.Advance(time.Hour)
	assert.True(t, m.moveDue("claude-code"))
}

func TestAnAutomaticMoveIsRefusedUnlessItsAgentIsIdleAndDue(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		automatic ident.AgentID
		turning   bool
		held      bool
		reached   bool
	}{
		"due":             {automatic: "a1", held: true, reached: true},
		"another agent":   {automatic: "a2", held: true},
		"in a turn":       {automatic: "a1", held: true, turning: true},
		"no longer held":  {automatic: "a1"},
		"asked by a user": {reached: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, clk := runningAgent(t)
			m := a.mgr()
			m.cfg().Agents.AutoMove = config.AutoMove{To: []string{"codex"}}
			// A finished ticket stops the move at the check after this one.
			withTickets(m, &tickets.Ticket{ID: a.ticket, Status: tickets.StatusDone})
			m.slots.do(func(p *pool) { track(p, a) })
			if tc.held {
				m.reportLimit(t.Context(), "claude-code", &harness.Limit{Window: "week", UsedPercent: 100, ResetsAt: clk.Now().Add(time.Hour)})
			}
			published(t, a, agentfsm.Status{State: state.StateIdle, Turning: tc.turning})

			_, err := m.move(t.Context(), &MoveRequest{Ticket: a.ticket}, tc.automatic)
			require.ErrorIs(t, err, ErrNotMovable)
			if tc.reached {
				assert.ErrorContains(t, err, "is ending or moving")
			} else {
				assert.NotContains(t, err.Error(), "is ending or moving")
			}
		})
	}
}

func TestAnAgentOnItsWayOutOrHeldCannotBeMoved(t *testing.T) {
	t.Parallel()
	a, _ := runningAgent(t)
	m := a.mgr()
	require.NoError(t, m.movable(t.Context(), a))
	for name, st := range map[string]agentfsm.Status{
		"held":      {Held: true},
		"attaching": {Attaching: true},
		"finishing": {Finishing: true},
		"ending":    {Ending: true},
		"ended":     {Ended: true},
		"resuming":  {Resuming: true},
	} {
		published(t, a, st)
		err := m.movable(t.Context(), a)
		assert.ErrorIs(t, err, ErrNotMovable, name)
		if st.Finishing || st.Ending || st.Ended {
			assert.ErrorIs(t, err, ErrAgentFinishing, name)
		} else {
			assert.NotErrorIs(t, err, ErrAgentFinishing, name)
		}
	}
}

func TestAnAutomaticMoveOfAnAgentThatHasGoneIsSkipped(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 1)
	assert.NotPanics(t, func() { m.autoMoveOne(t.Context(), &state.Agent{ID: "gone"}, &config.AutoMove{}) })
}

func TestBackgroundWorkThatIsWantedNowIsNotParked(t *testing.T) {
	t.Parallel()
	for name, set := range map[string]func(p *pool, a *agent){
		"a CLI streams from it":         func(p *pool, a *agent) { p.streams[a.id] = 1 },
		"its start is in flight":        func(p *pool, a *agent) { p.starting[a.ticket] = &startPlace{pool: a.pool} },
		"it isn't queued, slots or not": func(*pool, *agent) {},
		"its ticket isn't a background": func(p *pool, a *agent) { p.m.background.note(&tickets.Ticket{ID: a.ticket}) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := bareManager(t, 2) // MaxActive 0: no slot is free
			a := idleAgent("a1", t0Park)
			m.background.note(&tickets.Ticket{ID: a.ticket, Background: true})
			m.slots.do(func(p *pool) {
				track(p, a)
				set(p, a)
				if p.streams[a.id] > 0 || p.starting[a.ticket] != nil {
					p.queue = []slotWait{{agent: a.id, ticket: a.ticket, pool: a.pool}}
				}
			})
			m.parkBackground()
			m.slots.do(func(p *pool) { assert.Empty(t, p.intents) })
		})
	}
}

func TestOnlyATurnThatCanBeSteeredIsAskedToYield(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 2)
	none, cannot := idleAgent("a1", t0Park), idleAgent("a2", t0Park)
	none.setSession(nil)
	// Neither has an actor: posting to one panics.
	assert.NotPanics(t, func() { m.requestYields([]*agent{none, cannot}, 2) })
}

func TestAFileIsReadOnlyFromTheUserToItsOwnTicketsAgent(t *testing.T) {
	t.Parallel()
	x := newDelivering(t, nil)
	mine := state.Message{ID: 1, From: state.UserParty, To: state.AgentParty(x.r.id), Files: &state.MessageFiles{Ticket: x.r.ticket}}
	got, err := x.d.prepareFiles(t.Context(), x.r, x.r.session(), []state.Message{mine})
	require.NoError(t, err)
	assert.Len(t, got, 1)

	fromAgent, toAnother, otherTicket := mine, mine, mine
	fromAgent.From = state.AgentParty("a2")
	toAnother.To = state.AgentParty("a2")
	otherTicket.Files = &state.MessageFiles{Ticket: "2"}
	for name, msg := range map[string]state.Message{"from an agent": fromAgent, "to another agent": toAnother, "another ticket's": otherTicket} {
		_, err := x.d.prepareFiles(t.Context(), x.r, x.r.session(), []state.Message{msg})
		assert.ErrorIs(t, err, ErrNotYourTicket, name)
	}
}

// failingTicket is a ticketing system whose reads fail.
type failingTicket struct {
	tickets.TicketingSystem
	err error
}

func (f failingTicket) Get(context.Context, ident.TicketID) (*tickets.Ticket, error) {
	return nil, f.err
}

// A ticket that is gone settles the turn on the rest. One out of reach does
// too, but only when something else already says what the agent waits for.
func TestATurnSettlesWithoutItsTicketWhenTheRestIsEnough(t *testing.T) {
	t.Parallel()
	other := errors.New("tickets.db: disk I/O error")
	for name, tc := range map[string]struct {
		ticketErr     error
		asks, pending bool
		want          error
	}{
		"gone":                         {ticketErr: tickets.ErrNotFound},
		"out of reach":                 {ticketErr: tickets.ErrUnreachable, want: tickets.ErrUnreachable},
		"out of reach, with a message": {ticketErr: tickets.ErrUnreachable, pending: true},
		"out of reach, with an ask":    {ticketErr: tickets.ErrUnreachable, asks: true},
		"broken":                       {ticketErr: other, asks: true, want: other},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := idleAgent("a1", t0Park)
			a.runBy(bareManager(t, 1))
			given := &givenMessages{}
			if tc.asks {
				given.asks = []*state.Ask{{}}
			}
			if tc.pending {
				given.pending = []state.Message{{}}
			}
			a.deps.stores = &agentStores{messages: given, tickets: failingTicket{err: tc.ticketErr}}
			_, err := a.readSettleFacts(t.Context(), agentfsm.LoadSettleFacts{})
			assert.ErrorIs(t, err, tc.want)
		})
	}
}

func TestOnlyADrainingHostIsMarkedDrained(t *testing.T) {
	t.Parallel()
	a := storedAgent(t)
	m := a.mgr()
	m.drainHost(t.Context())
	assert.Nil(t, m.host, "in service")

	drained := t0Park.Add(-time.Hour)
	for name, tc := range map[string]struct{ h, want state.HostService }{
		"cordoned":        {h: state.HostService{State: state.HostCordoned}, want: state.HostService{State: state.HostCordoned}},
		"drained already": {h: state.HostService{State: state.HostDraining, DrainedAt: drained}, want: state.HostService{State: state.HostDraining, DrainedAt: drained}},
		"nothing is left": {h: state.HostService{State: state.HostDraining}, want: state.HostService{State: state.HostDraining, DrainedAt: t0Park}},
	} {
		m.host = &tc.h
		m.slots.setHost(&tc.h)
		m.drainHost(t.Context())
		assert.Equal(t, tc.want, *m.host, name)
	}
}

func TestOnlyARunningDrainPausesAgents(t *testing.T) {
	t.Parallel()
	for name, set := range map[string]func(p *pool){
		"cordoned":            func(p *pool) { p.host.State = state.HostCordoned },
		"the daemon is going": func(p *pool) { p.host.State, p.stop = state.HostDraining, stopping },
	} {
		m := bareManager(t, 1)
		a := idleAgent("a1", t0Park)
		a.runBy(m)
		a.status.Store(&agentfsm.Status{State: state.StateIdle, Pausable: true})
		m.slots.do(func(p *pool) {
			track(p, a)
			set(p)
		})
		assert.Zero(t, m.slots.pauseAgents(), name)
		m.slots.do(func(p *pool) { assert.Empty(t, p.intents, name) })
	}
}

// A drain looks again at the earliest moment any of its agents may be
// stopped: its deadline, or a while after a person last refused.
func TestADrainLooksAgainWhenTheFirstAgentMayBeStopped(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 20)
	now := time.Now()
	deadline := now.Add(time.Hour)
	m.slots.do(func(p *pool) {
		p.host = state.HostService{State: state.HostDraining, Deadline: deadline}
		for i := range 9 {
			a := idleAgent(ident.AgentID(fmt.Sprintf("later-%d", i)), t0Park)
			a.runBy(m)
			a.status.Store(&agentfsm.Status{Cuttable: true, RefusedAt: deadline.Add(time.Duration(i+1) * time.Minute)})
			track(p, a)
		}
		// Refused so long ago that only the deadline counts.
		first := idleAgent("first", t0Park)
		first.runBy(m)
		first.status.Store(&agentfsm.Status{Cuttable: true, RefusedAt: now.Add(-24 * time.Hour)})
		never := idleAgent("never", t0Park)
		never.runBy(m)
		track(p, first, never)
	})
	// Agents are looked at in map order: often enough that a wrong choice
	// can't pass by luck.
	for range 8 {
		assert.Equal(t, deadline, m.slots.pauseAgents())
	}
}

// A report at the limit that says less than one before it keeps the reset
// already learned; any other report replaces it.
func TestALimitKeepsAnEarlierReportsResetOnlyWhenItSaysLess(t *testing.T) {
	t.Parallel()
	const soon, late = time.Hour, 5 * time.Hour
	for name, tc := range map[string]struct {
		window string
		used   float64
		resets time.Duration
		want   time.Duration
	}{
		"at the limit, no reset given":       {window: "week", used: 100, want: late},
		"under the limit, no reset given":    {window: "week", used: 50},
		"a turn's rejection, sooner":         {window: "turn", used: 100, resets: soon, want: late},
		"a plan window's own, sooner":        {window: "week", used: 100, resets: soon, want: soon},
		"a turn's rejection, later":          {window: "turn", used: 100, resets: 2 * late, want: 2 * late},
		"under the limit, a sooner turn one": {window: "turn", used: 50, resets: soon, want: soon},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, clk := runningAgent(t)
			m := a.mgr()
			start := clk.Now()
			at := func(d time.Duration) time.Time {
				if d == 0 {
					return time.Time{}
				}
				return start.Add(d)
			}
			m.reportLimit(t.Context(), "pi", &harness.Limit{Window: tc.window, UsedPercent: 100, ResetsAt: at(late)})
			m.reportLimit(t.Context(), "pi", &harness.Limit{Window: tc.window, UsedPercent: tc.used, ResetsAt: at(tc.resets)})
			assert.Equal(t, at(tc.want), m.limits.latest[limitKey{"pi", tc.window}].ResetsAt)
		})
	}
}

func TestEachHoldIsToldOnce(t *testing.T) {
	t.Parallel()
	m := storedAgent(t).mgr()
	tk := &tickets.Ticket{ID: "1"}
	told := func() (events, notes int) {
		evs, err := m.opts.State.Events.ReadAfter(t.Context(), 0, 100)
		require.NoError(t, err)
		for _, e := range evs {
			if string(e.Type) == string(EventHeld) {
				events++
			}
		}
		msgs, err := m.opts.State.Messages.Pending(t.Context(), state.UserParty)
		require.NoError(t, err)
		return events, len(msgs)
	}
	first, second := &errHeld{harness: "pi", until: t0Park}, &errHeld{harness: "pi", until: t0Park.Add(time.Hour)}
	for i, step := range []struct {
		hold *errHeld
		want int
	}{{first, 1}, {first, 1}, {second, 2}, {second, 2}} {
		m.noteHeld(t.Context(), tk, step.hold)
		events, notes := told()
		assert.Equal(t, step.want, events, "step %d", i)
		assert.Equal(t, step.want, notes, "step %d", i)
	}
}

func TestAStallWithNoLeadToTellIsLeft(t *testing.T) {
	t.Parallel()
	m := storedAgent(t).mgr()
	withTickets(m, &tickets.Ticket{ID: "1"}, &tickets.Ticket{ID: "2", Parent: "1"})
	for name, ticket := range map[string]ident.TicketID{"unreadable": "9", "no parent": "1", "a parent outside the workflow": "2"} {
		assert.NotPanics(t, func() { require.NoError(t, m.notifyStall(t.Context(), "a2", ticket, "5m", "")) }, name)
	}
	msgs, err := m.opts.State.Messages.Pending(t.Context(), state.AgentParty("a1"))
	require.NoError(t, err)
	assert.Empty(t, msgs)
}

func TestOnlyTheEpicsLeadMayInterruptItsChildren(t *testing.T) {
	t.Parallel()
	lead := &tickets.Workflow{Ticket: "1", Stage: tickets.StageLeadWorking, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic}}
	task := &tickets.Workflow{Ticket: "1", Stage: tickets.StageLeadWorking, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}}
	child := &state.Agent{ID: "a2", Ticket: "2"}
	for name, tc := range map[string]struct {
		wf     *tickets.Workflow
		from   ident.Principal
		target *state.Agent
		want   bool
	}{
		"the lead":               {wf: lead, want: true},
		"no workflow":            {},
		"a task's agent":         {wf: task},
		"an agent that has gone": {wf: lead, from: ident.AgentPrincipal("ghost", "1")},
		"an agent of elsewhere":  {wf: lead, from: ident.AgentPrincipal("a1", "3")},
		"someone else's child":   {wf: lead, target: &state.Agent{ID: "a3", Ticket: "3"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := storedAgent(t)
			m := a.mgr()
			withTickets(m, &tickets.Ticket{ID: "1"}, &tickets.Ticket{ID: "2", Parent: "1"}, &tickets.Ticket{ID: "3", Parent: "4"})
			m.slots.do(func(p *pool) { track(p, a) })
			if tc.wf != nil {
				workflowOf(t, m, tc.wf)
			}
			from, target := tc.from, tc.target
			if from.Agent == "" {
				from = ident.AgentPrincipal(a.id, a.ticket)
			}
			if target == nil {
				target = child
			}
			assert.Equal(t, tc.want, m.leadMayInterrupt(t.Context(), from, target))
		})
	}
}

func TestARetryIsScheduledOnlyForWhatIsOwedAndOnce(t *testing.T) {
	t.Parallel()
	a := idleAgent("a1", t0Park)
	a.retryOwed(nil) // no work: it schedules nothing
	a.outbox.armed, a.outbox.ops = true, []*owed{{}}
	a.retryOwed(nil) // one is on its way
	assert.Zero(t, a.outbox.wait)
}

func TestAnAgentInUseIsNoParkVictim(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		set func(p *pool, a *agent)
		bg  bool
	}{
		"its start is in flight": {set: func(p *pool, a *agent) { p.starting[a.ticket] = &startPlace{pool: a.pool} }},
		"a CLI streams from it":  {set: func(p *pool, a *agent) { p.streams[a.id] = 1 }},
		"it is queued":           {set: func(p *pool, a *agent) { p.queue = []slotWait{{agent: a.id, ticket: a.ticket, pool: a.pool}} }},
		"queued background work, for more of it": {bg: true, set: func(p *pool, a *agent) {
			p.m.background.note(&tickets.Ticket{ID: a.ticket, Background: true})
			p.queue = []slotWait{{agent: a.id, ticket: a.ticket, pool: a.pool}}
		}},
	} {
		m := bareManager(t, 1)
		a := idleAgent("a1", t0Park)
		m.slots.do(func(p *pool) {
			track(p, a)
			tc.set(p, a)
			assert.Nil(t, p.victim("", tc.bg), name)
		})
	}
}

func TestAParkedAgentIsServedOnlyOnItsTurn(t *testing.T) {
	t.Parallel()
	for name, set := range map[string]func(p *pool, a *agent){
		"it has gone":          func(p *pool, a *agent) { delete(p.live, a.id) },
		"it is still stopping": func(_ *pool, a *agent) { a.status.Store(&agentfsm.Status{Parking: true}) },
		"another is ahead": func(p *pool, a *agent) {
			p.queue = append([]slotWait{{agent: "a0", ticket: "0", pool: a.pool}}, p.queue...)
		},
		"no slot is free":        func(p *pool, _ *agent) { p.starting["0"] = &startPlace{pool: state.PoolNormal} },
		"the host is draining":   func(p *pool, _ *agent) { p.host.State = state.HostDraining },
		"the daemon is stopping": func(p *pool, _ *agent) { p.stop = stopping },
	} {
		m := bareManager(t, 4)
		m.cfg().Concurrency.MaxActive = 1
		a := idleAgent("a1", t0Park)
		a.runBy(m)
		a.status.Store(&agentfsm.Status{State: state.StateIdle, Parked: true})
		m.slots.do(func(p *pool) {
			track(p, a)
			p.queue = []slotWait{{agent: a.id, ticket: a.ticket, pool: a.pool}}
			set(p, a)
			p.unparkWhenServed(a.id)
			assert.NotContains(t, p.starting, a.ticket, name)
		})
	}
}

func TestSyncingAParkedAgentThatHasGoneDoesNothing(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 1)
	assert.NotPanics(t, func() { m.syncParked(t.Context(), &state.Agent{ID: "gone"}, &tickets.Ticket{ID: "1"}) })
}

// A stop leaves a dead agent to the next start, whether or not a start is
// still settling.
func TestAStoppingDaemonQueuesNoRecovery(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 1)
	a := idleAgent("a1", t0Park)
	m.slots.do(func(p *pool) { p.stop = stopping })
	m.slots.goRecover(a)
	m.slots.do(func(p *pool) { assert.Empty(t, p.recoverAfter) })
}

func TestAMessageDuringTheDaemonsStopKeepsAQueuePlace(t *testing.T) {
	t.Parallel()
	m := storedAgent(t).mgr()
	m.cfg().Concurrency.MaxActive = 1
	m.queue = m.opts.State.Queue
	a := idleAgent("a1", t0Park)
	a.status.Store(&agentfsm.Status{State: state.StateIdle, Stopping: true})
	took, _ := m.slots.takeSlot(a)
	assert.False(t, took)
	assert.Empty(t, m.slots.waiting(), "only it is stopping")

	a.status.Store(&agentfsm.Status{State: state.StateIdle})
	m.slots.do(func(p *pool) { p.stop = stopping })
	took, _ = m.slots.takeSlot(a)
	assert.False(t, took)
	m.slots.do(func(p *pool) { assert.Equal(t, 0, p.queuedAt(a.id), "for the next start") })
}

func TestTheLoopGuardIsToldOfOncePerWindow(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 1)
	assert.True(t, m.slots.toldOfGuard("a-b", t0Park, time.Hour))
	assert.False(t, m.slots.toldOfGuard("a-b", t0Park.Add(time.Minute), time.Hour))
	assert.True(t, m.slots.toldOfGuard("a-b", t0Park.Add(time.Hour), time.Hour))
}

func TestAnotherTicketsStartHoldsItsSlot(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 4)
	m.cfg().Concurrency.MaxActive = 1
	m.slots.do(func(p *pool) {
		p.starting["1"] = &startPlace{pool: state.PoolNormal}
		assert.False(t, p.slotFree(state.PoolNormal, "", ""))
		assert.False(t, p.slotFree(state.PoolNormal, "", "2"))
		assert.True(t, p.slotFree(state.PoolNormal, "", "1"), "its own doesn't count against it")
	})
}

func TestNewWorkCouldStartOnlyInAPoolWithRoom(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 9)
	m.cfg().Concurrency.MaxActive, m.cfg().Concurrency.Urgent.MaxActive = 1, 1
	assert.True(t, m.couldStartNew())
	m.slots.do(func(p *pool) { p.starting["1"] = &startPlace{pool: state.PoolNormal} })
	assert.True(t, m.couldStartNew(), "the urgent pool has room")
	m.slots.do(func(p *pool) { p.starting["2"] = &startPlace{pool: state.PoolUrgent} })
	assert.False(t, m.couldStartNew())
}

// A lead's epic is submitted in place, so nothing about moving it matters.
// Every other hand-off moves the agent, which has to be movable.
func TestOnlyALeadsSubmitSkipsTheMoveChecks(t *testing.T) {
	t.Parallel()
	lead := &tickets.Workflow{Ticket: "T-1", Stage: tickets.StageLeadWorking, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic}}
	task := &tickets.Workflow{Ticket: "T-1", Stage: tickets.StageLeadWorking, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}}
	dev := &tickets.Workflow{Ticket: "T-1", Stage: tickets.StageDevWorking, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}}
	for name, tc := range map[string]struct {
		action string
		wf     *tickets.Workflow
	}{
		"a task's submit":          {"submit", task},
		"an epic's by another":     {"submit", dev},
		"a lead's other decisions": {"approve", lead},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, _ := runningAgent(t)
			m := a.mgr()
			withTickets(m, &tickets.Ticket{ID: a.ticket, Status: tickets.StatusInProgress})
			workflowOf(t, m, tc.wf)
			m.slots.do(func(p *pool) { track(p, a) })
			published(t, a, agentfsm.Status{State: state.StateWorking, Finishing: true})
			err := m.Review(t.Context(), ident.AgentPrincipal(a.id, a.ticket), tc.action, "", "")
			assert.ErrorIs(t, err, ErrNotMovable)
		})
	}
}

func TestACommentSayingMergeOnATicketWithNoAgentIsHarmless(t *testing.T) {
	t.Parallel()
	m := storedAgent(t).mgr()
	withTickets(m, &tickets.Ticket{ID: "2"})
	assert.NotPanics(t, func() { m.NoticeComment(t.Context(), ident.UserPrincipal(), "2", "merge") })
	granted, err := m.opts.State.MergeGrants.Granted(t.Context(), "2")
	require.NoError(t, err)
	assert.False(t, granted)
}

func TestAReviewTheForgeDoesntHaveIsntOver(t *testing.T) {
	t.Parallel()
	m := storedAgent(t).mgr()
	m.opts.Reviews = &fakeReviews{}
	over, err := m.checkReview(t.Context(), &state.ReviewWatch{Ticket: "1", URL: openPR})
	require.NoError(t, err)
	assert.False(t, over)
}

// handledUpTo is a ticket server, recording what it is told is handled.
type handledUpTo struct {
	tickets.TicketingSystem
	told []tickets.Cursor
}

func (h *handledUpTo) Handled(_ context.Context, upTo tickets.Cursor) error {
	h.told = append(h.told, upTo)
	return nil
}

func TestTheFeedIsAcknowledgedOnceItsCursorIsSaved(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 1)
	srv := &handledUpTo{}
	m.opts.Tickets = srv
	for name, s := range map[string]*syncState{
		"nothing read":  {},
		"not saved yet": {cursor: "5", unsaved: true, acked: "4"},
		"told already":  {cursor: "5", acked: "5"},
	} {
		m.ackFeed(t.Context(), s)
		assert.Empty(t, srv.told, name)
	}
	s := &syncState{cursor: "5", acked: "4"}
	m.ackFeed(t.Context(), s)
	assert.Equal(t, []tickets.Cursor{"5"}, srv.told)
	assert.Equal(t, tickets.Cursor("5"), s.acked)

	m.opts.Tickets = &knownTickets{} // no server to tell
	assert.NotPanics(t, func() { m.ackFeed(t.Context(), &syncState{cursor: "6"}) })
}

func TestOnlyANonWorkflowOpenTicketStartsItsOwnWork(t *testing.T) {
	t.Parallel()
	working := &tickets.Workflow{Ticket: "1", Stage: tickets.StageDevWorking, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}}
	blocker := []tickets.TicketRef{{ID: "9"}}
	for name, tc := range map[string]struct {
		t    tickets.Ticket
		wf   *tickets.Workflow
		off  bool
		want bool
	}{
		"open":                          {t: tickets.Ticket{Status: tickets.StatusOpen}, want: true},
		"open, blocked":                 {t: tickets.Ticket{Status: tickets.StatusOpen, BlockedBy: blocker}},
		"preparing, its role working":   {t: tickets.Ticket{Status: tickets.StatusPreparing}, wf: working},
		"preparing, workflow off":       {t: tickets.Ticket{Status: tickets.StatusPreparing}, wf: working, off: true},
		"preparing, outside workflow":   {t: tickets.Ticket{Status: tickets.StatusPreparing}},
		"in progress, its role working": {t: tickets.Ticket{Status: tickets.StatusInProgress}, wf: working},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := storedAgent(t).mgr()
			if tc.wf != nil {
				workflowOf(t, m, tc.wf)
			}
			m.cfg().Workflow.Enabled = !tc.off
			tc.t.ID = "1"
			assert.Equal(t, tc.want, m.ticketStartedWork(t.Context(), nil, &tc.t))
		})
	}
}

func TestAnAgentOnItsWayOutIsLeftToItself(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 1)
	a := idleAgent("a1", t0Park)
	assert.False(t, m.leftToItself(a.id), "unknown")
	m.slots.do(func(p *pool) { track(p, a) })
	assert.False(t, m.leftToItself(a.id))
	for _, st := range []agentfsm.Status{{Finishing: true}, {Ending: true}} {
		a.status.Store(&st)
		assert.True(t, m.leftToItself(a.id), "%+v", st)
	}
}

func TestATicketWithALiveAgentWantsNoOther(t *testing.T) {
	t.Parallel()
	a := storedAgent(t)
	m := a.mgr()
	assert.False(t, m.wantsAgent(t.Context(), nil, &tickets.Ticket{ID: a.ticket, Status: tickets.StatusOpen}))
	assert.True(t, m.wantsAgent(t.Context(), nil, &tickets.Ticket{ID: "2", Status: tickets.StatusOpen}))
	require.NoError(t, m.opts.State.Close())
	assert.False(t, m.wantsAgent(t.Context(), nil, &tickets.Ticket{ID: "2", Status: tickets.StatusOpen}), "it can't be told")
}

// Blockers refuse a move to in_progress, so a role whose start makes that
// move doesn't start while the ticket is blocked.
func TestABlockedTicketDoesntStartARoleThatWouldMoveItToInProgress(t *testing.T) {
	t.Parallel()
	blocker := []tickets.TicketRef{{ID: "9"}}
	for name, tc := range map[string]struct {
		kind, stage string
		status      tickets.Status
		blocked     []tickets.TicketRef
		off         bool
		want        bool
	}{
		"a task":                     {kind: "task", stage: "dev_ready", status: tickets.StatusPreparing, blocked: blocker, want: true},
		"an epic":                    {kind: "epic", stage: "lead_intake", status: tickets.StatusPreparing, blocked: blocker, want: true},
		"an open task":               {kind: "task", stage: "dev_ready", status: tickets.StatusOpen, blocked: blocker, want: true},
		"a row still to be filed":    {status: tickets.StatusPreparing, blocked: blocker, want: true},
		"no row, workflow off":       {status: tickets.StatusPreparing, blocked: blocker, off: true},
		"unblocked":                  {kind: "task", stage: "dev_ready", status: tickets.StatusPreparing},
		"already in progress":        {kind: "task", stage: "changes_requested", status: tickets.StatusInProgress, blocked: blocker},
		"moved in discussion":        {kind: "task", stage: "dev_ready", status: tickets.StatusDiscussion, blocked: blocker},
		"no row, in discussion":      {status: tickets.StatusDiscussion, blocked: blocker},
		"a review hand-off":          {kind: "task", stage: "in_review", status: tickets.StatusOpen, blocked: blocker},
		"an epic waiting on a human": {kind: "epic", stage: "in_review", status: tickets.StatusOpen, blocked: blocker},
		"a row, workflow off":        {kind: "task", stage: "dev_ready", status: tickets.StatusPreparing, blocked: blocker, off: true, want: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := storedAgent(t).mgr()
			row := &tickets.Workflow{Ticket: "1", Stage: tickets.Stage(tc.stage), Ctx: tickets.WorkflowCtx{Kind: wfKind(tc.kind)}}
			if tc.kind == "" {
				// Another ticket's, so the workflow is wired and 1 has none.
				row = &tickets.Workflow{Ticket: "8", Stage: tickets.StageDevReady}
			}
			workflowOf(t, m, row)
			m.cfg().Workflow.Enabled = !tc.off
			// The pass's snapshot, as the scheduler hands it down.
			rows := &teamflow.Rows{}
			rows.Put(row)
			assert.Equal(t, tc.want, m.blockedStart(t.Context(), rows, &tickets.Ticket{ID: "1", Status: tc.status, BlockedBy: tc.blocked}))
		})
	}
}

func TestAReviewStageNeedsTheReviewRoleAndAStageOfIt(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		kind, stage string
		want        bool
	}{
		"submitted":         {"task", "in_review", true},
		"being reviewed":    {"task", "reviewing", true},
		"review, over":      {"task", "approved", false},
		"a dev stage":       {"task", "dev_working", false},
		"an epic in review": {"epic", "in_review", false},
		"outside of it":     {},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := storedAgent(t).mgr()
			if tc.stage != "" {
				workflowOf(t, m, &tickets.Workflow{Ticket: "1", Stage: tickets.Stage(tc.stage), Ctx: tickets.WorkflowCtx{Kind: wfKind(tc.kind)}})
			}
			assert.Equal(t, tc.want, m.reviewStage(t.Context(), nil, &tickets.Ticket{ID: "1"}))
		})
	}
}

func TestAutonomyIsTheConfigsUntilItIsSet(t *testing.T) {
	t.Parallel()
	m := storedAgent(t).mgr()
	m.cfg().Autonomy.Enabled = true
	assert.True(t, m.autonomy(t.Context()), "never set")
	require.NoError(t, m.opts.State.Settings.SetAutonomy(t.Context(), false))
	assert.False(t, m.autonomy(t.Context()))
}

func TestADiscussionIsRecordedOnlyWhileTheTicketIsInOne(t *testing.T) {
	t.Parallel()
	a := storedAgent(t)
	m := a.mgr()
	for _, tc := range []struct {
		status tickets.Status
		want   bool
	}{{tickets.StatusInProgress, false}, {tickets.StatusDiscussion, true}} {
		require.NoError(t, m.syncDiscussion(t.Context(), a.record(t), &tickets.Ticket{ID: a.ticket, Status: tc.status}))
		assert.Equal(t, tc.want, a.record(t).Discussing, tc.status)
	}
}

func TestAStartThatIsNoLongerWantedClaimsNothing(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		t    *tickets.Ticket
		pool state.Pool
		want int
	}{
		"wanted":            {t: &tickets.Ticket{ID: "2", Status: tickets.StatusOpen}, pool: state.PoolNormal, want: 1},
		"gone":              {pool: state.PoolNormal},
		"over":              {t: &tickets.Ticket{ID: "2", Status: tickets.StatusDone}, pool: state.PoolNormal},
		"of another pool":   {t: &tickets.Ticket{ID: "2", Status: tickets.StatusOpen}, pool: state.PoolUrgent},
		"now in background": {t: &tickets.Ticket{ID: "2", Status: tickets.StatusOpen, Background: true}, pool: state.PoolNormal},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := storedAgent(t).mgr()
			k := withTickets(m)
			if tc.t != nil {
				k.byID["2"] = tc.t
			}
			m.spawn(t.Context(), nil, &tickets.Ticket{ID: "2"}, tc.pool)
			assert.Equal(t, tc.want, k.claims)
		})
	}
}

// adopted is storedAgent's record taken on again, as a restart does: parked,
// with a message waiting if told is set.
func adopted(t *testing.T, told bool) *Manager {
	t.Helper()
	a := storedAgent(t)
	m := a.mgr()
	m.opts.Harnesses, m.queue = oneHarness{}, m.opts.State.Queue
	m.wire()
	if told {
		_, err := m.opts.State.Messages.Enqueue(t.Context(), &state.NewMessage{
			From: state.UserParty, To: state.AgentParty(a.id), Kind: state.KindTell, Body: "hello",
		})
		require.NoError(t, err)
	}
	_, err := m.opts.State.Agents.SetState(t.Context(), &state.Transition{Agent: a.id, To: state.StateIdle})
	require.NoError(t, err)
	m.adoptParked(t.Context(), a.record(t))
	r, ok := m.agentOf(a.id)
	require.True(t, ok)
	t.Cleanup(func() { _ = r.actor.Close(context.Background()) })
	r.handled(t.Context())
	assert.False(t, r.status.Load().LimitWait, "idle, not waiting out a limit")
	return m
}

func TestAParkedAgentIsQueuedAtARestartOnlyForAMessage(t *testing.T) {
	t.Parallel()
	assert.Empty(t, adopted(t, false).slots.waiting())
	assert.Equal(t, []ident.AgentID{"a1"}, adopted(t, true).slots.waiting())
}

// One whose message lost its queue place (a person was in its session) is
// queued as the host comes back; one nothing came for stays as it is.
func TestAnUncordonQueuesOnlyParkedAgentsWithAMessage(t *testing.T) {
	t.Parallel()
	for _, told := range []bool{false, true} {
		m := adopted(t, told)
		m.slots.dequeue("a1")
		_, err := m.Cordon(t.Context(), ident.UserPrincipal())
		require.NoError(t, err)
		_, err = m.Uncordon(t.Context(), ident.UserPrincipal())
		require.NoError(t, err)
		assert.Equal(t, told, len(m.slots.waiting()) == 1, "told %v", told)
	}
}

func TestAWorktreeFoundOnDiskIsAddedOnlyIfItIsntRecorded(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 1)
	m.cfg().WorkspaceDir = t.TempDir()
	m.cfg().Repos = []config.Repo{{Name: "app"}, {Name: "lib"}}
	withTickets(m, &tickets.Ticket{ID: "1", Repos: []string{"app", "lib", "not configured"}})
	for _, repo := range []string{"app", "lib"} {
		require.NoError(t, os.Mkdir(filepath.Join(m.cfg().WorkspaceDir, worktree.DirName("1", repo)), 0o700))
	}
	held, err := m.withUnrecorded(t.Context(), "1", []*heldWorktree{{wt: &worktree.Worktree{Ticket: "1", Repo: "app"}}})
	require.NoError(t, err)
	var repos []string
	for _, h := range held {
		repos = append(repos, h.wt.Repo)
	}
	assert.Equal(t, []string{"app", "lib"}, repos)
}
