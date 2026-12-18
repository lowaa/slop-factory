package state

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/uptrace/bun"

	clock "github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

var (
	// ErrNoDebt is a debt item id the log doesn't have.
	ErrNoDebt = fmt.Errorf("%w: no debt item with that id", ErrNotFound)
	// ErrDebtClosed refuses a change only an open item takes.
	ErrDebtClosed = fmt.Errorf("%w: the debt item is closed", ErrConflict)
	// ErrDebtLinked refuses linking an item another live ticket already
	// pays down.
	ErrDebtLinked = fmt.Errorf("%w: the debt item is already being paid down by another ticket", ErrConflict)
)

// Debt is one item of the tech-debt log.
type Debt struct {
	ID   int64
	Repo string
	// Path is where in the repo, repo-relative; "" for the repo as a whole.
	Path string
	// Line is the line in Path; 0 for none.
	Line int
	Kind string
	Body string
	// RecordedBy is the ticket whose agent recorded it; "" for the user.
	RecordedBy ident.TicketID
	CreatedAt  time.Time
	// Paydown is the live ticket filed to pay it down, if any.
	Paydown ident.TicketID
	// ClosedAt is nil while the item is open.
	ClosedAt    *time.Time
	CloseReason string
	// ClosedBy is the ticket that fixed it, if one did.
	ClosedBy ident.TicketID
}

// Open reports whether the item is still open.
func (d *Debt) Open() bool { return d.ClosedAt == nil }

// NewDebt is an item to record.
type NewDebt struct {
	Repo       string
	Path       string
	Line       int
	Kind       string
	Body       string
	RecordedBy ident.TicketID
}

// DebtLike picks, of the open items at a new item's repo and path, the one
// the new item repeats, or nil for none. Add calls it inside its write, so
// two adds of the same item can't both record it.
type DebtLike func(n *NewDebt, open []Debt) *Debt

// DebtQuery narrows List: zero values don't narrow.
type DebtQuery struct {
	Repo string
	// All includes closed items.
	All bool
}

type debtRow struct {
	bun.BaseModel `bun:"table:debt"`

	ID          int64  `bun:"id,pk,autoincrement"`
	Repo        string `bun:"repo"`
	Path        string `bun:"path"`
	Line        int    `bun:"line"`
	Kind        string `bun:"kind"`
	Body        string `bun:"body"`
	RecordedBy  string `bun:"recorded_by"`
	CreatedAt   int64  `bun:"created_at"`
	Paydown     string `bun:"paydown_ticket"`
	ClosedAt    *int64 `bun:"closed_at"`
	CloseReason string `bun:"close_reason"`
	ClosedBy    string `bun:"closed_by_ticket"`
}

func (r *debtRow) debt() Debt {
	return Debt{
		ID: r.ID, Repo: r.Repo, Path: r.Path, Line: r.Line, Kind: r.Kind, Body: r.Body,
		RecordedBy: ident.TicketID(r.RecordedBy), CreatedAt: ms.Decode(r.CreatedAt), Paydown: ident.TicketID(r.Paydown),
		ClosedAt: ms.DecodePtr(r.ClosedAt), CloseReason: r.CloseReason, ClosedBy: ident.TicketID(r.ClosedBy),
	}
}

// Debts is the tech-debt log.
type Debts struct {
	db    *sqlitex.DB
	clock clock.Clock
}

// Add records n, unless like finds an open item at its repo and path that
// it repeats: then that item is returned, with added false.
func (s *Debts) Add(ctx context.Context, n *NewDebt, like DebtLike) (*Debt, bool, error) {
	var out Debt
	var added bool
	err := s.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		var rows []debtRow
		if err := tx.NewSelect().Model(&rows).Where("closed_at IS NULL AND repo = ? AND path = ?", n.Repo, n.Path).
			Order("id").Scan(ctx); err != nil {
			return err
		}
		if dup := like(n, sqlitex.MapRows(rows, (*debtRow).debt)); dup != nil {
			out = *dup
			return nil
		}
		row := &debtRow{
			Repo: n.Repo, Path: n.Path, Line: n.Line, Kind: n.Kind, Body: n.Body, RecordedBy: string(n.RecordedBy),
			CreatedAt: ms.Encode(s.clock.Now()),
		}
		if _, err := tx.NewInsert().Model(row).Exec(ctx); err != nil {
			return err
		}
		out, added = row.debt(), true
		return nil
	})
	if err != nil {
		return nil, false, fmt.Errorf("state: recording a debt item in %s: %w", n.Repo, err)
	}
	return &out, added, nil
}

// Get is item id (ErrNoDebt if there is none).
func (s *Debts) Get(ctx context.Context, id int64) (*Debt, error) {
	d, err := getDebt(ctx, s.db.Reader(), id)
	if err != nil && !errors.Is(err, ErrNoDebt) {
		return nil, fmt.Errorf("state: reading debt item %d: %w", id, err)
	}
	return d, err
}

func getDebt(ctx context.Context, q sqlitex.Q, id int64) (*Debt, error) {
	var row debtRow
	found, err := sqlitex.ScanOne(ctx, q.NewSelect().Model(&row).Where("id = ?", id))
	switch {
	case err != nil:
		return nil, err
	case !found:
		return nil, ErrNoDebt
	}
	d := row.debt()
	return &d, nil
}

