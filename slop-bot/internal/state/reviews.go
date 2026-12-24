package state

import (
	"context"
	"fmt"
	"time"

	"github.com/uptrace/bun"

	clock "github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
)

// Review is a ticket's review in one repo, as last found on its forge.
type Review struct {
	Ticket ident.TicketID
	Repo   string
	URL    string
	Number int
	// State is the forge-neutral state: open, merged or closed.
	State     string
	Branch    string
	Head      string
	CheckedAt time.Time
}

type reviewRow struct {
	bun.BaseModel `bun:"table:reviews"`

	Ticket    string `bun:"ticket_id,pk"`
	Repo      string `bun:"repo,pk"`
	URL       string `bun:"url"`
	Number    int    `bun:"number"`
	State     string `bun:"state"`
	Branch    string `bun:"branch"`
	Head      string `bun:"head"`
	CheckedAt int64  `bun:"checked_at"`
}

func (r *reviewRow) review() Review {
	return Review{
		Ticket: ident.TicketID(r.Ticket), Repo: r.Repo, URL: r.URL, Number: r.Number, State: r.State,
		Branch: r.Branch, Head: r.Head, CheckedAt: ms.Decode(r.CheckedAt),
	}
}

// Reviews keeps each ticket's reviews, one per repo.
type Reviews struct {
	db    *sqlitex.DB
	clock clock.Clock
}

// Put records r as its ticket's review in its repo, replacing the one
// there, stamped as checked now.
func (s *Reviews) Put(ctx context.Context, r *Review) error {
	row := &reviewRow{
		Ticket: string(r.Ticket), Repo: r.Repo, URL: r.URL, Number: r.Number, State: r.State, Branch: r.Branch, Head: r.Head,
		CheckedAt: ms.Encode(s.clock.Now()),
	}
	if err := upsert(ctx, s.db, row, "ticket_id, repo", "url", "number", "state", "branch", "head", "checked_at"); err != nil {
		return fmt.Errorf("state: recording ticket %s's review in %s: %w", r.Ticket, r.Repo, err)
	}
	return nil
}

// ForTickets is the reviews of tickets, by ticket, each ticket's in repo
// order.
func (s *Reviews) ForTickets(ctx context.Context, tickets []ident.TicketID) (map[ident.TicketID][]Review, error) {
	out := make(map[ident.TicketID][]Review, len(tickets))
	if len(tickets) == 0 {
		return out, nil
	}
	var rows []reviewRow
	err := s.db.Reader().NewSelect().Model(&rows).Where("ticket_id IN (?)", bun.List(tickets)).Order("ticket_id", "repo").Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("state: reading reviews: %w", err)
	}
	for i := range rows {
		r := rows[i].review()
		out[r.Ticket] = append(out[r.Ticket], r)
	}
	return out, nil
}

// ForTicket is ticket's reviews, in repo order.
func (s *Reviews) ForTicket(ctx context.Context, ticket ident.TicketID) ([]Review, error) {
	m, err := s.ForTickets(ctx, []ident.TicketID{ticket})
	if err != nil {
		return nil, err
	}
	return m[ticket], nil
}
