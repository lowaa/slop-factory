package artifact

import (
	"context"
	"io"

	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

type Revision struct {
	ID        string
	Series    string
	Revision  int64
	Ticket    string
	Agent     string
	Repo      string
	Title     string
	Size      int64
	SHA256    string `bun:"sha256"`
	CreatedMS int64  `bun:"created_ms"`
}

// Allocate numbers only at commit, in completion order. The first ID
// names the series even when a successor agent publishes the next revision.
func (s *Store) publish(ctx context.Context, r *Revision) error {
	return s.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		found, err := sqlitex.ScanOne(ctx, tx.NewRaw(`SELECT series, revision FROM revisions
			WHERE ticket = ? AND repo = ? AND title = ? ORDER BY revision DESC LIMIT 1`, r.Ticket, r.Repo, r.Title), &r.Series, &r.Revision)
		if err != nil {
			return err
		}
		if !found {
			r.Series = r.ID
		}
		r.Revision++
		r.CreatedMS = s.opts.Clock.Now().UnixMilli()
		if _, err = tx.NewRaw("UPDATE objects SET sha256=? WHERE id=?", r.SHA256, r.ID).Exec(ctx); err != nil {
			return err
		}
		_, err = tx.NewRaw(`INSERT INTO revisions (id,series,revision,ticket,agent,repo,title,created_ms)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, r.ID, r.Series, r.Revision, r.Ticket, r.Agent, r.Repo, r.Title, r.CreatedMS).Exec(ctx)
		return err
	})
}

const metadata = "SELECT r.*, o.size, o.sha256 FROM revisions r JOIN objects o ON r.id=o.id "

func (s *Store) List(ctx context.Context, by ident.Principal, ticket string) ([]Revision, error) {
	if !by.Valid() || (!by.IsUser() && string(by.Ticket) != ticket) {
		return nil, ErrScope
	}
	rows := []Revision{}
	err := s.db.Reader().NewRaw(metadata+"WHERE r.ticket=? ORDER BY r.rowid", ticket).Scan(ctx, &rows)
	return rows, err
}

func (s *Store) Show(ctx context.Context, by ident.Principal, id string) (*Revision, error) {
	var r Revision
	found, err := sqlitex.ScanOne(ctx, s.db.Reader().NewRaw(metadata+"WHERE r.id=?", id), &r)
	if err != nil {
		return nil, err
	}
	if !found || !by.Valid() || (!by.IsUser() && string(by.Ticket) != r.Ticket) {
		return nil, ErrMissing
	}
	return &r, nil
}

func (s *Store) Get(ctx context.Context, by ident.Principal, id string) (*Revision, io.ReadCloser, error) {
	if !by.IsUser() || !by.Valid() {
		return nil, nil, ErrScope
	}
	r, err := s.Show(ctx, by, id)
	if err != nil {
		return nil, nil, err
	}
	body, err := s.objects.Get(ctx, r.ID)
	return r, body, err
}
