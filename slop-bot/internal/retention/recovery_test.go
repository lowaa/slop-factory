package retention_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/lowaa/slop-factory/slop-bot/internal/artifact"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/conversation"
	"github.com/lowaa/slop-factory/slop-bot/internal/retention"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/tickets"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func change(t *testing.T, path string, queries ...string) {
	t.Helper()
	require.NoError(t, sqlitex.WriteFile(t.Context(), path, func(ctx context.Context, q sqlitex.Q) error {
		for _, query := range queries {
			if _, err := q.NewRaw(query).Exec(ctx); err != nil {
				return err
			}
		}
		return nil
	}))
}

func TestResumeBetweenStoreCommits(t *testing.T) {
	t.Parallel()
	x := systemFor(t)
	ctx := t.Context()
	id := x.create()
	a := x.agent(id)
	file, err := x.service.Media.Add(ctx, ident.AgentPrincipal(a, id), upload())
	require.NoError(t, err)
	c := x.chat(x.chatsDB, conversation.Ticket, string(id))
	x.end(a, state.StateDone)
	x.move(id, tickets.StatusCancelled)
	x.handled()
	x.clk.Advance(90 * day)
	// Make SQLite reject the second COMMIT, after all statements have
	// succeeded and the state journal is durable.
	change(t, x.p.ConversationsDB(),
		"CREATE TABLE interrupt(id INTEGER REFERENCES conversations(id) DEFERRABLE INITIALLY DEFERRED)",
		"CREATE TRIGGER interrupt_commit AFTER DELETE ON conversations BEGIN INSERT INTO interrupt VALUES(OLD.id); END")
	require.ErrorContains(t, x.service.Confirm(ctx, x.plan(expired).Token, retention.Purge, false), "FOREIGN KEY")
	_, err = x.st.Agents.Get(ctx, a)
	require.ErrorIs(t, err, state.ErrNotFound)
	_, err = x.chatsDB.Get(ctx, c)
	require.NoError(t, err)
	require.NoError(t, x.service.Media.Close())
	require.NoError(t, x.chatsDB.Close())
	require.NoError(t, x.sys.Close())
	require.NoError(t, x.st.Close())
	x.open()
	x.chatsDB = x.chats()
	x.start()
	change(t, x.p.ConversationsDB(), "DROP TRIGGER interrupt_commit")
	require.NoError(t, x.chatsDB.Update(ctx, c, &conversation.Change{Pinned: new(true)}))
	require.ErrorIs(t, x.service.Sweep(ctx), retention.ErrStale)
	require.NoError(t, x.chatsDB.Update(ctx, c, &conversation.Change{Pinned: new(false)}))
	next := x.chat(x.chatsDB, conversation.Global, "")
	x.clk.Advance(100 * day)
	require.NoError(t, x.service.Recover(ctx))
	require.NoError(t, x.service.Recover(ctx))
	_, err = x.service.Media.Show(ctx, ident.UserPrincipal(), file.ID)
	assert.ErrorIs(t, err, artifact.ErrMissing)
	_, err = x.chatsDB.Get(ctx, c)
	assert.ErrorIs(t, err, conversation.ErrMissing)
	_, err = x.chatsDB.Get(ctx, next)
	assert.NoError(t, err)
	assert.Empty(t, x.preview().Tickets)
}

func TestRecoveryAfterArchiveUnlinkFailure(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	x := systemFor(t)
	id := x.create()
	a := x.agent(id)
	x.end(a, state.StateDone)
	x.move(id, tickets.StatusCancelled)
	x.handled()
	dir := filepath.Join(x.p.TranscriptsDir(), string(a)+".jsonl")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "child"), 0700))
	require.NoError(t, x.st.Transcripts.Add(ctx, &state.NewTranscript{Agent: a, Ticket: id, Path: dir, RetainUntil: x.clk.Now()}))
	x.clk.Advance(90 * day)
	require.Error(t, x.service.Confirm(ctx, x.plan(expired).Token, retention.Purge, false))
	assert.Empty(t, x.preview().Tickets)
	require.NoError(t, os.Remove(filepath.Join(dir, "child")))
	require.NoError(t, x.service.Recover(ctx))
	assert.NoDirExists(t, dir)
}

func TestRefuseForeignArchiveAndRollbackFailedDeletes(t *testing.T) {
	t.Parallel()
	x := systemFor(t)
	ctx := t.Context()
	id := x.create()
	a := x.agent(id)
	x.end(a, state.StateDone)
	x.move(id, tickets.StatusCancelled)
	x.handled()
	path := filepath.Join(t.TempDir(), "provider")
	require.NoError(t, os.WriteFile(path, []byte("provider"), 0600))
	require.NoError(t, x.st.Transcripts.Add(ctx, &state.NewTranscript{Agent: a, Ticket: id, Path: path, RetainUntil: x.clk.Now()}))
	x.clk.Advance(90 * day)
	require.ErrorContains(t, x.service.Confirm(ctx, x.plan(expired).Token, retention.Purge, false), "unexpected archive")
	assert.FileExists(t, path)
	require.NoError(t, x.st.Transcripts.Remove(ctx, path))
	for _, db := range []struct{ path, table string }{{x.p.TicketsDB(), "tickets"}, {x.p.StateDB(), "agents"}} {
		change(t, db.path, "CREATE TRIGGER interrupt BEFORE DELETE ON "+db.table+" BEGIN SELECT RAISE(ABORT,'interrupted'); END")
		require.ErrorContains(t, x.service.Confirm(ctx, x.plan(expired).Token, retention.Purge, false), "interrupted")
		change(t, db.path, "DROP TRIGGER interrupt")
		require.Len(t, x.preview().Tickets, 1)
		_, err := x.st.Agents.Get(ctx, a)
		require.NoError(t, err)
	}
}

