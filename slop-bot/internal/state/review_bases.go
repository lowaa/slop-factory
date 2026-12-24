package state

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
)

// ReviewBases keeps the pull request heads a reviewer agent was given when
// it started, so its approval names what it read rather than whatever moved.
type ReviewBases struct {
	db *sqlitex.DB
}

// Save records the heads reviewer agent was given for ticket.
func (s *ReviewBases) Save(ctx context.Context, ticket ident.TicketID, agent ident.AgentID, heads map[string]string) error {
	if heads == nil {
		heads = map[string]string{}
	}
	raw, err := json.Marshal(heads)
	if err != nil {
		return fmt.Errorf("state: encoding review basis for ticket %s: %w", ticket, err)
	}
	err = s.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		_, err := tx.NewRaw(`INSERT INTO review_bases (ticket_id, agent_id, heads) VALUES (?, ?, ?)
			ON CONFLICT (ticket_id, agent_id) DO UPDATE SET heads = excluded.heads`,
			string(ticket), string(agent), string(raw)).Exec(ctx)
		return err
	})
	if err != nil {
		return fmt.Errorf("state: recording review basis for ticket %s: %w", ticket, err)
	}
	return nil
}

// Get returns the heads reviewer agent was given for ticket, and whether a
// basis was recorded.
func (s *ReviewBases) Get(ctx context.Context, ticket ident.TicketID, agent ident.AgentID) (map[string]string, bool, error) {
	var raw string
	err := s.db.Reader().NewRaw(`SELECT heads FROM review_bases WHERE ticket_id = ? AND agent_id = ?`,
		string(ticket), string(agent)).Scan(ctx, &raw)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("state: reading review basis for ticket %s: %w", ticket, err)
	}
	out := map[string]string{}
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			return nil, false, fmt.Errorf("state: decoding review basis for ticket %s: %w", ticket, err)
		}
	}
	return out, true, nil
}
