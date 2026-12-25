package sqlitex

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"

	"github.com/lowaa/go-server-kit/fsx"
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
	// VACUUM INTO takes an existing file only if it is empty, as ReplaceFile's is.
	return fsx.ReplaceFile(dst, 0o600, func(tmp *os.File) error {
		return vacuumInto(ctx, src, tmp.Name())
	})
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
	return withFile(u.String(), read)
}