func TestPreviewFailsClosedOnMissingSchema(t *testing.T) {
	t.Parallel()
	for _, test := range []struct{ db, statement string }{
		{"tickets", "DROP TABLE remote_tickets"}, {"tickets", "ALTER TABLE events RENAME COLUMN by_ticket TO unknown"},
		{"state", "DROP TABLE cursors"}, {"state", "DROP TABLE decision_receipts"}, {"state", "DROP TABLE asks"},
		{"state", "DROP TABLE transcripts"}, {"state", "DROP TABLE settings"},
		{"state", "DROP VIEW file_references"}, {"chats", "DROP VIEW file_references"}, {"media", "DROP TABLE attachments"},
	} {
		t.Run(test.statement, func(t *testing.T) {
			x := systemFor(t)
			r := x.plan(expired)
			path := map[string]string{"tickets": x.p.TicketsDB(), "state": x.p.StateDB(), "chats": x.p.ConversationsDB(), "media": x.p.ArtifactsDB()}[test.db]
			change(t, path, test.statement)
			_, err := x.service.Preview(t.Context(), expired)
			require.Error(t, err)
			require.Error(t, x.service.Confirm(t.Context(), r.Token, retention.Enable, false))
		})
	}
}

func TestPreviewBoundsAndMissingMedia(t *testing.T) {
	t.Parallel()
	x := systemFor(t)
	ctx := t.Context()
	c := x.chat(x.chatsDB, conversation.Global, "")
	_, _, err := x.chatsDB.Append(ctx, c, &conversation.Send{Role: "user", RequestID: "missing", Artifacts: []conversation.ArtifactRef{{RevisionID: "00000000-0000-4000-8000-000000000000"}}})
	require.NoError(t, err)
	require.EqualValues(t, 1, x.preview().Unresolved["files"])
	assert.False(t, x.plan(retention.Scope{Kind: retention.Age, Days: 1}).Groups[0].Eligible)
	token := x.plan(expired).Token
	for range 32 {
		x.plan(expired)
	}
	require.ErrorIs(t, x.service.Confirm(ctx, token, retention.Purge, false), retention.ErrStale)
	require.ErrorIs(t, x.service.Confirm(ctx, token, "sweep", true), retention.ErrInvalid)
	change(t, x.p.StateDB(), "INSERT INTO settings VALUES('retention.pending','invalid',0)")
	require.Error(t, x.service.Recover(ctx))
}

// interrupt makes the conversations commit fail after the state journal is
// durable, leaving a purge to be resumed.
func (x *system) interrupt() {
	x.t.Helper()
	change(x.t, x.p.ConversationsDB(),
		"CREATE TABLE interrupt(id INTEGER REFERENCES conversations(id) DEFERRABLE INITIALLY DEFERRED)",
		"CREATE TRIGGER interrupt_commit AFTER DELETE ON conversations BEGIN INSERT INTO interrupt VALUES(OLD.id); END")
	require.ErrorContains(x.t, x.service.Confirm(x.t.Context(), x.plan(expired).Token, retention.Purge, false), "FOREIGN KEY")
	change(x.t, x.p.ConversationsDB(), "DROP TRIGGER interrupt_commit")
}

func TestRecoveryDeletesTicketsWhereverTheyAreNowKept(t *testing.T) {
	t.Parallel()
	for name, system := range map[string]string{"another system": config.TicketingGitHub, "a server": config.TicketingSlopTickets} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			x := systemFor(t)
			ctx := t.Context()
			id := x.create()
			x.chat(x.chatsDB, conversation.Ticket, string(id))
			x.closed(id)
			x.interrupt()
			x.cfg.Ticketing.System = system
			require.NoError(t, x.service.Recover(ctx))
			_, err := x.sys.Get(ctx, id)
			assert.ErrorIs(t, err, tickets.ErrNotFound, "the journal names the tickets that were purged from the local database")
		})
	}
}

func TestRecoveryOfAChatOnlyPurgeLeavesTicketDatabaseAlone(t *testing.T) {
	t.Parallel()
	x := systemFor(t)
	ctx := t.Context()
	x.chat(x.chatsDB, conversation.Global, "")
	x.clk.Advance(100 * day)
	x.interrupt()
	require.NoError(t, x.sys.Close())
	require.NoError(t, os.Remove(x.p.TicketsDB()))
	x.cfg.Ticketing.System = config.TicketingSlopTickets
	require.NoError(t, x.service.Recover(ctx))
	assert.NoFileExists(t, x.p.TicketsDB(), "the tickets are on a server")
}

func TestPreviewFailsClosedOnMissingStore(t *testing.T) {
	t.Parallel()
	f := setup(t)
	require.NoError(t, f.sys.Close())
	require.NoError(t, os.Remove(f.p.TicketsDB()))
	_, err := retention.Inspect(t.Context(), f.p, f.cfg, f.clk.Now())
	require.ErrorContains(t, err, "retention: reading tickets")
}
