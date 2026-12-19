package cli

import (
	"bytes"
	"context"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/conversation"
	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/testexec"
	"github.com/lowaa/slop-factory/slop-bot/internal/tickets/local"
)

// schema is one of slop-bot's databases, as the old binary and the new one
// see it: the new carries one migration more.
type schema struct {
	path     string
	old, new fs.FS
}

// withoutLatest is migrations less the newest: the build before it.
func withoutLatest(t *testing.T, migrations fs.FS) fs.FS {
	t.Helper()
	entries, err := fs.ReadDir(migrations, ".")
	require.NoError(t, err)
	var names []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".sql") {
			names = append(names, e.Name())
		}
	}
	require.GreaterOrEqual(t, len(names), 2)
	out := fstest.MapFS{}
	for _, n := range names[:len(names)-1] {
		b, err := fs.ReadFile(migrations, n)
		require.NoError(t, err)
		out[n] = &fstest.MapFile{Data: b}
	}
	return out
}

func (s *schema) open(t *testing.T, path string, m fs.FS) (*sqlitex.DB, error) {
	t.Helper()
	return sqlitex.Open(context.Background(), &sqlitex.Options{Path: path, Migrations: m, Logger: slog.New(slog.DiscardHandler)})
}

func (s *schema) exec(t *testing.T, path string, m fs.FS, q string) {
	t.Helper()
	db, err := s.open(t, path, m)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	require.NoError(t, db.Write(context.Background(), func(ctx context.Context, tx *sqlitex.Tx) error {
		_, err := tx.NewRaw(q).Exec(ctx)
		return err
	}))
}

// titles are the tickets the database at path holds, opened as m.
func (s *schema) titles(t *testing.T, path string, m fs.FS) []string {
	t.Helper()
	db, err := s.open(t, path, m)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	var got []string
	require.NoError(t, db.Reader().NewRaw("SELECT title FROM tickets ORDER BY id").Scan(context.Background(), &got))
	return got
}

func addTicket(id, title string) string {
	return "INSERT INTO tickets (id, title, status, created_at, updated_at) VALUES (" + id + ", '" + title + "', 'open', 1, 1)"
}

type rollbackFixture struct {
	u              *upgradeFixture
	state, tickets *schema
}

// newRollbackFixture is the old build's databases, a ticket in its
// tickets.db.
func newRollbackFixture(t *testing.T) *rollbackFixture {
	t.Helper()
	h := newHarness(t)
	p, err := (&app{deps: h.deps}).paths()
	require.NoError(t, err)
	f := &rollbackFixture{
		u:       newUpgradeFixture(t, h),
		state:   &schema{path: p.StateDB(), new: state.Migrations()},
		tickets: &schema{path: p.TicketsDB(), new: local.Migrations()},
	}
	f.state.old, f.tickets.old = withoutLatest(t, f.state.new), withoutLatest(t, f.tickets.new)
	for _, s := range []*schema{f.state, f.tickets} {
		db, err := s.open(t, s.path, s.old)
		require.NoError(t, err)
		require.NoError(t, db.Close())
	}
	f.tickets.exec(t, f.tickets.path, f.tickets.old, addTicket("1", "before"))
	return f
}

// rollBack runs the rollback the upgrade printed, as the user would.
func (f *rollbackFixture) rollBack(t *testing.T) {
	t.Helper()
	out, err := exec.Command("/bin/sh", "-c", rollback(t, f.u.h.out.String())).CombinedOutput() // #nosec G204 -- the command under test
	require.NoError(t, err, string(out))
}

// After an upgrade whose daemon migrates the databases forward, the old
// binary refuses them; the printed rollback puts back the binary and the
// databases it opens, and keeps what was written since beside them.
func TestUpgradeBuildRollbackRestoresDatabasesTheOldBinaryOpens(t *testing.T) {
	t.Parallel()
	f := newRollbackFixture(t)
	require.Equal(t, 0, f.u.upgrade(t), f.u.h.err.String())
	assert.Contains(t, f.u.h.out.String(), "db:      "+f.tickets.path+", copied to "+f.tickets.path+".prev")

	// The new build's daemon migrates both, and work goes on.
	f.tickets.exec(t, f.tickets.path, f.tickets.new, addTicket("2", "after"))
	db, err := f.state.open(t, f.state.path, f.state.new)
	require.NoError(t, err)
	require.NoError(t, db.Close())
	for _, s := range []*schema{f.state, f.tickets} {
		_, err := s.open(t, s.path, s.old)
		require.ErrorIs(t, err, sqlitex.ErrNewerSchema, "the old binary can't open a migrated %s", s.path)
	}

	f.rollBack(t)

	assert.Equal(t, "old", runs(t, f.u.target))
	db, err = f.state.open(t, f.state.path, f.state.old)
	require.NoError(t, err)
	require.NoError(t, db.Close())
	assert.Equal(t, []string{"before"}, f.tickets.titles(t, f.tickets.path, f.tickets.old))
	assert.Equal(t, []string{"before", "after"},
		f.tickets.titles(t, f.tickets.path+".rolled-back", f.tickets.new), "work since the upgrade is kept aside")
}

