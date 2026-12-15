package agents

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// givenMessages answers the agent's inbox reads with what it is given.
type givenMessages struct {
	agentMessages
	asks    []*state.Ask
	pending []state.Message
	err     error
}

func (g *givenMessages) OpenAsksFrom(context.Context, ident.AgentID) ([]*state.Ask, error) {
	return g.asks, g.err
}

func (g *givenMessages) Pending(context.Context, state.Party) ([]state.Message, error) {
	return g.pending, g.err
}

// A turn's end settles on what the agent's own stores say: its open asks,
// its inbox and its ticket. Each is read through the agent's narrow seams,
// so none needs the Manager's stores.
func TestATurnsSettleFactsAreReadThroughTheAgentsStores(t *testing.T) {
	t.Parallel()
	a := idleAgent("a1", t0Park)
	a.runBy(bareManager(t, 1))
	a.deps.stores = &agentStores{
		messages: &givenMessages{asks: []*state.Ask{{}}, pending: []state.Message{{}}},
		tickets:  ticketOf{t: &tickets.Ticket{ID: a.ticket, Status: tickets.StatusDiscussion, BlockedBy: []tickets.TicketRef{{ID: "9"}}}},
	}

	f, err := a.readSettleFacts(context.Background(), agentfsm.LoadSettleFacts{Gen: 2})
	require.NoError(t, err)
	assert.True(t, f.OpenAsks)
	assert.True(t, f.Pending)
	assert.True(t, f.Discussion)
	assert.True(t, f.Blockers)
	assert.Equal(t, 2, f.Gen)

	down := errors.New("inbox down")
	a.deps.stores.messages = &givenMessages{err: down}
	_, err = a.readSettleFacts(context.Background(), agentfsm.LoadSettleFacts{Gen: 2})
	assert.ErrorIs(t, err, down)
}
