package agents

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// A decision about a running agent goes by what its machine published,
// not its record, which may lag the machine (agentstore writes again what
// failed); one this daemon runs no machine for goes by its record.
func TestAMergeGoAheadGoesByTheMachineNotTheRecord(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 4)
	m.opts.State = openState(t, clock.Real{})
	m.wire()
	ctx := context.Background()
	a := idleAgent("a1", time.Time{})
	_, err := m.opts.State.Agents.Create(ctx, &state.NewAgent{
		ID: a.id, Ticket: a.ticket, Harness: "claude-code", Driver: "rpc", Pool: state.PoolNormal,
		State: state.StateWorking, Reason: "test", TokenHash: strings.Repeat("0", 64),
	})
	require.NoError(t, err)

	assert.False(t, m.IsMergeGoAhead(ctx, string(a.id), "merge"), "no machine: the record, working")

	a.status.Store(&agentfsm.Status{State: state.StateWaitingMerge})
	m.slots.do(func(p *pool) { track(p, a) })
	assert.True(t, m.IsMergeGoAhead(ctx, string(a.id), "merge"), "the machine waits on a merge, the record lags")

	a.status.Store(&agentfsm.Status{State: state.StateWorking})
	_, err = m.opts.State.Agents.SetState(ctx, &state.Transition{Agent: a.id, To: state.StateWaitingMerge})
	require.NoError(t, err)
	assert.False(t, m.IsMergeGoAhead(ctx, string(a.id), "merge"), "the machine has moved on, the record lags")
}

// A go-ahead whose ticket can't be read isn't given: whether the ticket
// has ended is what decides it.
func TestAMergeGoAheadWhoseTicketCantBeReadIsRefused(t *testing.T) {
	t.Parallel()
	a, _ := failingAgent(t)
	a.m.opts.Tickets = &downTickets{up: make(chan struct{})}
	a.stores.tickets = a.m.opts.Tickets
	ctx := context.Background()

	err := a.m.AuthoriseMerge(ctx, ident.UserPrincipal(), string(a.id))
	require.ErrorContains(t, err, "ticketing is down")
	granted, err := a.m.opts.State.MergeGrants.Granted(ctx, a.ticket)
	require.NoError(t, err)
	assert.False(t, granted)
}
