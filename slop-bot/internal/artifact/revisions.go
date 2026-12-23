package artifact

import (
	"context"
	"io"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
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
		r.CreatedMS = s.opts.Clock.Now().UnixMilli()
		if _, err := tx.NewRaw("UPDATE objects SET sha256=? WHERE id=?", r.SHA256, r.ID).Exec(ctx); err != nil {
			return err
		}
		if r.Agent == "" {
			r.Series, r.Revision = r.ID, 1
			_, err := tx.NewRaw("INSERT INTO attachments (id,name,ticket,created_ms) VALUES (?,?,?,?)", r.ID, r.Title, r.Ticket, r.CreatedMS).Exec(ctx)
			return err
		}
		found, err := sqlitex.ScanOne(ctx, tx.NewRaw(`SELECT series, revision FROM revisions
			WHERE ticket = ? AND repo = ? AND title = ? ORDER BY revision DESC LIMIT 1`, r.Ticket, r.Repo, r.Title), &r.Series, &r.Revision)
		if err != nil {
			return err
		}
		if !found {
			r.Series = r.ID
		}
		r.Revision++
		_, err = tx.NewRaw(`INSERT INTO revisions (id,series,revision,ticket,agent,repo,title,created_ms)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, r.ID, r.Series, r.Revision, r.Ticket, r.Agent, r.Repo, r.Title, r.CreatedMS).Exec(ctx)
		return err
	})
}

const metadata = `SELECT r.id, r.series, r.revision, r.ticket, r.agent, r.repo,
	r.title, r.created_ms, o.size, o.sha256 FROM revisions r JOIN objects o ON r.id=o.id `

const inputs = `SELECT r.id, r.id AS series, 1 AS revision, r.ticket, '' AS agent, '' AS repo,
	r.name AS title, r.created_ms, o.size, o.sha256 FROM attachments r JOIN objects o ON r.id=o.id `

// Page returns one scope in publication order. A cursor in another scope
// cannot advance the page or reveal where that row sits.
func (s *Store) Page(ctx context.Context, by ident.Principal, ticket, after string) ([]Revision, string, error) {
	if !by.Valid() || !by.IsUser() {
		return nil, "", ErrScope
	}
	const limit = 50
	query := metadata + `WHERE r.ticket=? AND (?='' OR r.rowid > (SELECT rowid FROM revisions WHERE id=? AND ticket=?))`
	args := []any{ticket, after, after, ticket}
	if ticket == "" {
		query = inputs + `WHERE r.ticket='' AND (?='' OR r.rowid > (SELECT rowid FROM attachments WHERE id=? AND ticket=''))`
		args = []any{after, after}
	}
	var rows []Revision
	args = append(args, limit+1)
	err := s.db.Reader().NewRaw(query+" ORDER BY r.rowid LIMIT ?", args...).Scan(ctx, &rows)
	if len(rows) > limit {
		return rows[:limit], rows[limit-1].ID, err
	}
	return rows, "", err
}

func (s *Store) List(ctx context.Context, by ident.Principal, ticket string) ([]Revision, error) {
	if !by.Valid() || (!by.IsUser() && string(by.Ticket) != ticket) {
		return nil, ErrScope
	}
	rows := []Revision{}
	err := s.db.Reader().NewRaw(metadata+"WHERE r.ticket=? ORDER BY r.rowid", ticket).Scan(ctx, &rows)
	return rows, err
}

func (s *Store) Show(ctx context.Context, by ident.Principal, id string) (*Revision, error) {
	return s.lookup(ctx, by, id, nil)
}

func (s *Store) lookup(ctx context.Context, by ident.Principal, id string, ticket *string) (*Revision, error) {
	var r Revision
	query := metadata + "WHERE r.id=?"
	args := []any{id}
	if by.IsUser() {
		query += " UNION ALL " + inputs + "WHERE r.id=?"
		args = append(args, id)
	}
	found, err := sqlitex.ScanOne(ctx, s.db.Reader().NewRaw(query, args...), &r)
	if err != nil {
		return nil, err
	}
	if !found || (ticket != nil && r.Ticket != *ticket) || !by.Valid() || (!by.IsUser() && string(by.Ticket) != r.Ticket) {
		return nil, ErrMissing
	}
	return &r, nil
}

// Reference pins a publication in its original scope. Empty Ticket means
// a private developer attachment and never acts as a wildcard.
type Reference struct {
	ID, Ticket string
}

func (s *Store) Resolve(ctx context.Context, by ident.Principal, ref Reference) (*Revision, error) {
	return s.lookup(ctx, by, ref.ID, &ref.Ticket)
}

func (s *Store) OpenReference(ctx context.Context, by ident.Principal, ref Reference) (*Revision, io.ReadSeekCloser, error) {
	return s.open(ctx, by, ref.ID, &ref.Ticket)
}

func (s *Store) Get(ctx context.Context, by ident.Principal, id string) (*Revision, io.ReadSeekCloser, error) {
	return s.open(ctx, by, id, nil)
}

func (s *Store) open(ctx context.Context, by ident.Principal, id string, ticket *string) (*Revision, io.ReadSeekCloser, error) {
	if !by.IsUser() || !by.Valid() {
		return nil, nil, ErrScope
	}
	r, err := s.lookup(ctx, by, id, ticket)
	if err != nil {
		return nil, nil, err
	}
	body, err := s.objects.Open(ctx, r.ID)
	return r, body, err
}
