package agents

import (
	"context"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// agentStores is what an agent reads and writes outside its own machine's
// record (agentstore): each a narrow view of a store, so what the runner
// may touch is written down here rather than reached through the Manager.
type agentStores struct {
	records  agentRecords
	messages agentMessages
	grants   mergeGrantRevoker
	tickets  agentTickets
}

// agentRecords is the agent's record as a resume and a worktree sync read
// and extend it (state.Agents).
type agentRecords interface {
	Get(ctx context.Context, id ident.AgentID) (*state.Agent, error)
	AddWorktree(ctx context.Context, id ident.AgentID, w *state.Worktree) error
}

// agentMessages is the agent's inbox and asks, as its effects read and
// write them (state.Messages).
type agentMessages interface {
	OpenAsksFrom(ctx context.Context, agent ident.AgentID) ([]*state.Ask, error)
	Pending(ctx context.Context, to state.Party) ([]state.Message, error)
	Enqueue(ctx context.Context, n *state.NewMessage) (*state.Message, error)
	Ask(ctx context.Context, n *state.NewAsk) (*state.Ask, error)
	OpenPermissionAsk(ctx context.Context, agent ident.AgentID, requestID string) (*state.Ask, error)
	ClosePermissionAsk(ctx context.Context, id int64, note string) (bool, error)
	ClosePermissionAsksOf(ctx context.Context, agent ident.AgentID, note string, keep ...string) (int64, error)
}

// mergeGrantRevoker clears a ticket's merge go-ahead (state.MergeGrants).
type mergeGrantRevoker interface {
	Revoke(ctx context.Context, ticket ident.TicketID) error
}

// agentTickets is the agent's ticket as its effects read and comment on it
// (the ticketing system).
type agentTickets interface {
	Get(ctx context.Context, id ident.TicketID) (*tickets.Ticket, error)
	Comment(ctx context.Context, by ident.Principal, id ident.TicketID, body string) (*tickets.Comment, error)
}
