package state

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/uptrace/bun"

	clock "github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
)

// WorkflowSession records which role an agent ran as in the team workflow,
// so a ticket's session history can show where one role ended and the next
// began even after the agent itself has ended.
type WorkflowSession struct {
	AgentID   ident.AgentID
	TicketID  ident.TicketID
	Role      string
	CreatedAt time.Time
}

type workflowSessionRow struct {
	bun.BaseModel `bun:"table:workflow_sessions"`

	AgentID   string `bun:"agent_id,pk"`
	TicketID  string `bun:"ticket_id,pk"`
	Role      string `bun:"role"`
	CreatedAt int64  `bun:"created_at"`
}

// WorkflowSessions is the store of agent -> workflow role records.
type WorkflowSessions struct {
	db    *sqlitex.DB
	clock clock.Clock
}

// Add records agent's role on ticket, replacing any previous record.
func (s *WorkflowSessions) Add(ctx context.Context, agent ident.AgentID, ticket ident.TicketID, role string) error {
	if agent == "" || ticket == "" || role == "" {
		return errors.New("state: a workflow session needs an agent, ticket and role")
	}
	nowAt := ms.Encode(s.clock.Now())
	err := s.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		row := workflowSessionRow{AgentID: string(agent), TicketID: string(ticket), Role: role, CreatedAt: nowAt}
		_, err := tx.NewInsert().Model(&row).On("CONFLICT (ticket_id, agent_id) DO UPDATE").Set("role = EXCLUDED.role").Set("created_at = EXCLUDED.created_at").Exec(ctx)
		return err
	})
	if err != nil {
		return fmt.Errorf("state: recording workflow role for agent %s: %w", agent, err)
	}
	return nil
}

// ForTicket maps every recorded agent on ticket to its role.
func (s *WorkflowSessions) ForTicket(ctx context.Context, ticket ident.TicketID) (map[ident.AgentID]string, error) {
	var rows []workflowSessionRow
	if err := s.db.Reader().NewSelect().Model(&rows).Where("ticket_id = ?", string(ticket)).Scan(ctx); err != nil {
		return nil, fmt.Errorf("state: listing workflow sessions for ticket %s: %w", ticket, err)
	}
	out := make(map[ident.AgentID]string, len(rows))
	for _, r := range rows {
		out[ident.AgentID(r.AgentID)] = r.Role
	}
	return out, nil
}

// LatestForRole returns the most recently created agent that ran as role on
// ticket, or "" if none has.
func (s *WorkflowSessions) LatestForRole(ctx context.Context, ticket ident.TicketID, role string) (ident.AgentID, error) {
	var rows []workflowSessionRow
	err := s.db.Reader().NewSelect().Model(&rows).
		Where("ticket_id = ? AND role = ?", string(ticket), role).
		OrderExpr("created_at DESC, rowid DESC").Limit(1).Scan(ctx)
	if err != nil {
		return "", fmt.Errorf("state: finding the latest %s session for ticket %s: %w", role, ticket, err)
	}
	if len(rows) == 0 {
		return "", nil
	}
	return ident.AgentID(rows[0].AgentID), nil
}

// ReplaceForTicket rebuilds ticket's role journal from the workflow row.
// It only writes state.db: the ticketing workflow row (including its worker
// set and approved commits) is read, never modified.
func (s *WorkflowSessions) ReplaceForTicket(ctx context.Context, ticket ident.TicketID, roles map[ident.AgentID]string) error {
	return s.ReplaceForTicketWithCurrent(ctx, ticket, roles, nil)
}

// ReplaceForTicketWithCurrent is ReplaceForTicket with the agents holding
// the singular Dev, Reviewer and Lead roles marked current. Existing rows
// keep their recorded time; a current holder is written last and timed no
// older than now, so LatestForRole picks it over another agent who also
// worked as dev.
func (s *WorkflowSessions) ReplaceForTicketWithCurrent(ctx context.Context, ticket ident.TicketID, roles map[ident.AgentID]string, current map[ident.AgentID]bool) error {
	nowAt := ms.Encode(s.clock.Now())
	err := s.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		recorded, err := recordedSessions(ctx, tx, ticket)
		if err != nil {
			return err
		}
		if _, err := tx.NewDelete().TableExpr("workflow_sessions").Where("ticket_id = ?", string(ticket)).Exec(ctx); err != nil {
			return err
		}
		for _, agent := range sessionAgents(roles, current) {
			row := workflowSessionRow{
				AgentID:   string(agent),
				TicketID:  string(ticket),
				Role:      roles[agent],
				CreatedAt: sessionCreatedAt(recorded, agent, nowAt, current[agent]),
			}
			if _, err := tx.NewInsert().Model(&row).Exec(ctx); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("state: rebuilding workflow sessions for ticket %s: %w", ticket, err)
	}
	return nil
}

func recordedSessions(ctx context.Context, tx *sqlitex.Tx, ticket ident.TicketID) (map[ident.AgentID]int64, error) {
	var existing []workflowSessionRow
	if err := tx.NewSelect().Model(&existing).Where("ticket_id = ?", string(ticket)).Scan(ctx); err != nil {
		return nil, err
	}
	recorded := make(map[ident.AgentID]int64, len(existing))
	for _, r := range existing {
		recorded[ident.AgentID(r.AgentID)] = r.CreatedAt
	}
	return recorded, nil
}

func sessionAgents(roles map[ident.AgentID]string, current map[ident.AgentID]bool) []ident.AgentID {
	agents := make([]ident.AgentID, 0, len(roles))
	for agent, role := range roles {
		if agent != "" && role != "" {
			agents = append(agents, agent)
		}
	}
	sort.Slice(agents, func(i, j int) bool {
		ci, cj := current[agents[i]], current[agents[j]]
		if ci != cj {
			return !ci
		}
		return agents[i] < agents[j]
	})
	return agents
}

func sessionCreatedAt(recorded map[ident.AgentID]int64, agent ident.AgentID, nowAt int64, current bool) int64 {
	createdAt, ok := recorded[agent]
	if !ok {
		createdAt = nowAt
	}
	if current && createdAt < nowAt {
		return nowAt
	}
	return createdAt
}
