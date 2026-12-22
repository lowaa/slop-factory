package local

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"syscall"

	"github.com/lowaa/go-server-kit/clock"

	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// ErrInUse is a database file a server has open.
var ErrInUse = errors.New("local: a server is using this database")

// Lock marks path as in use until it is closed, however the process ends:
// two servers over one file wouldn't hear of each other's writes, and a
// restore under a running one would be lost.
func Lock(path string) (io.Closer, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600) // #nosec G304 -- the operator's own database path
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, fmt.Errorf("%w: %s", ErrInUse, path)
		}
		return nil, fmt.Errorf("local: locking %s: %w", path, err)
	}
	return f, nil
}

// Restore says what to restore, and where.
type Restore struct {
	// From is a backup (sqlitex.Snapshot), or any tickets.db.
	From string
	// To is the server's database. It needn't exist.
	To     string
	Logger *slog.Logger
	Clock  clock.Clock
}

// Run puts From in To's place, and returns where it set aside the database
// that was there, blank when there was none. It is refused while a server
// uses To.
//
// The restored feed gets a new identity, so every machine's cursor is
// refused and it starts the feed again: a cursor from after the backup
// would otherwise skip whatever is written next under the same seqs. And
// the tokens are those of the database replaced, not the backup's: one
// revoked since the backup must stay revoked.
func (r *Restore) Run(ctx context.Context) (aside string, err error) {
	lock, err := Lock(r.To)
	if err != nil {
		return "", err
	}
	defer func() { _ = lock.Close() }()
	if err := check(ctx, r.From); err != nil {
		return "", fmt.Errorf("local: %s can't be restored: %w", r.From, err)
	}
	// Made ready beside To, so nothing is touched until it is whole.
	fresh := r.To + ".restoring"
	defer func() { _ = removeDB(fresh) }()
	if err := errors.Join(removeDB(fresh), sqlitex.Snapshot(ctx, r.From, fresh)); err != nil {
		return "", err
	}
	tokens, replacing, err := r.tokens(ctx)
	if err != nil {
		return "", err
	}
	if err := r.prepare(ctx, fresh, tokens, replacing); err != nil {
		return "", err
	}
	if replacing {
		aside = r.To + ".before-restore-" + r.Clock.Now().UTC().Format("20060102T150405.000000000Z")
		if err := renameDB(r.To, aside); err != nil {
			return "", err
		}
	}
	return aside, os.Rename(fresh, r.To)
}

// tokens is what the database being replaced has.
func (r *Restore) tokens(ctx context.Context) (rows []tokenRow, replacing bool, err error) {
	if _, err := os.Stat(r.To); errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	err = sqlitex.ReadFile(ctx, r.To, func(ctx context.Context, q sqlitex.Q) error {
		var has bool
		if err := q.NewRaw("SELECT EXISTS (SELECT 1 FROM sqlite_master WHERE name = 'machine_tokens')").Scan(ctx, &has); err != nil || !has {
			return err
		}
		return q.NewSelect().Model(&rows).Order("id").Scan(ctx)
	})
	if err != nil {
		return nil, true, fmt.Errorf("local: reading the tokens of %s: %w", r.To, err)
	}
	return rows, true, nil
}

func (r *Restore) prepare(ctx context.Context, path string, tokens []tokenRow, replacing bool) error {
	s, err := Open(ctx, &Options{Path: path, Logger: r.Logger, Clock: r.Clock})
	if err != nil {
		return err
	}
	err = s.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		for _, q := range []string{
			"UPDATE feed_identity SET epoch = lower(hex(randomblob(8)))",
			"DELETE FROM machine_cursors",
		} {
			if _, err := tx.NewRaw(q).Exec(ctx); err != nil {
				return err
			}
		}
		if !replacing {
			return nil
		}
		if _, err := tx.NewRaw("DELETE FROM machine_tokens").Exec(ctx); err != nil || len(tokens) == 0 {
			return err
		}
		_, err := tx.NewInsert().Model(&tokens).Exec(ctx)
		return err
	})
	return errors.Join(err, s.Close())
}

// check refuses a file that isn't a whole tickets database.
func check(ctx context.Context, path string) error {
	if _, err := os.Stat(path); err != nil {
		return err
	}
	return sqlitex.ReadFile(ctx, path, func(ctx context.Context, q sqlitex.Q) error {
		var found string
		if err := q.NewRaw("PRAGMA integrity_check(1)").Scan(ctx, &found); err != nil {
			return err
		}
		if found != "ok" {
			return fmt.Errorf("%w: it is damaged: %s", tickets.ErrInvalid, found)
		}
		var has int
		if err := q.NewRaw("SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name IN ('tickets', 'events')").Scan(ctx, &has); err != nil {
			return err
		}
		if has != 2 {
			return fmt.Errorf("%w: it isn't a tickets database", tickets.ErrInvalid)
		}
		return nil
	})
}

// A database is its file and, while its last writes aren't folded in, two
// more beside it.
var dbSuffixes = []string{"-wal", "-shm", ""}

func removeDB(path string) error {
	for _, suffix := range dbSuffixes {
		if err := os.Remove(path + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func renameDB(from, to string) error {
	for _, suffix := range dbSuffixes {
		if err := os.Rename(from+suffix, to+suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}
