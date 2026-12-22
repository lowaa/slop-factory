package local

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/uptrace/bun"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// ErrNoToken is a token that doesn't exist, or is revoked.
var ErrNoToken = errors.New("local: no such token")

// Token is a machine's credential, without its secret.
type Token struct {
	ID      int64
	User    tickets.UserID
	Machine ident.MachineID
	// Name is what people call the machine.
	Name      string
	CreatedAt time.Time
	// RevokedAt is zero while the token is live.
	RevokedAt time.Time
	// Behind is how many of the feed's events its machine hasn't handled;
	// nil before it first follows the feed.
	Behind *int64
}

type tokenRow struct {
	bun.BaseModel `bun:"table:machine_tokens"`

	ID        int64  `bun:"id,pk,autoincrement"`
	Hash      string `bun:"hash"`
	UserID    string `bun:"user_id"`
	Machine   string `bun:"machine"`
	Name      string `bun:"name"`
	CreatedAt int64  `bun:"created_at"`
	RevokedAt *int64 `bun:"revoked_at"`
}

func (r *tokenRow) toToken() *Token {
	t := &Token{
		ID: r.ID, User: tickets.UserID(r.UserID), Machine: ident.MachineID(r.Machine), Name: r.Name,
		CreatedAt: sqlitex.Nanos.Decode(r.CreatedAt),
	}
	if r.RevokedAt != nil {
		t.RevokedAt = sqlitex.Nanos.Decode(*r.RevokedAt)
	}
	return t
}

// AddToken records a credential for t's user, machine and name, by its
// secret's hash. A machine may have several, to replace one without a gap,
// but all for one user: its claims don't say whose they are.
func (s *System) AddToken(ctx context.Context, t *Token, hash string) (*Token, error) {
	row := &tokenRow{Hash: hash, UserID: strings.TrimSpace(string(t.User)), Machine: strings.TrimSpace(string(t.Machine)),
		Name: strings.TrimSpace(t.Name), CreatedAt: s.now()}
	if row.UserID == "" || row.Machine == "" || hash == "" {
		return nil, fmt.Errorf("%w: a token needs a user and a machine", tickets.ErrInvalid)
	}
	err := s.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		other, err := tx.NewSelect().Model((*tokenRow)(nil)).
			Where("machine = ? AND user_id <> ? AND revoked_at IS NULL", row.Machine, row.UserID).Exists(ctx)
		if err != nil {
			return fmt.Errorf("local: reading the machine's tokens: %w", err)
		}
		if other {
			return fmt.Errorf("%w: machine %s has a token for another user", tickets.ErrInvalid, row.Machine)
		}
		if _, err := tx.NewInsert().Model(row).Exec(ctx); err != nil {
			return fmt.Errorf("local: adding a token: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return row.toToken(), nil
}

// Tokens is every token, revoked ones too, oldest first.
func (s *System) Tokens(ctx context.Context) ([]*Token, error) {
	var out []*Token
	err := s.read(ctx, func(ctx context.Context, q sqlitex.Q) error {
		last, err := feedEnd(ctx, q)
		if err != nil {
			return err
		}
		var rows []struct {
			tokenRow `bun:",extend"`
			Handled  *int64 `bun:"handled"`
		}
		err = q.NewRaw("SELECT t.*, c.seq AS handled FROM machine_tokens t LEFT JOIN machine_cursors c ON c.machine = t.machine ORDER BY t.id").Scan(ctx, &rows)
		if err != nil {
			return fmt.Errorf("local: listing tokens: %w", err)
		}
		for i := range rows {
			t := rows[i].toToken()
			if rows[i].Handled != nil {
				behind := last - *rows[i].Handled
				t.Behind = &behind
			}
			out = append(out, t)
		}
		return nil
	})
	return out, err
}

// RevokeToken ends a live token.
func (s *System) RevokeToken(ctx context.Context, id int64) error {
	return s.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		res, err := tx.NewUpdate().Model((*tokenRow)(nil)).Set("revoked_at = ?", s.now()).
			Where("id = ? AND revoked_at IS NULL", id).Exec(ctx)
		if err != nil {
			return fmt.Errorf("local: revoking token %d: %w", id, err)
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return errors.Join(err, ErrNoToken)
		}
		return nil
	})
}

// LiveToken is the token whose secret has that hash, or ErrNoToken.
func (s *System) LiveToken(ctx context.Context, hash string) (*Token, error) {
	row := &tokenRow{}
	found, err := sqlitex.ScanOne(ctx, s.db.Reader().NewSelect().Model(row).Where("hash = ? AND revoked_at IS NULL", hash))
	if err != nil {
		return nil, fmt.Errorf("local: looking up a token: %w", err)
	}
	if !found {
		return nil, ErrNoToken
	}
	return row.toToken(), nil
}
