package sqlitex_test

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/sqlitex/sqlitextest"
)

//go:embed testdata/migrations/*.sql
var migrationFiles embed.FS

func migrations(t *testing.T) fs.FS {
	t.Helper()
	sub, err := fs.Sub(migrationFiles, "testdata/migrations")
	require.NoError(t, err)
	return sub
}

func open(t *testing.T, path string, m fs.FS) (*sqlitex.DB, error) {
	t.Helper()
	return sqlitex.Open(context.Background(), &sqlitex.Options{
		Path: path, Migrations: m, Logger: slog.New(slog.DiscardHandler),
	})
}

func TestOpenMigratesAndCreatesTheDirectory(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "nested", "dir", "x.db")
	db, err := open(t, path, migrations(t))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	require.NoError(t, sqlitextest.Exec(t, db, "INSERT INTO widgets (name) VALUES (?)", "a"))
}

func TestForeignKeysAreEnforcedOnEveryConnection(t *testing.T) {
	t.Parallel()
	db := sqlitextest.Open(t, migrations(t))
	ctx := context.Background()

	// Several reads at once, so the read pool opens several connections:
	// the pragma is checked beyond the first one it opened.
	var fks [8]int
	var wg sync.WaitGroup
	for i := range fks {
		wg.Go(func() {
			_ = db.Read(ctx, func(ctx context.Context, q sqlitex.Q) error {
				return q.NewRaw("PRAGMA foreign_keys").Scan(ctx, &fks[i])
			})
		})
	}
	wg.Wait()
	for _, fk := range fks {
		assert.Equal(t, 1, fk)
	}
	errs := make([]error, 8)
	for i := range errs {
		wg.Go(func() {
			errs[i] = sqlitextest.Exec(t, db, "INSERT INTO parts (widget_id) VALUES (?)", 999)
		})
	}
	wg.Wait()
	for _, err := range errs {
		assert.ErrorContains(t, err, "FOREIGN KEY")
	}
}

func TestOpenRefusesANewerSchema(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "x.db")
	newer := fstest.MapFS{
		"00001_widgets.sql": {Data: mustRead(t, "testdata/migrations/00001_widgets.sql")},
		"00002_more.sql":    {Data: []byte("-- +goose Up\nCREATE TABLE more (id INTEGER);\n-- +goose Down\nDROP TABLE more;\n")},
	}
	db, err := open(t, path, newer)
	require.NoError(t, err)
	require.NoError(t, db.Close())

	_, err = open(t, path, migrations(t))
	assert.ErrorIs(t, err, sqlitex.ErrNewerSchema)
}

func TestOpenAppliesOnlyPendingMigrations(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "x.db")
	db, err := open(t, path, migrations(t))
	require.NoError(t, err)
	require.NoError(t, sqlitextest.Exec(t, db, "INSERT INTO widgets (name) VALUES ('kept')"))
	require.NoError(t, db.Close())

	db, err = open(t, path, migrations(t))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	var n int
	require.NoError(t, db.Reader().NewRaw("SELECT count(*) FROM widgets").Scan(context.Background(), &n))
	assert.Equal(t, 1, n)
}

func TestConcurrentWriteTransactionsQueueRatherThanFail(t *testing.T) {
	t.Parallel()
	db := sqlitextest.Open(t, migrations(t))
	ctx := context.Background()

	var wg sync.WaitGroup
	errs := make([]error, 16)
	for i := range errs {
		wg.Go(func() {
			errs[i] = db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
				var n int
				if err := tx.NewRaw("SELECT count(*) FROM widgets").Scan(ctx, &n); err != nil {
					return err
				}
				_, err := tx.NewRaw("INSERT INTO widgets (name) VALUES (?)", nameFor(i, n)).Exec(ctx)
				return err
			})
		})
	}
	wg.Wait()
	for _, err := range errs {
		require.NoError(t, err)
	}

	// Each transaction counted the rows before its own insert, so they ran
	// one after another exactly when the counts are 0..15 each once.
	var names []string
	require.NoError(t, db.Reader().NewRaw("SELECT name FROM widgets").Scan(ctx, &names))
	require.Len(t, names, len(errs), "every writer's row is there")
	want := make([]string, len(errs))
	got := make([]string, len(names))
	for i := range errs {
		want[i] = fmt.Sprint(i)
	}
	for i, name := range names {
		_, n, _ := strings.Cut(name, "-")
		got[i] = n
	}
	assert.ElementsMatch(t, want, got, "each saw the rows of those before it, and none the same")
}

