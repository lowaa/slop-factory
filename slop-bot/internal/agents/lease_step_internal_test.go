package agents

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/go-statechart/chartactor"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// A hand-back waiting for the conversation to catch up hasn't let the
// lease go yet: a wait that stalls, or is given up, leaves the attach as
// it was.
func TestAHandBackCatchesUpBeforeItLetsTheLeaseGo(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 4)
	m.opts.Logger = slog.New(slog.DiscardHandler)
	m.opts.Clock = clock.NewFake(t0Park)
	m.opts.State = openState(t, m.opts.Clock)
	m.opts.Tickets = noTickets{}
	m.wire()
	ctx := context.Background()
	_, err := m.opts.State.Agents.Create(ctx, &state.NewAgent{
		ID: "a1", Ticket: "T-1", Harness: "claude-code", Driver: "rpc", Pool: state.PoolNormal,
		State: state.StateAttached, Reason: "test", TokenHash: strings.Repeat("0", 64),
	})
	require.NoError(t, err)
	require.NoError(t, m.handOver.take(ctx, "a1", "cli"))
	// Restored attached by another holder: once the lease is let go, its
	// machine refuses the hand-back, and nothing else runs.
	a, err := m.newAgent(&agentArgs{
		id: "a1", ticket: "T-1", harness: "claude-code", pool: state.PoolNormal,
		recorded: agentfsm.Persisted{State: state.StateAttached}, leaves: []agentfsm.State{agentfsm.Attached},
		with: func(c *agentfsm.Ctx) { c.Holder, c.Lease = "other", true },
	})
	require.NoError(t, err)
	require.True(t, m.slots.keep(a, true))
	a.run()
	t.Cleanup(func() { _ = a.actor.Close(ctx) })

	// Given up while the pump has an event under way: the attach stands.
	n := a.inPump.read()
	waiting := make(chan struct{}, 1)
	a.catchingUp = func() { waiting <- struct{}{} }
	gaveUp, giveUp := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		_, err := m.HandBack(gaveUp, "a1", "cli", "the person quit the TUI")
		done <- err
	}()
	<-waiting
	giveUp()
	require.ErrorIs(t, <-done, context.Canceled)
	got, err := m.opts.State.Agents.Get(ctx, "a1")
	require.NoError(t, err)
	assert.NotNil(t, got.Lease, "still held once the wait is given up")

	// Waited out: the hand-back goes on once the machine has the event.
	go func() {
		_, err := m.HandBack(ctx, "a1", "cli", "the person quit the TUI")
		done <- err
	}()
	<-waiting
	got, err = m.opts.State.Agents.Get(ctx, "a1")
	require.NoError(t, err)
	assert.NotNil(t, got.Lease, "still held while it waits")

	a.inPump.done(n)
	require.ErrorIs(t, <-done, ErrNotAttached)
}

// quietConv is a conversation running between turns: it says nothing.
type quietConv struct {
	harness.Conversation
	events chan harness.Event
}

func (q quietConv) Events() <-chan harness.Event               { return q.events }
func (quietConv) Ref() harness.ConversationRef                 { return harness.ConversationRef{ID: "conv-1"} }
func (quietConv) Undelivered() []*harness.Message              { return nil }
func (quietConv) Interrupt(context.Context) error              { return nil }
func (quietConv) Stop(context.Context, bool) error             { return nil }
func (quietConv) Send(context.Context, *harness.Message) error { return nil }

