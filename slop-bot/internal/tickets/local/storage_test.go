package local_test

import (
	"context"
	"io/fs"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex"
	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex/sqlitextest"
	"github.com/lowaa/slop-factory/slop-bot/internal/tickets/local"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// take reads n events off a running feed.
func take(t *testing.T, s *local.System, n int) []tickets.TicketEvent {
	t.Helper()
	// A safety net, never a synchronisation.
	timeout := time.NewTimer(20 * time.Second)
	defer timeout.Stop()
	out := make([]tickets.TicketEvent, n)
	for i := range out {
		select {
		case out[i] = <-s.Events():
		case <-timeout.C:
			require.FailNow(t, "the feed delivered fewer events than expected", "%d of %d", i, n)
		}
	}
	return out
}

// feedSeqs is every event a fresh System over the file delivers from the
// start, as cursors.
func (b *backend) feedCursors(t *testing.T, until tickets.Cursor) []tickets.Cursor {
	t.Helper()
	s := b.open(t)
	require.NoError(t, s.Start(context.Background(), ""))
	var out []tickets.Cursor
	for ev := range s.Events() {
		out = append(out, ev.Cursor)
		if ev.Cursor == until {
			break
		}
	}
	require.NoError(t, s.Close())
	return out
}

// The feed log is pruned by age, but never past the cursor the consumer
// stored as handled, which a restart resumes from, nor past what the feed
// has handed it, nor its newest event, which Start checks a cursor against.
func TestPruneFeedKeepsWhatTheConsumerHasNotHandled(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fake := clock.NewFake(t0)
	b := &backend{path: t.TempDir() + "/tickets.db", clock: fake}
	s := b.open(t)
	for _, title := range []string{"a", "b", "c", "d"} {
		_, err := s.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: title})
		require.NoError(t, err)
	}
	fake.Advance(time.Hour)
	far := tickets.Cursor("00000000000000000099")

	// Nothing has been handed over before Start, whatever cursor is stored.
	n, err := s.PruneFeed(ctx, fake.Now(), far)
	require.NoError(t, err)
	assert.Zero(t, n)

	offered := make(chan int64, 8)
	local.SetOnOffer(s, func(seq int64) { offered <- seq })
	require.NoError(t, s.Start(ctx, ""))
	evs := take(t, s, 3)
	// The consumer took three, but has stored only the first as handled: a
	// crash now resumes after it.
	n, err = s.PruneFeed(ctx, fake.Now(), evs[0].Cursor)
	require.NoError(t, err)
	assert.EqualValues(t, 1, n, "only what the consumer stored as handled")
	// A stored cursor ahead of the feed (another database's) prunes only
	// what was handed over: the fourth is on offer, untaken.
	for seq := range offered {
		if seq == 4 {
			break
		}
	}
	n, err = s.PruneFeed(ctx, fake.Now(), far)
	require.NoError(t, err)
	assert.EqualValues(t, 2, n, "only what the feed handed over")
	last := take(t, s, 1)[0]
	n, err = s.PruneFeed(ctx, fake.Now(), last.Cursor)
	require.NoError(t, err)
	assert.Zero(t, n, "never the newest")
	require.NoError(t, s.Close())

	assert.Equal(t, []tickets.Cursor{last.Cursor}, b.feedCursors(t, last.Cursor))
	// A consumer's cursor from before the prune is still a cursor of this
	// feed, not one past its end.
	s = b.open(t)
	require.NoError(t, s.Start(ctx, evs[1].Cursor))
}

// A feed started caught up, from its last event, has handed that event
// over already; pruning must still keep it, or the cursor it was started
// from would be past the end at the next Start.
func TestPruneFeedKeepsTheNewestForACaughtUpConsumer(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fake := clock.NewFake(t0)
	b := &backend{path: t.TempDir() + "/tickets.db", clock: fake}
	s := b.open(t)
	for _, title := range []string{"a", "b"} {
		_, err := s.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: title})
		require.NoError(t, err)
	}
	require.NoError(t, s.Start(ctx, ""))
	last := take(t, s, 2)[1].Cursor
	require.NoError(t, s.Close())
	fake.Advance(time.Hour)

	s = b.open(t)
	require.NoError(t, s.Start(ctx, last))
	n, err := s.PruneFeed(ctx, fake.Now(), last)
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	require.NoError(t, s.Close())
	s = b.open(t)
	require.NoError(t, s.Start(ctx, last))
}