// A write transaction queues behind another here, rather than at SQLite's
// lock, where under load it could wait out busy_timeout and fail.
func TestAWriteTransactionQueuesBehindAnother(t *testing.T) {
	t.Parallel()
	queued := make(chan struct{})
	db := sqlitextest.Open(t, migrations(t), func(o *sqlitex.Options) { o.OnWriteQueued = func() { close(queued) } })
	// A safety net, never a synchronisation.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	release, inFirst := make(chan struct{}), make(chan struct{})
	first := make(chan error, 1)
	go func() {
		first <- db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
			if _, err := tx.NewRaw("INSERT INTO widgets (name) VALUES ('first')").Exec(ctx); err != nil {
				return err
			}
			close(inFirst)
			<-release
			return nil
		})
	}()
	<-inFirst
	second := make(chan error, 1)
	go func() {
		second <- db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
			_, err := tx.NewRaw("INSERT INTO widgets (name) VALUES ('second')").Exec(ctx)
			return err
		})
	}()
	select {
	case <-queued:
	case <-ctx.Done():
		require.FailNow(t, "the second write never queued")
	}
	// A read doesn't queue: it reads beside the writer.
	require.NoError(t, db.Read(ctx, func(ctx context.Context, q sqlitex.Q) error {
		var n int
		return q.NewRaw("SELECT count(*) FROM widgets").Scan(ctx, &n)
	}))
	close(release)
	require.NoError(t, <-first)
	require.NoError(t, <-second)
	var names []string
	require.NoError(t, db.Reader().NewRaw("SELECT name FROM widgets ORDER BY id").Scan(ctx, &names))
	assert.Equal(t, []string{"first", "second"}, names)
}

func TestAQueuedWriteEndsWithItsContext(t *testing.T) {
	t.Parallel()
	db := sqlitextest.Open(t, migrations(t))
	ctx := context.Background()
	release, inFirst := make(chan struct{}), make(chan struct{})
	first := make(chan error, 1)
	go func() {
		first <- db.Write(ctx, func(context.Context, *sqlitex.Tx) error {
			close(inFirst)
			<-release
			return nil
		})
	}()
	<-inFirst
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	err := db.Write(cancelled, func(context.Context, *sqlitex.Tx) error { return nil })
	require.ErrorIs(t, err, context.Canceled)
	close(release)
	require.NoError(t, <-first)
}

func TestOpenValidatesOptions(t *testing.T) {
	t.Parallel()
	_, err := sqlitex.Open(context.Background(), &sqlitex.Options{Path: "x"})
	assert.Error(t, err)
}

func TestOpenFailures(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	require.NoError(t, os.WriteFile(file, []byte("text, and enough of it that SQLite reads a header"), 0o600))
	_, err := open(t, filepath.Join(file, "x", "y.db"), migrations(t))
	require.ErrorContains(t, err, "creating")
	_, err = open(t, file, migrations(t))
	require.ErrorContains(t, err, "reading schema version")
	_, err = open(t, filepath.Join(dir, "a.db"), fstest.MapFS{"nothing.txt": {}})
	require.ErrorContains(t, err, "loading migrations")
	_, err = open(t, filepath.Join(dir, "b.db"), fstest.MapFS{"00001_bad.sql": {Data: []byte("-- +goose Up\nCREATE NONSENSE;\n")}})
	require.ErrorContains(t, err, "migrating")
}

func mustRead(t *testing.T, name string) []byte {
	t.Helper()
	b, err := migrationFiles.ReadFile(name)
	require.NoError(t, err)
	return b
}

