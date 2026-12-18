package claudecode

import (
	"encoding/json"
	"errors"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/rpcdriver"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

var _ rpcdriver.Snapshotter = (*codec)(nil)

// snapshot is the codec's state carried to the next daemon: what it has
// learnt of the session, and the part of its configuration the adopting
// harness can't make without the workspace (whom the gate screens for,
// and the cwd).
type snapshot struct {
	ID             string                       `json:"id"`
	AssistantError string                       `json:"assistant_error,omitempty"`
	Rejected       *harness.Limit               `json:"rejected,omitempty"`
	InTurn         bool                         `json:"in_turn,omitempty"`
	Metered        bool                         `json:"metered,omitempty"`
	Request        int64                        `json:"request,omitempty"`
	Agent          ident.AgentID                `json:"agent"`
	Ticket         ident.TicketID               `json:"ticket"`
	Cwd            string                       `json:"cwd"`
	Pending        []*harness.PermissionRequest `json:"pending,omitempty"`
}

// Snapshot implements rpcdriver.Snapshotter.
func (c *codec) Snapshot() (json.RawMessage, error) {
	return json.Marshal(&snapshot{
		ID: c.id, InTurn: c.inTurn, AssistantError: c.assistantError, Rejected: c.rejected, Metered: c.metered, Request: c.request.Load(),
		Agent: c.by.Agent, Ticket: c.by.Ticket, Cwd: c.cwd, Pending: c.pending,
	})
}

// Restore implements rpcdriver.Snapshotter: the requests pending are asked
// again, so the agent knows they still are.
func (c *codec) Restore(state json.RawMessage) ([]harness.Event, error) {
	var s snapshot
	if err := json.Unmarshal(state, &s); err != nil {
		return nil, err
	}
	if s.ID == "" {
		return nil, errors.New("claudecode: the handoff names no session")
	}
	c.id, c.inTurn, c.metered = s.ID, s.InTurn, s.Metered
	c.assistantError, c.rejected = s.AssistantError, s.Rejected
	c.request.Store(s.Request)
	c.by, c.cwd = ident.AgentPrincipal(s.Agent, s.Ticket), s.Cwd
	var evs []harness.Event
	for _, r := range s.Pending {
		c.pending = append(c.pending, r)
		evs = append(evs, harness.Event{Kind: harness.PermissionAsked, Tool: r.Tool, Permission: r, Pending: len(c.pending)})
	}
	return evs, nil
}