// List is the items q selects, oldest first.
func (s *Debts) List(ctx context.Context, q *DebtQuery) ([]Debt, error) {
	var rows []debtRow
	sel := s.db.Reader().NewSelect().Model(&rows).Order("id")
	if !q.All {
		sel = sel.Where("closed_at IS NULL")
	}
	if q.Repo != "" {
		sel = sel.Where("repo = ?", q.Repo)
	}
	if err := sel.Scan(ctx); err != nil {
		return nil, fmt.Errorf("state: listing debt items: %w", err)
	}
	return sqlitex.MapRows(rows, (*debtRow).debt), nil
}

// PaidDownBy is the items ticket pays down, open or closed by it, oldest
// first.
func (s *Debts) PaidDownBy(ctx context.Context, ticket ident.TicketID) ([]Debt, error) {
	var rows []debtRow
	err := s.db.Reader().NewSelect().Model(&rows).Where("paydown_ticket = ? OR closed_by_ticket = ?", string(ticket), string(ticket)).
		Order("id").Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("state: reading ticket %s's debt items: %w", ticket, err)
	}
	return sqlitex.MapRows(rows, (*debtRow).debt), nil
}

// Close closes open item id for reason, fixed by ticket if it isn't "".
func (s *Debts) Close(ctx context.Context, id int64, reason string, ticket ident.TicketID) (*Debt, error) {
	var out *Debt
	err := s.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		d, err := getDebt(ctx, tx, id)
		if err != nil {
			return err
		}
		if !d.Open() {
			return ErrDebtClosed
		}
		at := s.clock.Now()
		if _, err := tx.NewUpdate().Model((*debtRow)(nil)).Where("id = ?", id).
			Set("closed_at = ?", ms.Encode(at)).Set("close_reason = ?", reason).Set("closed_by_ticket = ?", string(ticket)).
			Set("paydown_ticket = ''").Exec(ctx); err != nil {
			return err
		}
		out, err = getDebt(ctx, tx, id)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("state: closing debt item %d: %w", id, err)
	}
	return out, nil
}

// CheckLinkable fails as Link would for ids, without linking them.
func (s *Debts) CheckLinkable(ctx context.Context, ids []int64) error {
	if err := checkLinkable(ctx, s.db.Reader(), ids); err != nil {
		return fmt.Errorf("state: checking debt items: %w", err)
	}
	return nil
}

func checkLinkable(ctx context.Context, q sqlitex.Q, ids []int64) error {
	for _, id := range ids {
		d, err := getDebt(ctx, q, id)
		switch {
		case err != nil:
			return fmt.Errorf("item %d: %w", id, err)
		case !d.Open():
			return fmt.Errorf("item %d: %w", id, ErrDebtClosed)
		case d.Paydown != "":
			return fmt.Errorf("item %d, by ticket %s: %w", id, d.Paydown, ErrDebtLinked)
		}
	}
	return nil
}

// Link records ticket as paying down ids, all or none: each must be open
// and paid down by no other ticket.
func (s *Debts) Link(ctx context.Context, ids []int64, ticket ident.TicketID) error {
	err := s.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		if err := checkLinkable(ctx, tx, ids); err != nil {
			return err
		}
		_, err := tx.NewUpdate().Model((*debtRow)(nil)).Where("id IN (?)", bun.List(ids)).
			Set("paydown_ticket = ?", string(ticket)).Exec(ctx)
		return err
	})
	if err != nil {
		return fmt.Errorf("state: linking debt items to ticket %s: %w", ticket, err)
	}
	return nil
}

// TicketEnded settles the items ticket pays down: done closes them, as
// paid down by it; cancelled leaves them open, for another ticket to take.
// Doing it again changes nothing, so a replayed event is harmless.
func (s *Debts) TicketEnded(ctx context.Context, ticket ident.TicketID, done bool) error {
	err := s.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		up := tx.NewUpdate().Model((*debtRow)(nil)).Where("paydown_ticket = ?", string(ticket)).Set("paydown_ticket = ''")
		if done {
			up = up.Set("closed_at = ?", ms.Encode(s.clock.Now())).
				Set("close_reason = ?", fmt.Sprintf("paid down by ticket %s", ticket)).
				Set("closed_by_ticket = ?", string(ticket))
		}
		_, err := up.Exec(ctx)
		return err
	})
	if err != nil {
		return fmt.Errorf("state: settling ticket %s's debt items: %w", ticket, err)
	}
	return nil
}

// OpenCounts is the number of open items in each repo that has any.
func (s *Debts) OpenCounts(ctx context.Context) (map[string]int, error) {
	var rows []struct {
		Repo string `bun:"repo"`
		N    int    `bun:"n"`
	}
	err := s.db.Reader().NewSelect().Model((*debtRow)(nil)).Column("repo").ColumnExpr("count(*) AS n").
		Where("closed_at IS NULL").Group("repo").Scan(ctx, &rows)
	if err != nil {
		return nil, fmt.Errorf("state: counting open debt items: %w", err)
	}
	out := make(map[string]int, len(rows))
	for _, r := range rows {
		out[r.Repo] = r.N
	}
	return out, nil
}