// The path goes into a file: URI, where ?, # and %XX mean something: a
// home directory holding them must still open the file named, with the
// pragmas applied.
func TestAPathWithURICharactersOpensThatFile(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "a#b?c%20d e")
	path := filepath.Join(dir, "x.db")
	db, err := open(t, path, migrations(t))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	var fk int
	require.NoError(t, db.Reader().NewRaw("PRAGMA foreign_keys").Scan(context.Background(), &fk))
	assert.Equal(t, 1, fk, "the pragmas weren't lost to the path")
	assert.FileExists(t, path)
	entries, err := os.ReadDir(filepath.Dir(dir))
	require.NoError(t, err)
	assert.Len(t, entries, 1, "nothing opened beside it, at a truncated path")
}

func TestDurableSetsSynchronousFull(t *testing.T) {
	t.Parallel()
	for durable, want := range map[bool]int{false: 1, true: 2} { // NORMAL=1, FULL=2
		db, err := sqlitex.Open(context.Background(), &sqlitex.Options{
			Path: filepath.Join(t.TempDir(), "x.db"), Migrations: migrations(t),
			Logger: slog.New(slog.DiscardHandler), Durable: durable,
		})
		require.NoError(t, err)
		var got int
		require.NoError(t, db.Reader().NewRaw("PRAGMA synchronous").Scan(context.Background(), &got))
		assert.Equal(t, want, got, "durable=%v", durable)
		require.NoError(t, db.Close())
	}
}

// The read pool can't write, so a write can't slip past the queue through
// it.
func TestReadsCannotWrite(t *testing.T) {
	t.Parallel()
	db := sqlitextest.Open(t, migrations(t))
	ctx := context.Background()
	_, err := db.Reader().NewRaw("INSERT INTO widgets (name) VALUES ('x')").Exec(ctx)
	require.ErrorContains(t, err, "readonly")
	err = db.Read(ctx, func(ctx context.Context, q sqlitex.Q) error {
		_, err := q.NewRaw("INSERT INTO widgets (name) VALUES ('y')").Exec(ctx)
		return err
	})
	require.ErrorContains(t, err, "readonly")
	var n int
	require.NoError(t, db.Reader().NewRaw("SELECT count(*) FROM widgets").Scan(ctx, &n))
	assert.Zero(t, n)
}

// A Write inside a Write on the same DB would wait for itself; it fails
// instead, and the outer one can carry on.
func TestANestedWriteIsAnError(t *testing.T) {
	t.Parallel()
	db := sqlitextest.Open(t, migrations(t))
	ctx := context.Background()
	var inner error
	err := db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		inner = db.Write(ctx, func(context.Context, *sqlitex.Tx) error { return nil })
		_, err := tx.NewRaw("INSERT INTO widgets (name) VALUES ('outer')").Exec(ctx)
		return err
	})
	require.NoError(t, err)
	require.ErrorIs(t, inner, sqlitex.ErrNestedWrite)

	// Another database's write inside it isn't nested.
	other := sqlitextest.Open(t, migrations(t))
	require.NoError(t, db.Write(ctx, func(ctx context.Context, _ *sqlitex.Tx) error {
		return other.Write(ctx, func(context.Context, *sqlitex.Tx) error { return nil })
	}))
}

func TestAfterCommitRunsOnlyOnceCommitted(t *testing.T) {
	t.Parallel()
	db := sqlitextest.Open(t, migrations(t))
	ctx := context.Background()
	var seen []int
	require.NoError(t, db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		tx.AfterCommit(func() {
			// Committed by now: another connection sees the row.
			var n int
			if err := db.Reader().NewRaw("SELECT count(*) FROM widgets").Scan(ctx, &n); err == nil {
				seen = append(seen, n)
			}
		})
		_, err := tx.NewRaw("INSERT INTO widgets (name) VALUES ('a')").Exec(ctx)
		return err
	}))
	assert.Equal(t, []int{1}, seen)

	err := db.Write(ctx, func(_ context.Context, tx *sqlitex.Tx) error {
		tx.AfterCommit(func() { seen = append(seen, -1) })
		return assert.AnError
	})
	require.ErrorIs(t, err, assert.AnError)
	assert.Equal(t, []int{1}, seen, "a rolled back write ran its AfterCommit")
}