// PruneFeed deletes in chunks until a chunk comes back short, however many
// there are: a full chunk isn't the end.
func TestPruneFeedCarriesOnPastAFullChunk(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fake := clock.NewFake(t0)
	b := &backend{path: t.TempDir() + "/tickets.db", clock: fake}
	s := b.open(t)
	local.SetPruneChunk(s, 2)
	for _, title := range []string{"a", "b", "c", "d", "e"} {
		_, err := s.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: title})
		require.NoError(t, err)
	}
	require.NoError(t, s.Start(ctx, ""))
	evs := take(t, s, 5)
	fake.Advance(time.Hour)

	n, err := s.PruneFeed(ctx, fake.Now(), evs[4].Cursor)
	require.NoError(t, err)
	assert.EqualValues(t, 4, n, "all but the newest, two at a time")
}

// A stored cursor that isn't one is refused, not read as "nothing
// handled"; a prune that can't write says so.
func TestPruneFeedErrors(t *testing.T) {
	t.Parallel()
	b := newBackend(t, &tickets.Config{})
	s := b.open(t)
	_, err := s.PruneFeed(context.Background(), t0, "not a cursor")
	require.ErrorIs(t, err, tickets.ErrInvalidCursor)

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = s.PruneFeed(cancelled, t0, "")
	require.ErrorIs(t, err, context.Canceled)
}

func TestPruneFeedKeepsEventsFromTheCutoffOn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fake := clock.NewFake(t0)
	b := &backend{path: t.TempDir() + "/tickets.db", clock: fake}
	s := b.open(t)
	_, err := s.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "old"})
	require.NoError(t, err)
	fake.Advance(time.Hour)
	cutoff := fake.Now()
	for _, title := range []string{"at the cutoff", "newest"} {
		_, err = s.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: title})
		require.NoError(t, err)
	}
	require.NoError(t, s.Start(ctx, ""))
	evs := take(t, s, 3)

	n, err := s.PruneFeed(ctx, cutoff, evs[2].Cursor)
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	require.NoError(t, s.Close())
	assert.Equal(t, []tickets.Cursor{evs[1].Cursor, evs[2].Cursor}, b.feedCursors(t, evs[2].Cursor))
}

func migrationsUpTo(t *testing.T, n int) fs.FS {
	t.Helper()
	all := local.Migrations()
	entries, err := fs.ReadDir(all, ".")
	require.NoError(t, err)
	out := fstest.MapFS{}
	for _, e := range entries[:n] {
		b, err := fs.ReadFile(all, e.Name())
		require.NoError(t, err)
		out[e.Name()] = &fstest.MapFile{Data: b}
	}
	return out
}

// Migration 00002 rebuilds tickets to add a CHECK. Everything that
// references a ticket must survive it, and the id sequence must carry on
// where it was, not restart at the highest id left.
func TestTheConstraintsMigrationKeepsEveryTicketsRows(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := t.TempDir() + "/tickets.db"
	v1, err := sqlitex.Open(ctx, &sqlitex.Options{Path: path, Migrations: migrationsUpTo(t, 1), Logger: slog.New(slog.DiscardHandler)})
	require.NoError(t, err)
	for _, q := range []string{
		"INSERT INTO tickets (id, title, status, repos, created_at, updated_at) VALUES (1, 'a', 'open', '[\"r\"]', 1, 1)",
		"INSERT INTO tickets (id, title, status, created_at, updated_at) VALUES (2, 'b', 'open', 1, 1)",
		"INSERT INTO tickets (id, title, status, created_at, updated_at) VALUES (3, 'gone', 'open', 1, 1)",
		"DELETE FROM tickets WHERE id = 3",
		"INSERT INTO comments (ticket_id, body, created_at) VALUES (1, 'hi', 1)",
		"INSERT INTO blockers (ticket_id, blocker_id, created_at) VALUES (1, 2, 1)",
		"INSERT INTO events (kind, ticket_id, at) VALUES ('created', 1, 1)",
	} {
		require.NoError(t, sqlitextest.Exec(t, v1, q), q)
	}
	require.NoError(t, v1.Close())

	b := &backend{path: path, clock: clock.NewFake(t0)}
	s := b.open(t)
	got, err := s.Get(ctx, "1")
	require.NoError(t, err)
	assert.Equal(t, []string{"r"}, got.Repos)
	require.Len(t, got.Comments, 1)
	assert.Equal(t, "hi", got.Comments[0].Body)
	require.Len(t, got.BlockedBy, 1)
	assert.Equal(t, ident.TicketID("2"), got.BlockedBy[0].ID)
	created, err := s.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "new"})
	require.NoError(t, err)
	assert.Equal(t, ident.TicketID("4"), created.ID, "the deleted id 3 was handed out again")
	require.NoError(t, s.Close())

	db, err := sqlitex.Open(ctx, &sqlitex.Options{Path: path, Migrations: local.Migrations(), Logger: slog.New(slog.DiscardHandler)})
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	assert.ErrorContains(t, sqlitextest.Exec(t, db, "INSERT INTO comments (ticket_id, body, created_at) VALUES (99, 'x', 1)"), "FOREIGN KEY")
}

