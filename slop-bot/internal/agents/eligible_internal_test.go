package agents

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// betweenReads runs do once, after the first of the scheduler's reads of
// the tickets' agents and before the next, whichever order it makes them in.
type betweenReads struct {
	ticketAgents
	once sync.Once
	do   func()
}

func (b *betweenReads) Taken(ctx context.Context, ts []ident.TicketID) (map[ident.TicketID]bool, error) {
	defer b.once.Do(b.do)
	return b.ticketAgents.Taken(ctx, ts)
}

func (b *betweenReads) Moved(ctx context.Context, ts []ident.TicketID) (map[ident.TicketID]bool, error) {
	defer b.once.Do(b.do)
	return b.ticketAgents.Moved(ctx, ts)
}

// listedTicket is a ticketing system with one ticket.
type listedTicket struct {
	tickets.TicketingSystem
	ticket tickets.Ticket
}

func (o *listedTicket) List(context.Context, *tickets.Query) (*tickets.TicketPage, error) {
	t := o.ticket
	return &tickets.TicketPage{Tickets: []*tickets.Ticket{&t}}, nil
}

// A moved ticket's old agent can end between the scheduler's reads. The
// ticket is still its agent's or already owed a successor, never neither:
// needing what this host lacks, it would lose its claim, and with it the
// successor.
func TestAMovedTicketWhoseAgentEndsBetweenTheReadsKeepsItsClaim(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a, _ := failingAgent(t)
	m := a.mgr()
	agents := m.opts.State.Agents
	require.NoError(t, agents.SetMovedTo(ctx, a.id, state.MoveTarget{Harness: "codex"}))
	sys := &listedTicket{ticket: tickets.Ticket{ID: a.ticket, Status: tickets.StatusPreparing, ClaimedBy: "here", Needs: []string{"gpu"}}}
	m.opts.Tickets, m.opts.Machine, m.opts.Harnesses = sys, "here", noHarnesses{}
	ended := false
	m.ticketAgents = &betweenReads{ticketAgents: agents, do: func() {
		_, err := agents.SetState(ctx, &state.Transition{Agent: a.id, To: state.StateDone, Reason: "moved to codex"})
		assert.NoError(t, err)
		ended = true
	}}

	plan := m.planStarts(ctx, nil)
	require.True(t, ended, "the agent ended during the pass")
	assert.Empty(t, plan.LetGo, "the claim is kept")
	assert.Empty(t, plan.Normal, "left for the pass the agent's end brings")

	plan = m.planStarts(ctx, nil)
	require.Len(t, plan.Normal, 1, "which starts its successor")
	assert.Equal(t, a.ticket, plan.Normal[0].Ticket.ID)
	assert.True(t, plan.Normal[0].Moved)
	assert.Empty(t, plan.LetGo)
}