// A hand-back's lease is its machine's decision alone: the step that takes
// the hand-back lets it go, and every refusal keeps it untouched, as does
// a call the machine never had. Among them the races passes 15 and 16
// found: a hand-back during the attach's hand-over (an expiry sweep's, or
// the CLI's), one that meets a drain the pool hasn't marked yet, one that
// meets another still resuming, and a sweep a heartbeat has beaten.
func TestAHandBacksLeaseIsTheMachinesDecision(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		leaves []agentfsm.State
		with   func(c *agentfsm.Ctx)
		// caller is who hands back; cancelled, a caller gone already.
		caller    string
		cancelled bool
		// renewed is a heartbeat, after the sweep listed the lease, that
		// beat the sweep's hand-back.
		renewed bool
		err     error
		// released is the lease let go of, by the machine's step.
		released bool
	}{
		"a hand-back the machine takes": {
			leaves: []agentfsm.State{agentfsm.Attached}, released: true,
			with: func(c *agentfsm.Ctx) { c.Joined = true },
		},
		"not the holder's": {leaves: []agentfsm.State{agentfsm.Attached}, caller: "other", err: ErrNotAttached},
		"not attached":     {leaves: []agentfsm.State{agentfsm.Idle}, err: ErrNotAttached},
		"during its hand-over": {
			leaves: []agentfsm.State{agentfsm.Idle, agentfsm.Attaching}, err: ErrNotAttached,
			with: func(c *agentfsm.Ctx) { c.HandingOver = true },
		},
		"while another resumes": {
			leaves: []agentfsm.State{agentfsm.Attached}, err: ErrNotAttached,
			with: func(c *agentfsm.Ctx) { c.Resuming = true },
		},
		"meeting a drain": {leaves: []agentfsm.State{agentfsm.Attached, agentfsm.Stopping}, err: errStoppingStart},
		"its caller gone": {leaves: []agentfsm.State{agentfsm.Attached}, cancelled: true, err: context.Canceled},
		"a sweep a heartbeat beat": {
			leaves: []agentfsm.State{agentfsm.Attached}, renewed: true, err: errLeaseRenewed,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			clk := clock.NewFake(t0Park)
			m := bareManager(t, 4)
			m.opts.Logger = slog.New(slog.DiscardHandler)
			m.opts.Clock = clk
			m.opts.State = openState(t, clk)
			m.opts.Tickets = noTickets{}
			m.wire()
			ctx := context.Background()
			_, err := m.opts.State.Agents.Create(ctx, &state.NewAgent{
				ID: "a1", Ticket: "T-1", Harness: "claude-code", Driver: "rpc", Pool: state.PoolNormal,
				State: state.StateAttached, Reason: "test", TokenHash: strings.Repeat("0", 64),
			})
			require.NoError(t, err)
			require.NoError(t, m.handOver.take(ctx, "a1", "cli"))
			listed := clk.Now()
			// Moved on: a lease let go of and taken again would expire later.
			clk.Advance(time.Minute)
			if c.renewed {
				require.NoError(t, m.handOver.take(ctx, "a1", "cli"))
			}
			before, err := m.opts.State.Agents.Get(ctx, "a1")
			require.NoError(t, err)
			conv := quietConv{events: make(chan harness.Event)}
			a, err := m.newAgent(&agentArgs{
				id: "a1", ticket: "T-1", harness: "claude-code", pool: state.PoolNormal,
				recorded: agentfsm.Persisted{State: state.StateAttached}, leaves: c.leaves,
				sess: &started{conv: conv},
				with: func(ac *agentfsm.Ctx) {
					ac.Holder, ac.Lease = "cli", true
					if c.with != nil {
						c.with(ac)
					}
				},
			})
			require.NoError(t, err)
			require.True(t, m.slots.keep(a, true))
			t.Cleanup(func() { _ = a.actor.Close(ctx) })

			caller := cmp.Or(c.caller, "cli")
			callCtx := ctx
			if c.cancelled {
				var cancel context.CancelFunc
				callCtx, cancel = context.WithCancel(ctx)
				cancel()
			}
			if c.renewed {
				// As the sweep hands back what it listed.
				sw := m.newSweeper(m.opts.State.Agents, m.opts.State.Messages)
				_, err = m.handBack(callCtx, &handBackReq{id: "a1", holder: "cli", why: "its attach lease expired",
					release: func(ctx context.Context) error { return sw.releaseExpired(ctx, "a1", "cli", listed) },
					check:   func(ctx context.Context) error { return sw.stillExpired(ctx, "a1", "cli", listed) }})
			} else {
				_, err = m.HandBack(callCtx, "a1", caller, "the person quit the TUI")
			}
			if c.err != nil {
				require.ErrorIs(t, err, c.err)
			}

			got, err := m.opts.State.Agents.Get(ctx, "a1")
			require.NoError(t, err)
			if c.released {
				assert.Nil(t, got.Lease, "let go of by the machine's step")
				return
			}
			assert.Equal(t, before.Lease, got.Lease, "kept, untouched")
			assert.Equal(t, state.ModeAttached, got.Mode)
		})
	}
}

// noTickets is a ticketing system none of whose tickets can be read.
type noTickets struct{ tickets.TicketingSystem }

func (noTickets) Get(context.Context, ident.TicketID) (*tickets.Ticket, error) {
	return nil, tickets.ErrNotFound
}

// An attach's lease and the agent's attached state agree in state.db
// whatever came of the Call the lease went with: a join that took it, or a
// hand-back that let it go, answered by the machine, or withdrawn, dropped
// as the actor closed, or given up by its caller as it ran. A Call the
// machine never had leaves the lease as the machine last knew it; one it
// had is its transitions' to settle.
func TestALeaseAgreesWithTheMachineWhateverCameOfItsCall(t *testing.T) {
	t.Parallel()
	withdrawn := fmt.Errorf("%w: %w", chartactor.ErrWithdrawn, context.Canceled)
	abandoned := fmt.Errorf("%w: %w", chartactor.ErrAbandoned, context.Canceled)
	for name, c := range map[string]struct {
		err error
		// held is whether the lease is held after.
		held bool
	}{
		"a join the machine had":     {held: true},
		"a join the machine refused": {err: agentfsm.ErrNotLive, held: true},
		"a join withdrawn":           {err: withdrawn},
		"a join cancelled, unqueued": {err: context.Canceled},
		"a join its actor closed on": {err: chartactor.ErrClosed},
		"a join dropped at close":    {err: chartactor.ErrDropped},
		"a join given up as it ran":  {err: abandoned},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := bareManager(t, 4)
			m.opts.Logger = slog.New(slog.DiscardHandler)
			m.opts.Clock = clock.NewFake(t0Park)
			m.opts.State = openState(t, m.opts.Clock)
			m.wire()
			ctx := context.Background()
			id := "a-" + strings.ReplaceAll(name, " ", "-")
			r := idleAgent(ident.AgentID(id), time.Time{})
			r.runBy(m)
			_, err := m.opts.State.Agents.Create(ctx, &state.NewAgent{
				ID: r.id, Ticket: r.ticket, Harness: "claude-code", Driver: "rpc", Pool: state.PoolNormal,
				State: state.StateWorking, Reason: "test", TokenHash: strings.Repeat("0", 64),
			})
			require.NoError(t, err)
			// As the join left it: the lease taken.
			require.NoError(t, m.handOver.take(ctx, r.id, "cli"))

			m.leaseInStep(ctx, r, "cli", c.err)

			got, err := m.opts.State.Agents.Get(ctx, r.id)
			require.NoError(t, err)
			assert.Equal(t, c.held, got.Lease != nil, "lease held")
			assert.Equal(t, c.held, got.Mode == state.ModeAttached, "attached mode goes with the lease")
		})
	}
}
