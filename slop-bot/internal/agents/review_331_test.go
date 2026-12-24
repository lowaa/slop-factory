package agents_test

import (
	"context"
	"testing"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/ticketing/api"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// olderServer is a ticket server from before the workflow's calls.
type olderServer struct{ tickets.TicketingSystem }

func (olderServer) GetWorkflow(context.Context, ident.TicketID) (*tickets.Workflow, error) {
	return nil, api.ErrUnsupported
}

// With the workflow off, a turn's end asks nothing of it: a server that can't
// answer doesn't keep the turn from settling.
func TestATurnSettlesWithTheWorkflowOffAndAnOlderServer(t *testing.T) {
	f := newFixture(t, "")
	f.restartWith(func() { f.racing.TicketingSystem = olderServer{f.racing.TicketingSystem} })
	s, _ := f.working("t")
	f.turn(s, func() {})
	f.await(agents.EventNudged, nil)
}
