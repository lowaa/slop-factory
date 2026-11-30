package agents

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/lowaa/go-fsm/fsmactor"
	"github.com/lowaa/go-server-kit/clock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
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
	require.True(t, m.slots.keep(a, true, false))
	a.run()
	t.Cleanup(func() { _ = a.actor.Close(ctx) })

	waiting := make(chan struct{})
	a.catchingUp = func() { close(waiting) }
	a.pumpMu.Lock() // the pump has an event under way
	done := make(chan error, 1)
	go func() {
		_, err := m.HandBack(ctx, "a1", "cli", "the person quit the TUI")
		done <- err
	}()
	<-waiting

	got, err := m.opts.State.Agents.Get(ctx, "a1")
	require.NoError(t, err)
	assert.NotNil(t, got.Lease, "still held while it waits")

	a.pumpMu.Unlock()
	require.ErrorIs(t, <-done, ErrNotAttached)
}

// A hand-back that comes while its attach is still being handed over is
// refused with the lease kept: let go of, the hand-over would then attach
// the agent with no lease in state.db, and nothing could hand it back.
func TestAHandBackDuringItsHandOverKeepsTheLease(t *testing.T) {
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
		State: state.StateIdle, Reason: "test", TokenHash: strings.Repeat("0", 64),
	})
	require.NoError(t, err)
	require.NoError(t, m.handOver.take(ctx, "a1", "cli")) // the hand-over has it
	a, err := m.newAgent(&agentArgs{
		id: "a1", ticket: "T-1", harness: "claude-code", pool: state.PoolNormal,
		recorded: agentfsm.Persisted{State: state.StateIdle}, leaves: []agentfsm.State{agentfsm.Idle, agentfsm.Attaching},
		with: func(c *agentfsm.Ctx) { c.Holder, c.HandingOver, c.Lease = "cli", true, true },
	})
	require.NoError(t, err)
	require.True(t, m.slots.keep(a, true, false))
	t.Cleanup(func() { _ = a.actor.Close(ctx) })

	_, err = m.HandBack(ctx, "a1", "cli", "the person quit the TUI")
	require.ErrorIs(t, err, ErrNotAttached)

	got, err := m.opts.State.Agents.Get(ctx, "a1")
	require.NoError(t, err)
	assert.NotNil(t, got.Lease, "kept, for the hand-over that has it")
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
	withdrawn := fmt.Errorf("%w: %w", fsmactor.ErrWithdrawn, context.Canceled)
	abandoned := fmt.Errorf("%w: %w", fsmactor.ErrAbandoned, context.Canceled)
	for name, c := range map[string]struct {
		move leaseMove
		err  error
		// held is whether the lease is held after.
		held bool
	}{
		"a join the machine had":        {move: leaseTaken, held: true},
		"a join the machine refused":    {move: leaseTaken, err: agentfsm.ErrNotLive, held: true},
		"a join withdrawn":              {move: leaseTaken, err: withdrawn},
		"a join cancelled, unqueued":    {move: leaseTaken, err: context.Canceled},
		"a join its actor closed on":    {move: leaseTaken, err: fsmactor.ErrClosed},
		"a join dropped at close":       {move: leaseTaken, err: fsmactor.ErrDropped},
		"a join given up as it ran":     {move: leaseTaken, err: abandoned},
		"a hand-back the machine had":   {move: leaseLet},
		"a hand-back its actor closed":  {move: leaseLet, err: fsmactor.ErrClosed, held: true},
		"a hand-back dropped at close":  {move: leaseLet, err: fsmactor.ErrDropped, held: true},
		"a hand-back withdrawn":         {move: leaseLet, err: withdrawn, held: true},
		"a hand-back refused, stopping": {move: leaseLet, err: agentfsm.ErrStopping, held: true},
		"a hand-back given up, running": {move: leaseLet, err: abandoned},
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
			r.m = m
			_, err := m.opts.State.Agents.Create(ctx, &state.NewAgent{
				ID: r.id, Ticket: r.ticket, Harness: "claude-code", Driver: "rpc", Pool: state.PoolNormal,
				State: state.StateWorking, Reason: "test", TokenHash: strings.Repeat("0", 64),
			})
			require.NoError(t, err)
			// As the caller left it: a join took the lease, a hand-back let it go.
			if c.move == leaseTaken {
				require.NoError(t, m.handOver.take(ctx, r.id, "cli"))
			}

			m.leaseInStep(ctx, r, "cli", c.move, c.err)

			got, err := m.opts.State.Agents.Get(ctx, r.id)
			require.NoError(t, err)
			assert.Equal(t, c.held, got.Lease != nil, "lease held")
			assert.Equal(t, c.held, got.Mode == state.ModeAttached, "attached mode goes with the lease")
		})
	}
}
