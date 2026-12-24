package cli

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/state/statetest"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/sqlitex/sqlitextest"
)

// oldStateDB writes a state.db as the slop-bot before store ids left it: a
// live agent of ticket 5 with a worktree on its branch and a PR linked by
// branch name alone, and an ended agent of ticket 4.
func oldStateDB(t *testing.T, path string) {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	db, err := sqlitex.Open(ctx, &sqlitex.Options{Path: path, Migrations: statetest.MigrationsUpTo(t, 36), Logger: slog.New(slog.DiscardHandler)})
	require.NoError(t, err)
	exec := func(stmt string, args ...any) { require.NoError(t, sqlitextest.Exec(t, db, stmt, args...)) }
	exec(`INSERT INTO agents (id, ticket_id, harness, driver, pool, state, state_since, token_hash, created_at)
		VALUES ('live', '5', 'claude-code', 'rpc', 'normal', 'starting', 0, ?, 0)`, strings.Repeat("a", 64))
	exec(`INSERT INTO agents (id, ticket_id, harness, driver, pool, state, state_since, token_hash, created_at, ended_at)
		VALUES ('gone', '4', 'claude-code', 'rpc', 'normal', 'done', 0, ?, 0, 1)`, strings.Repeat("b", 64))
	exec(`INSERT INTO agent_worktrees (agent_id, repo, path, branch) VALUES ('live', 'app', '/w/app', 'slop-bot/t5/work')`)
	exec(`INSERT INTO reviews (ticket_id, repo, url, number, state, branch, checked_at)
		VALUES ('5', 'app', 'https://github.com/o/app/pull/12', 12, 'open', 'slop-bot/t5/work', 0)`)
	require.NoError(t, db.Close())
}

// The rehearsal of an upgrade: what it records for each live ticket, read
// from a copy, so the database it was pointed at stays as it was.
func TestBranchesShowsWhatTheUpgradeRecordsWithoutChangingTheDatabase(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	old := filepath.Join(t.TempDir(), "state.db")
	oldStateDB(t, old)
	before, err := os.ReadFile(old)
	require.NoError(t, err)

	require.Equal(t, 0, h.run(t, "branches", "--state-db", old), h.err.String())
	assert.Equal(t, "ticket 5\n"+
		"  names: slop-bot/t5/ (from before store ids, kept by the upgrade)\n"+
		"  branch app  slop-bot/t5/work  (upgrade)\n"+
		"  review app  https://github.com/o/app/pull/12  open  (unverified: nothing acts on it)\n"+
		"no dropped links\n", h.out.String())

	require.Equal(t, 0, h.run(t, "--json", "branches", "--state-db", old, "--check-links"), h.err.String())
	var r branchesReport
	require.NoError(t, json.Unmarshal(h.out.Bytes(), &r))
	require.Len(t, r.Rechecked, 1)
	assert.Equal(t, "kept unverified", r.Rechecked[0].Outcome, "a repo this host doesn't configure can't be judged")
	assert.Contains(t, r.Rechecked[0].Why, "forge couldn't be told")

	after, err := os.ReadFile(old)
	require.NoError(t, err)
	assert.Equal(t, before, after, "the database it reads is never changed")
}

func TestBranchesOfOneTicketShowsItEvenWhenItsAgentEnded(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	old := filepath.Join(t.TempDir(), "state.db")
	oldStateDB(t, old)
	require.Equal(t, 0, h.run(t, "branches", "4", "--state-db", old), h.err.String())
	assert.Equal(t, "ticket 4\n  names: slop-bot/t4/ (from before store ids, kept by the upgrade)\nno dropped links\n", h.out.String())
}

func TestBranchesNeedsAStateDB(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	assert.Equal(t, exitConfig, h.run(t, "branches", "--state-db", filepath.Join(t.TempDir(), "none.db")))
}
