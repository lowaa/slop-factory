// Package sqlitextest gives each test a database file of its own, so tests
// against real SQLite can run in parallel.
package sqlitextest

import (
	"context"
	"crypto/sha256"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/sqlitex"
)

// WaitLimit bounds a test's wait for what always comes (an event, a
// channel closing). It only turns a hang into a failure, never synchronises,
// so it is far past what a loaded machine needs: a passing test is no slower
// for it. A timeout the test is about doesn't belong here.
const WaitLimit = 2 * time.Minute

// Open migrates a fresh database under t.TempDir() and closes it when the
// test ends. Each of with adjusts the options first, e.g. to set
// OnWriteQueued.
//
// Each set of migrations is applied once per test binary, to a template
// kept in memory, and every test's file starts as a copy of it: migrating
// costs a schema rebuild or two, which every test paid otherwise. Open
// still runs the migrations over the copy, finding nothing to do.
func Open(t testing.TB, migrations fs.FS, with ...func(*sqlitex.Options)) *sqlitex.DB {
	t.Helper()
	opts := &sqlitex.Options{
		Path:       filepath.Join(t.TempDir(), "test.db"),
		Migrations: migrations,
		Logger:     slog.New(slog.DiscardHandler),
	}
	for _, f := range with {
		f(opts)
	}
	Seed(t, opts.Path, migrations)
	db, err := sqlitex.Open(context.Background(), opts)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// Seed writes path as a database with migrations applied, for a test that
// opens it through its owner's own Open (which then finds nothing to
// migrate) rather than through Open here. path must not exist yet.
func Seed(t testing.TB, path string, migrations fs.FS) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, migrated(t, migrations), 0o600))
}

// Exec runs one statement in its own write transaction, for a test setting
// up or corrupting rows behind a store's back.
func Exec(t testing.TB, db *sqlitex.DB, query string, args ...any) error {
	t.Helper()
	return db.Write(context.Background(), func(ctx context.Context, tx *sqlitex.Tx) error {
		_, err := tx.NewRaw(query, args...).Exec(ctx)
		return err
	})
}

var templates struct {
	mu sync.Mutex
	// byKey holds each migration set's migrated file, by a hash of its
	// files: two fs.FS values for the same embedded set aren't equal.
	byKey map[[sha256.Size]byte][]byte
}

// migrated is migrations applied to an empty database, as the file's
// bytes.
func migrated(t testing.TB, migrations fs.FS) []byte {
	t.Helper()
	key := hashFiles(t, migrations)
	templates.mu.Lock()
	defer templates.mu.Unlock()
	if b, ok := templates.byKey[key]; ok {
		return b
	}
	dir, err := os.MkdirTemp("", "sqlitextest-")
	require.NoError(t, err)
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "template.db")
	db, err := sqlitex.Open(context.Background(), &sqlitex.Options{
		Path: path, Migrations: migrations, Logger: slog.New(slog.DiscardHandler),
	})
	require.NoError(t, err)
	// Closing the last connection checkpoints the WAL into the file, so
	// the file alone holds the whole schema.
	require.NoError(t, db.Close())
	b, err := os.ReadFile(path) // #nosec G304 -- the temp dir made above
	require.NoError(t, err)
	if templates.byKey == nil {
		templates.byKey = map[[sha256.Size]byte][]byte{}
	}
	templates.byKey[key] = b
	return b
}

// hashFiles hashes the migration files at fsys's root, where goose reads
// them.
func hashFiles(t testing.TB, fsys fs.FS) [sha256.Size]byte {
	t.Helper()
	entries, err := fs.ReadDir(fsys, ".")
	require.NoError(t, err)
	h := sha256.New()
	for _, e := range entries {
		b, err := fs.ReadFile(fsys, e.Name())
		require.NoError(t, err)
		_, _ = h.Write([]byte(e.Name() + "\x00"))
		_, _ = h.Write(b)
		_, _ = h.Write([]byte{0})
	}
	var sum [sha256.Size]byte
	copy(sum[:], h.Sum(nil))
	return sum
}
