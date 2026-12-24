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
	State  string
	Branch string
	Head   string
	// Verified is a review linked on evidence that this store's ticket made
	// it (package reviews). One linked before there was such a check isn't,
	// until it is checked.
	Verified  bool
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
	Verified  bool   `bun:"verified"`
	CheckedAt int64  `bun:"checked_at"`
}

func (r *reviewRow) review() Review {
	return Review{
		Ticket: ident.TicketID(r.Ticket), Repo: r.Repo, URL: r.URL, Number: r.Number, State: r.State,
		Branch: r.Branch, Head: r.Head, Verified: r.Verified, CheckedAt: ms.Decode(r.CheckedAt),
	}
}

// Reviews keeps each ticket's reviews, one per repo.
type Reviews struct {
	db    *sqlitex.DB
	clock clock.Clock
}

// Put records r as its ticket's review in its repo, replacing the one
// there, stamped as checked now. An unverified link it replaces is kept
// among the dropped: the workflow row may still name it, and it mustn't
// become the ticket's on the row's word once it is no longer a link.
func (s *Reviews) Put(ctx context.Context, r *Review) error {
	now := ms.Encode(s.clock.Now())
	row := &reviewRow{
		Ticket: string(r.Ticket), Repo: r.Repo, URL: r.URL, Number: r.Number, State: r.State, Branch: r.Branch, Head: r.Head,
		Verified: r.Verified, CheckedAt: now,
	}
	err := s.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		var old []reviewRow
		err := tx.NewSelect().Model(&old).Where("ticket_id = ?", row.Ticket).Where("repo = ?", row.Repo).
			Where("verified = 0").Where("url <> ''").Where("url <> ?", row.URL).Scan(ctx)
		if err != nil {
			return err
		}
		for _, o := range old {
			d := &droppedReviewRow{Ticket: o.Ticket, Repo: o.Repo, URL: o.URL, Number: o.Number, Branch: o.Branch,
				Why: "replaced by " + row.URL + " before it was shown to be the ticket's", DroppedAt: now}
			if _, err := tx.NewInsert().Model(d).On("CONFLICT DO NOTHING").Exec(ctx); err != nil {
				return err
			}
		}
		_, err = sqlitex.Upsert(tx, row, "ticket_id, repo", "url", "number", "state", "branch", "head", "verified", "checked_at").Exec(ctx)
		return err
	})
	if err != nil {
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

// Unverified is every review linked before there was evidence to link on, in
// ticket then repo order.
func (s *Reviews) Unverified(ctx context.Context) ([]Review, error) {
	var rows []reviewRow
	if err := s.db.Reader().NewSelect().Model(&rows).Where("verified = 0").Order("ticket_id", "repo").Scan(ctx); err != nil {
		return nil, fmt.Errorf("state: reading unverified reviews: %w", err)
	}
	out := make([]Review, 0, len(rows))
	for i := range rows {
		out = append(out, rows[i].review())
	}
	return out, nil
}

// Verify marks r verified, if it is still its ticket's unverified link:
// false when the link changed meanwhile, so a judgement of an old link
// never overwrites a newer one.
func (s *Reviews) Verify(ctx context.Context, r *Review) (bool, error) {
	var verified bool
	err := s.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		res, err := tx.NewUpdate().Model((*reviewRow)(nil)).Set("verified = 1").Where("ticket_id = ?", string(r.Ticket)).
			Where("repo = ?", r.Repo).Where("url = ?", r.URL).Where("verified = 0").Exec(ctx)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		verified = n > 0
		return err
	})
	if err != nil {
		return false, fmt.Errorf("state: verifying ticket %s's review %s: %w", r.Ticket, r.URL, err)
	}
	return verified, nil
}

// Unproven is the URLs of ticket's review links not shown to be its own:
// those linked before there was evidence, not yet verified, and those
// dropped. A slop-bot from before reported every link it had into the
// ticket's workflow row, so a PR the row names that is one of these isn't
// the ticket's on the row's word.
func (s *Reviews) Unproven(ctx context.Context, ticket ident.TicketID) (map[string]bool, error) {
	var urls []string
	err := s.db.Reader().NewRaw("SELECT url FROM reviews WHERE ticket_id = ? AND verified = 0 AND url <> '' "+
		"UNION SELECT url FROM dropped_reviews WHERE ticket_id = ?", string(ticket), string(ticket)).Scan(ctx, &urls)
	if err != nil {
		return nil, fmt.Errorf("state: reading ticket %s's unproven reviews: %w", ticket, err)
	}
	out := make(map[string]bool, len(urls))
	for _, u := range urls {
		out[u] = true
	}
	return out, nil
}

// DroppedReview is a review link dropped as not its ticket's.
type DroppedReview struct {
	Review
	Why       string
	DroppedAt time.Time
}

type droppedReviewRow struct {
	bun.BaseModel `bun:"table:dropped_reviews"`

	Ticket    string `bun:"ticket_id,pk"`
	Repo      string `bun:"repo,pk"`
	URL       string `bun:"url,pk"`
	Number    int    `bun:"number"`
	Branch    string `bun:"branch"`
	Why       string `bun:"why"`
	DroppedAt int64  `bun:"dropped_at"`
}

// Drop forgets r as its ticket's review, if it still is, and keeps it, with
// why, among the dropped. False when the link had changed meanwhile.
func (s *Reviews) Drop(ctx context.Context, r *Review, why string) (bool, error) {
	var dropped bool
	err := s.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		res, err := tx.NewDelete().Model((*reviewRow)(nil)).Where("ticket_id = ?", string(r.Ticket)).
			Where("repo = ?", r.Repo).Where("url = ?", r.URL).Where("verified = 0").Exec(ctx)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return err
		}
		dropped = true
		row := &droppedReviewRow{Ticket: string(r.Ticket), Repo: r.Repo, URL: r.URL, Number: r.Number, Branch: r.Branch,
			Why: why, DroppedAt: ms.Encode(s.clock.Now())}
		_, err = tx.NewInsert().Model(row).On("CONFLICT DO UPDATE").Set("why = EXCLUDED.why, dropped_at = EXCLUDED.dropped_at").Exec(ctx)
		return err
	})
	if err != nil {
		return false, fmt.Errorf("state: dropping ticket %s's review %s: %w", r.Ticket, r.URL, err)
	}
	return dropped, nil
}

// Dropped is every dropped review link, in ticket then repo order.
func (s *Reviews) Dropped(ctx context.Context) ([]DroppedReview, error) {
	var rows []droppedReviewRow
	if err := s.db.Reader().NewSelect().Model(&rows).Order("ticket_id", "repo", "url").Scan(ctx); err != nil {
		return nil, fmt.Errorf("state: reading dropped reviews: %w", err)
	}
	out := make([]DroppedReview, 0, len(rows))
	for _, r := range rows {
		out = append(out, DroppedReview{
			Review: Review{Ticket: ident.TicketID(r.Ticket), Repo: r.Repo, URL: r.URL, Number: r.Number, Branch: r.Branch},
			Why:    r.Why, DroppedAt: ms.Decode(r.DroppedAt),
		})
	}
	return out, nil
}
