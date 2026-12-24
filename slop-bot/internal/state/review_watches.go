package state

import (
	"context"
	"fmt"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
)

// ReviewWatch names a review from one ready-to-merge declaration.
type ReviewWatch struct {
	ID     int64
	Agent  ident.AgentID
	Ticket ident.TicketID
	URL    string
}

// WatchReviews replaces the links of the previous declaration. They are
// independent of the review cache, which a manual refresh can overwrite.
func (a *Agents) WatchReviews(ctx context.Context, id ident.AgentID, urls []string) error {
	return a.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		if _, err := tx.NewDelete().Table("review_watches").Where("agent_id = ?", id).Exec(ctx); err != nil {
			return fmt.Errorf("state: clearing review watches for %s: %w", id, err)
		}
		for _, url := range urls {
			_, err := tx.NewRaw(`INSERT INTO review_watches (agent_id, url) VALUES (?, ?)
                ON CONFLICT (agent_id, url) DO NOTHING`, id, url).Exec(ctx)
			if err != nil {
				return fmt.Errorf("state: watching a review for %s: %w", id, err)
			}
		}
		return nil
	})
}

// WaitingReviews includes parked agents, whose state stays waiting_merge.
func (a *Agents) WaitingReviews(ctx context.Context) ([]ReviewWatch, error) {
	var out []ReviewWatch
	err := a.db.Reader().NewSelect().TableExpr("review_watches AS w").
		ColumnExpr("w.id, w.agent_id AS agent, a.ticket_id AS ticket, w.url").
		Join("JOIN agents AS a ON a.id = w.agent_id").Where("a.state = ?", StateWaitingMerge).
		Order("w.agent_id", "w.id").Scan(ctx, &out)
	if err != nil {
		return nil, fmt.Errorf("state: listing reviews awaiting merge: %w", err)
	}
	return out, nil
}

// NotifyReview consumes the watch and queues the notice atomically. The
// agent may have moved on while the forge was answering.
func (m *Messages) NotifyReview(ctx context.Context, w *ReviewWatch, body string) (bool, error) {
	queued := false
	err := m.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		waiting := tx.NewSelect().Table("agents").Column("id").Where("state = ?", StateWaitingMerge)
		result, err := tx.NewDelete().Table("review_watches").Where("id = ?", w.ID).
			Where("agent_id = ?", w.Agent).Where("agent_id IN (?)", waiting).Exec(ctx)
		if err != nil {
			return fmt.Errorf("state: consuming review watch %d: %w", w.ID, err)
		}
		if n, _ := result.RowsAffected(); n == 0 {
			return nil
		}
		_, err = m.insert(ctx, tx, &NewMessage{From: UserParty, To: AgentParty(w.Agent), Kind: KindSystem, Body: body, FollowsTicket: true})
		queued = err == nil
		return err
	})
	return queued && err == nil, err
}