// A daemon that died mid-run leaves its WAL beside the database, holding
// writes the file doesn't. The rollback keeps it with the file it belongs
// to, rather than letting SQLite replay it into the restored copy. With the
// service running the binary, it is stopped and started around the swap.
func TestUpgradeBuildRollbackKeepsACrashedDaemonsWAL(t *testing.T) {
	t.Parallel()
	f := newRollbackFixture(t)
	f.u.installed(t)
	require.Equal(t, 0, f.u.upgrade(t, "--no-restart"), f.u.h.err.String())
	cmd := rollback(t, f.u.h.out.String())
	assert.True(t, strings.HasPrefix(cmd, f.u.prev()+" service stop &&"), cmd)
	assert.True(t, strings.HasSuffix(cmd, f.u.target+" service start"), cmd)

	// The crash image: the file and its WAL as they are while a daemon
	// that migrated them and wrote since still has them open.
	live := f.tickets.path + ".live"
	require.NoError(t, os.Rename(f.tickets.path, live))
	db, err := f.tickets.open(t, live, f.tickets.new)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	require.NoError(t, db.Write(context.Background(), func(ctx context.Context, tx *sqlitex.Tx) error {
		_, err := tx.NewRaw(addTicket("2", "after")).Exec(ctx)
		return err
	}))
	for _, suffix := range []string{"", "-wal"} {
		b, err := os.ReadFile(live + suffix) // #nosec G304 -- the test's temp dir
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(f.tickets.path+suffix, b, 0o600))
	}
	require.NoError(t, os.WriteFile(f.tickets.path+".rolled-back-wal", []byte("a stale WAL from an older rollback"), 0o600))

	f.rollBack(t)

	assert.Equal(t, []string{"before"}, f.tickets.titles(t, f.tickets.path, f.tickets.old))
	assert.Equal(t, []string{"before", "after"}, f.tickets.titles(t, f.tickets.path+".rolled-back", f.tickets.new))
}

// A service that won't stop fails the rollback before anything moves, so
// it can be run again once it does.
func TestUpgradeBuildRollbackStopsTheServiceBeforeMovingAnything(t *testing.T) {
	t.Parallel()
	f := newRollbackFixture(t)
	f.u.installed(t)
	require.Equal(t, 0, f.u.upgrade(t, "--no-restart"), f.u.h.err.String())
	cmd := rollback(t, f.u.h.out.String())
	old, err := os.ReadFile(f.u.prev()) // #nosec G304 -- the test's temp dir
	require.NoError(t, err)
	testexec.WriteScript(t, f.u.prev(), "#!/bin/sh\n[ \"$1\" != service ] || exit 1\necho old\n")

	_, err = exec.Command("/bin/sh", "-c", cmd).CombinedOutput() // #nosec G204 -- the command under test
	require.Error(t, err)
	f.u.assertUpgraded(t)
	assert.FileExists(t, f.tickets.path+".prev")
	assert.NoFileExists(t, f.tickets.path+".rolled-back")

	require.NoError(t, os.WriteFile(f.u.prev(), old, 0o700))
	f.rollBack(t)
	assert.Equal(t, "old", runs(t, f.u.target))
}

// A copy that fails part way leaves every copy the last upgrade took, so
// the rollback it printed still pairs its binary with its databases.
func TestUpgradeBuildThatCannotCopyEveryDatabaseKeepsTheLastCopies(t *testing.T) {
	t.Parallel()
	f := newRollbackFixture(t)
	require.Equal(t, 0, f.u.upgrade(t), f.u.h.err.String())
	last, err := os.ReadFile(f.state.path + ".prev")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(f.tickets.path, []byte("not a database, but long enough to have a header"), 0o600))
	f.state.exec(t, f.state.path, f.state.new, "SELECT 1")

	assert.Equal(t, exitFailed, f.u.upgrade(t))
	assert.Contains(t, f.u.h.err.String(), "keeping a copy of the database to roll back to")
	got, err := os.ReadFile(f.state.path + ".prev")
	require.NoError(t, err)
	assert.True(t, bytes.Equal(last, got), "state.db's last copy is kept")
	assert.NoFileExists(t, f.state.path+".prev.new")
}

func TestRollbackRestoresSearchableHistory(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newRollbackFixture(t)
	p, err := (&app{deps: f.u.h.deps}).paths()
	require.NoError(t, err)
	open := func() *conversation.Service {
		s, err := conversation.Open(ctx, p, clock.Real{}, slog.New(slog.DiscardHandler))
		require.NoError(t, err)
		t.Cleanup(func() { _ = s.Close() })
		return s
	}
	s := open()
	scope := conversation.Scope{Kind: conversation.Global}
	c, err := s.Create(ctx, &conversation.New{Scope: scope, Title: "saved", Settings: conversation.Settings{Harness: "fake"}})
	require.NoError(t, err)
	first, _, err := s.Append(ctx, c.ID, &conversation.Send{RequestID: "1", Role: "user", Body: "before"})
	require.NoError(t, err)
	require.NoError(t, s.Close())
	require.Zero(t, f.u.upgrade(t), f.u.h.err.String())
	s = open()
	_, _, err = s.Append(ctx, c.ID, &conversation.Send{RequestID: "2", Role: "user", Body: "after"})
	require.NoError(t, err)
	require.NoError(t, s.Update(ctx, c.ID, &conversation.Change{Archived: new(true)}))
	require.NoError(t, s.Close())
	f.rollBack(t)
	s = open()
	page, err := s.List(ctx, conversation.Filter{Scope: scope, Search: "before"}, nil, 1)
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	restored, err := s.Get(ctx, page.Items[0].ID)
	require.NoError(t, err)
	assert.Equal(t, "saved", restored.Title)
	history, err := s.History(ctx, restored.ID, 0, 10)
	require.NoError(t, err)
	assert.Equal(t, []conversation.Message{*first}, history)
	assert.FileExists(t, p.ConversationsDB()+".rolled-back")
}
