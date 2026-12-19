package sqlitex

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
)

// Snapshot writes a consistent copy of the database at src to dst, which it
// replaces, without migrating src or blocking its writers: VACUUM INTO reads
// one WAL snapshot, so a daemon writing meanwhile neither waits nor tears
// the copy. The copy is a single file, its WAL folded in, readable only by
// this user (it holds what src does). It is written beside dst and renamed
// over it, so a failure leaves dst as it was, never half-written.
func Snapshot(ctx context.Context, src, dst string) error {
	if err := snapshot(ctx, src, dst); err != nil {
		return fmt.Errorf("sqlitex: snapshotting %s: %w", src, err)
	}
	return nil
}

func snapshot(ctx context.Context, src, dst string) error {
	// Checked first: opening a missing file would create it.
	if _, err := os.Stat(src); err != nil {
		return err
	}
	// VACUUM INTO takes an empty file, and CreateTemp's is 0600. It stays
	// open to be synced once VACUUM INTO has written it.
	tmp, err := os.CreateTemp(filepath.Dir(dst), "."+filepath.Base(dst)+".tmp-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := errors.Join(vacuumInto(ctx, src, tmp.Name()), tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), dst); err != nil {
		return err
	}
	// The rename survives a crash only once the directory is on disk; a
	// failure here leaves a good copy, so it isn't one.
	if dir, err := os.Open(filepath.Dir(dst)); err == nil { // #nosec G304 -- dst's directory
		_ = dir.Sync()
		_ = dir.Close()
	}
	return nil
}

func vacuumInto(ctx context.Context, src, dst string) error {
	return withExisting(src, func(db *sql.DB) error {
		_, err := db.ExecContext(ctx, "VACUUM INTO ?", dst)
		return err
	})
}

func withExisting(src string, read func(*sql.DB) error) error {
	// Read-only, and none of Open's pragmas or migrations: the snapshot is
	// of the file as it is, whichever binary's schema it holds.
	q := url.Values{}
	q.Set("mode", "ro")
	q.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", busyTimeoutMillis))
	u := url.URL{Scheme: "file", Path: src, RawQuery: q.Encode()}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return err
	}
	return errors.Join(read(db), db.Close())
}
