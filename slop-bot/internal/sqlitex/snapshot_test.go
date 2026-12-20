package sqlitex_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex"
	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex/sqlitextest"
)

func widgets(t *testing.T, path string) int {
	t.Helper()
	db, err := open(t, path, migrations(t))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	var n int
	require.NoError(t, db.Reader().NewRaw("SELECT count(*) FROM widgets").Scan(context.Background(), &n))
	return n
}

// The copy holds what a daemon still has open committed, WAL and all, and
// replaces an older snapshot.
func TestSnapshotCopiesAnOpenDatabase(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "x.db"), filepath.Join(dir, "x.db.prev")
	require.NoError(t, os.WriteFile(dst, []byte("an older snapshot"), 0o600))
	db, err := open(t, src, migrations(t))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	require.NoError(t, sqlitextest.Exec(t, db, "INSERT INTO widgets (name) VALUES ('a'), ('b')"))
	require.FileExists(t, src+"-wal", "the rows are still in the WAL")

	require.NoError(t, sqlitex.Snapshot(context.Background(), src, dst))
	require.NoError(t, sqlitextest.Exec(t, db, "INSERT INTO widgets (name) VALUES ('after')"))

	info, err := os.Stat(dst)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	assert.Equal(t, 2, widgets(t, dst))
	assert.NoFileExists(t, dst+"-wal", "the copy is a single file")
}

func TestSnapshotOfAMissingDatabaseCreatesNothing(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	src := filepath.Join(dir, "x.db")
	err := sqlitex.Snapshot(context.Background(), src, src+".prev")
	require.ErrorIs(t, err, os.ErrNotExist)
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, entries)
}

// A snapshot that fails leaves the last one as it was, and no temp file.
func TestAFailedSnapshotLeavesThePreviousOne(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "x.db"), filepath.Join(dir, "x.db.prev")
	require.NoError(t, os.WriteFile(src, []byte("not a database, but long enough to have a header to read"), 0o600))
	require.NoError(t, os.WriteFile(dst, []byte("the last snapshot"), 0o600))

	require.Error(t, sqlitex.Snapshot(context.Background(), src, dst))
	got, err := os.ReadFile(dst) // #nosec G304 -- the test's temp dir
	require.NoError(t, err)
	assert.Equal(t, "the last snapshot", string(got))
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Len(t, entries, 2)
}

// A daemon that died leaves its WAL, holding commits the file doesn't, and
// no shared-memory index: the copy still holds them.
func TestSnapshotRecoversACrashedDatabasesWAL(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	live, src := filepath.Join(dir, "live.db"), filepath.Join(dir, "x.db")
	db, err := open(t, live, migrations(t))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	require.NoError(t, sqlitextest.Exec(t, db, "INSERT INTO widgets (name) VALUES ('a')"))
	for _, suffix := range []string{"", "-wal"} {
		b, err := os.ReadFile(live + suffix) // #nosec G304 -- the test's temp dir
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(src+suffix, b, 0o600))
	}

	require.NoError(t, sqlitex.Snapshot(context.Background(), src, src+".prev"))
	assert.Equal(t, 1, widgets(t, src+".prev"))
}

// Where the copy can't be written, src is left as it was.
func TestSnapshotToAnUnwritablePlaceFails(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	src := filepath.Join(dir, "x.db")
	db, err := open(t, src, migrations(t))
	require.NoError(t, err)
	require.NoError(t, db.Close())
	inUse := filepath.Join(dir, "in-use")
	require.NoError(t, os.MkdirAll(filepath.Join(inUse, "child"), 0o700))

	for name, dst := range map[string]string{
		"no such directory":     filepath.Join(dir, "missing", "x.db.prev"),
		"a non-empty directory": inUse,
	} {
		assert.Error(t, sqlitex.Snapshot(context.Background(), src, dst), name)
	}
	assert.Equal(t, 0, widgets(t, src))
	assert.DirExists(t, filepath.Join(inUse, "child"))
}

func TestReadFileRefusesWrites(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "existing.db")
	db, err := open(t, path, migrations(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	err = sqlitex.ReadFile(t.Context(), path, func(ctx context.Context, q sqlitex.Q) error {
		_, err := q.NewRaw("DROP TABLE widgets").Exec(ctx)
		return err
	})
	require.ErrorContains(t, err, "readonly")
}

func TestWriteFileNeverCreatesOrPartiallyCommits(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "other?#.db")
	change := func(ctx context.Context, q sqlitex.Q) error {
		_, err := q.NewRaw("INSERT INTO widgets(name) VALUES ('pending')").Exec(ctx)
		require.NoError(t, err)
		_, err = q.NewRaw("INSERT INTO parts(widget_id) VALUES (999)").Exec(ctx)
		return err
	}
	require.Error(t, sqlitex.WriteFile(t.Context(), path, change))
	assert.NoFileExists(t, path)
	assert.Zero(t, widgets(t, path))
	require.ErrorContains(t, sqlitex.WriteFile(t.Context(), path, change), "FOREIGN KEY")
	assert.Zero(t, widgets(t, path))
}