// A ticket's repos and needs are JSON arrays every read decodes; the schema
// refuses anything else, whatever writes the row.
func TestTheSchemaRefusesListsThatAreNotJSONArrays(t *testing.T) {
	t.Parallel()
	db := sqlitextest.Open(t, local.Migrations())
	require.NoError(t, sqlitextest.Exec(t, db,
		"INSERT INTO tickets (id, title, status, repos, created_at, updated_at) VALUES (1, 'a', 'open', '[\"r\"]', 1, 1)"))
	for _, list := range []string{"not json", `{"a": 1}`, `"r"`} {
		for _, column := range []string{"repos", "needs"} {
			err := sqlitextest.Exec(t, db, "UPDATE tickets SET "+column+" = ? WHERE id = 1", list)
			assert.ErrorContains(t, err, "CHECK constraint failed", column+" "+list)
		}
	}
}

func TestTheTicketListsUseTheirIndexes(t *testing.T) {
	t.Parallel()
	db := sqlitextest.Open(t, local.Migrations())
	for query, index := range map[string]string{
		"SELECT id FROM tickets WHERE status IN ('open', 'in_progress') ORDER BY id":       "tickets_status",
		"SELECT id FROM tickets WHERE assignee = 'ada' AND status IN ('open') ORDER BY id": "tickets_assignee",
		"SELECT seq FROM events WHERE at < 5":                                              "events_at",
	} {
		var plan []struct {
			ID      int    `bun:"id"`
			Parent  int    `bun:"parent"`
			NotUsed int    `bun:"notused"`
			Detail  string `bun:"detail"`
		}
		require.NoError(t, db.Reader().NewRaw("EXPLAIN QUERY PLAN "+query).Scan(context.Background(), &plan))
		var details []string
		for _, p := range plan {
			details = append(details, p.Detail)
		}
		assert.Contains(t, strings.Join(details, "; "), index, query)
	}
}

// The tickets finished last, whatever order they were filed in, without
// the unfinished and cancelled ones however recent.
func TestRecentlyDone(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "tickets.db")
	db, err := sqlitex.Open(ctx, &sqlitex.Options{Path: path, Migrations: local.Migrations(), Logger: slog.New(slog.DiscardHandler)})
	require.NoError(t, err)
	require.NoError(t, sqlitextest.Exec(t, db, `INSERT INTO tickets (id, title, status, created_at, updated_at) VALUES
		(1, 'last', 'done', 1, 50), (2, 'old', 'done', 2, 10), (3, 'tie, filed first', 'done', 3, 40),
		(4, 'tie', 'done', 4, 40), (5, 'open', 'open', 5, 90), (6, 'dropped', 'cancelled', 6, 91)`))
	require.NoError(t, sqlitextest.Exec(t, db, "INSERT INTO blockers (ticket_id, blocker_id, created_at) VALUES (1, 5, 1)"))
	require.NoError(t, db.Close())
	s := (&backend{path: path, clock: clock.NewFake(t0)}).open(t)
	got, err := s.RecentlyDone(ctx, 3)
	require.NoError(t, err)
	var ids []ident.TicketID
	for _, tk := range got {
		ids = append(ids, tk.ID)
	}
	assert.Equal(t, []ident.TicketID{"1", "3", "4"}, ids)
	require.Len(t, got[0].BlockedBy, 1, "as List shows a ticket")

	_, err = s.Update(ctx, ident.UserPrincipal(), "1", &tickets.TicketChange{Status: ptr(tickets.StatusOpen)})
	require.NoError(t, err)
	got, err = s.RecentlyDone(ctx, 10)
	require.NoError(t, err)
	assert.Len(t, got, 3, "a reopened ticket isn't done")
}

// Reading them must not sort every done ticket: the dashboard asks at each
// refresh.
func TestRecentlyDoneReadsOnlyItsIndex(t *testing.T) {
	t.Parallel()
	db := sqlitextest.Open(t, local.Migrations())
	var plan []struct {
		ID, Parent, Notused int
		Detail              string
	}
	require.NoError(t, db.Reader().NewRaw(`EXPLAIN QUERY PLAN SELECT * FROM tickets INDEXED BY tickets_done
		WHERE status = 'done' ORDER BY updated_at DESC, id LIMIT 10`).Scan(t.Context(), &plan))
	require.Len(t, plan, 1, "one step: no sort")
	assert.Contains(t, plan[0].Detail, "tickets_done")
}
