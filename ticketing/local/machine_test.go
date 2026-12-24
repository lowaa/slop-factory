package local_test

import (
	"bytes"
	"context"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/local"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/sqlitex/sqlitextest"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

var theUser = ident.UserPrincipal()

func file(t *testing.T, s tickets.TicketingSystem, title string) ident.TicketID {
	t.Helper()
	tk, err := s.Create(t.Context(), theUser, &tickets.NewTicket{Title: title, Status: tickets.StatusOpen})
	require.NoError(t, err)
	return tk.ID
}

// An agent acts only through the machine that holds its ticket's claim, for
// every kind of write, and that is judged as the write lands.
func TestAnAgentActsOnlyWhereItsTicketIsClaimed(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := newBackend(t, &tickets.Config{}).open(t)
	home, other := file(t, s, "home"), file(t, s, "other")
	agent := ident.AgentPrincipal("builder", home)
	writes := map[string]func(m *local.Machine) error{
		"create": func(m *local.Machine) error {
			_, err := m.Create(ctx, agent, &tickets.NewTicket{Title: "x"})
			return err
		},
		"update": func(m *local.Machine) error {
			_, err := m.Update(ctx, agent, home, &tickets.TicketChange{Title: ptr("y")})
			return err
		},
		"comment": func(m *local.Machine) error { _, err := m.Comment(ctx, agent, other, "hi"); return err },
		"block":   func(m *local.Machine) error { _, err := m.AddBlocker(ctx, agent, home, other); return err },
		"unblock": func(m *local.Machine) error { _, err := m.RemoveBlocker(ctx, agent, home, other); return err },
	}
	m1, m2 := s.ForMachine("m1", nil), s.ForMachine("m2", nil)
	for name, write := range writes {
		require.ErrorIs(t, write(m1), tickets.ErrNotOnMachine, "%s, unclaimed", name)
	}
	_, err := m1.Claim(ctx, theUser, home, &tickets.Machine{ID: "m1"})
	require.NoError(t, err)
	for _, name := range []string{"create", "update", "comment", "block", "unblock"} {
		require.ErrorIs(t, writes[name](m2), tickets.ErrNotOnMachine, "%s, another machine's", name)
		require.NoError(t, writes[name](m1), name)
	}
	_, err = m2.Comment(ctx, theUser, other, "the user may, from anywhere")
	require.NoError(t, err)
	_, err = m1.Comment(ctx, ident.AgentPrincipal("ghost", "999"), other, "boo")
	require.ErrorIs(t, err, tickets.ErrInvalidPrincipal)
}

func TestAMachineClaimsOnlyForItself(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := newBackend(t, &tickets.Config{}).open(t)
	id := file(t, s, "work")
	m1, m2 := s.ForMachine("m1", nil), s.ForMachine("m2", nil)
	_, err := m1.Claim(ctx, theUser, id, &tickets.Machine{ID: "m2"})
	require.ErrorIs(t, err, tickets.ErrOtherMachine)
	_, err = m1.Claim(ctx, theUser, id, &tickets.Machine{ID: "m1"})
	require.NoError(t, err)
	_, err = m2.Release(ctx, theUser, id, "m1")
	require.ErrorIs(t, err, tickets.ErrOtherMachine)
	got, err := s.Get(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, ident.MachineID("m1"), got.ClaimedBy)
	_, err = s.Release(ctx, theUser, id, "m1")
	require.NoError(t, err, "a person on the server's host, though, may")
}

// A write sent again under its request id is answered with what it did, and
// done once.
func TestAWriteSentAgainIsDoneOnce(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	b := newBackend(t, &tickets.Config{})
	s := b.open(t)
	work, blocker := file(t, s, "work"), file(t, s, "blocker")
	send := func(id, digest string) *local.Machine {
		return s.ForMachine("m1", &local.Request{ID: id, Digest: digest})
	}

	first, err := send("a", "1").Create(ctx, theUser, &tickets.NewTicket{Title: "new"})
	require.NoError(t, err)
	again, err := send("a", "1").Create(ctx, theUser, &tickets.NewTicket{Title: "new"})
	require.NoError(t, err)
	assert.Equal(t, first, again)
	comment, err := send("b", "1").Comment(ctx, theUser, work, "hello")
	require.NoError(t, err)
	repeated, err := send("b", "1").Comment(ctx, theUser, work, "hello")
	require.NoError(t, err)
	assert.Equal(t, comment, repeated)
	for range 2 {
		added, err := send("c", "1").AddBlocker(ctx, theUser, work, blocker)
		require.NoError(t, err)
		assert.True(t, added.Changed, "what it did the first time")
	}
	moved := &tickets.TicketChange{Status: ptr(tickets.StatusCancelled), IfStatus: ptr(tickets.StatusOpen), Comment: ptr("no"),
		Dependents: &tickets.DependentsDecision{Choice: tickets.DependentsKeepBlocked}}
	for range 2 {
		got, err := send("d", "1").Update(ctx, theUser, blocker, moved)
		require.NoError(t, err, "its condition held when it was done")
		assert.Len(t, got.Comments, 1)
	}
	for range 2 {
		_, err := send("e", "1").AssignVersion(ctx, theUser, work, "aaron", "1")
		require.NoError(t, err)
	}
	all, err := s.List(ctx, &tickets.Query{WithComments: true})
	require.NoError(t, err)
	assert.Len(t, all.Tickets, 3)
	assert.Len(t, all.Tickets[0].Comments, 2, "hello, and what the blocker recorded")

	_, err = send("a", "2").Create(ctx, theUser, &tickets.NewTicket{Title: "other"})
	require.ErrorIs(t, err, tickets.ErrRequestReused)
	require.ErrorIs(t, err, tickets.ErrInvalid)
	_, err = s.ForMachine("m2", &local.Request{ID: "a", Digest: "2"}).Create(ctx, theUser, &tickets.NewTicket{Title: "m2's own a"})
	require.NoError(t, err, "ids are each machine's own")

	_, err = send("f", "1").Comment(ctx, theUser, "99", "x")
	require.ErrorIs(t, err, tickets.ErrNotFound)
	_, err = send("f", "2").Comment(ctx, theUser, work, "x")
	require.NoError(t, err, "a refused write used up no id")

	require.NoError(t, s.PruneMachines(ctx, t0.Add(time.Hour)))
	_, err = send("a", "2").Create(ctx, theUser, &tickets.NewTicket{Title: "an id long forgotten"})
	require.NoError(t, err)
}

// next is a follower's next events, which must be there.
func next(t *testing.T, f *local.Follower) []tickets.TicketEvent {
	t.Helper()
	batch, _, err := f.Next(t.Context())
	require.NoError(t, err)
	return batch
}

func cursors(evs []tickets.TicketEvent) []tickets.Cursor {
	out := []tickets.Cursor{}
	for _, ev := range evs {
		out = append(out, ev.Cursor)
	}
	return out
}

func TestMachinesFollowTheFeedApart(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := newBackend(t, &tickets.Config{}).open(t)
	for _, title := range []string{"a", "b", "c"} {
		file(t, s, title)
	}
	m1, m2 := s.ForMachine("m1", nil), s.ForMachine("m2", nil)
	f1, err := m1.Follow(ctx, "", "")
	require.NoError(t, err)
	all := next(t, f1)
	require.Len(t, all, 3)
	f2, err := m2.Follow(ctx, all[1].Cursor, all[1].Cursor)
	require.NoError(t, err)
	assert.Equal(t, all[2:], next(t, f2))

	none, wake, err := f1.Next(ctx)
	require.NoError(t, err)
	assert.Empty(t, none)
	file(t, s, "d")
	<-wake
	assert.Len(t, next(t, f1), 1)

	for _, bad := range []tickets.Cursor{"7", "x.1", tickets.Cursor(string(all[0].Cursor[:17]) + "-1"), all[0].Cursor + "0", all[0].Cursor + "x"} {
		_, err := m1.Follow(ctx, bad, bad)
		require.ErrorIs(t, err, tickets.ErrInvalidCursor, "%q", bad)
		require.ErrorIs(t, m1.Handled(ctx, bad), tickets.ErrInvalidCursor, "%q", bad)
	}
}

// Pruning keeps whatever a machine with a live token hasn't handled.
func TestPruningWaitsForTheSlowestLiveMachine(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := newBackend(t, &tickets.Config{}).open(t)
	local.SetPruneChunk(s, 2)
	for range 8 {
		file(t, s, "x")
	}
	token := map[ident.MachineID]int64{}
	at := map[ident.MachineID]*local.Machine{}
	for _, m := range []ident.MachineID{"fast", "slow", "new"} {
		tok, err := s.AddToken(ctx, &local.Token{User: "aaron", Machine: m}, string(m))
		require.NoError(t, err)
		token[m], at[m] = tok.ID, s.ForMachine(m, nil)
	}
	f, err := at["fast"].Follow(ctx, "", "")
	require.NoError(t, err)
	all := next(t, f)
	_, err = at["slow"].Follow(ctx, all[1].Cursor, all[1].Cursor)
	require.NoError(t, err)
	// What is left is told by a machine that has never followed.
	left := func() []tickets.Cursor {
		t.Helper()
		f, err := s.ForMachine("nobody", nil).Follow(ctx, "", "")
		require.NoError(t, err)
		return cursors(next(t, f))
	}
	prune := func() { t.Helper(); require.NoError(t, s.PruneMachines(ctx, t0.Add(time.Hour))) }

	prune()
	assert.Equal(t, cursors(all), left(), "fast has handled nothing yet")
	require.NoError(t, at["fast"].Handled(ctx, all[7].Cursor))
	require.NoError(t, at["fast"].Handled(ctx, all[3].Cursor), "one that comes late")
	require.NoError(t, s.PruneMachines(ctx, t0))
	assert.Equal(t, cursors(all), left(), "none is old enough")
	prune()
	assert.Equal(t, cursors(all[2:]), left(), "slow has handled two")
	_, err = at["slow"].Follow(ctx, all[5].Cursor, all[1].Cursor)
	require.NoError(t, err)
	prune()
	assert.Equal(t, cursors(all[2:]), left(), "it received more, and may yet lose them")
	_, err = at["slow"].Follow(ctx, all[1].Cursor, all[5].Cursor)
	require.NoError(t, err)
	prune()
	assert.Equal(t, cursors(all[2:]), left(), "nothing it is still to be sent is handled")

	list, err := s.Tokens(ctx)
	require.NoError(t, err)
	require.Len(t, list, 3)
	assert.Equal(t, int64(0), *list[0].Behind)
	assert.Equal(t, int64(6), *list[1].Behind)
	assert.Nil(t, list[2].Behind, "it never followed the feed, so it holds nothing")

	require.NoError(t, s.RevokeToken(ctx, token["slow"]))
	prune()
	assert.Equal(t, cursors(all[7:]), left(), "a machine that won't be back stops holding events; the newest stays")

	_, err = at["slow"].Follow(ctx, all[1].Cursor, all[1].Cursor)
	require.ErrorIs(t, err, tickets.ErrInvalidCursor, "it came back, and missed some")
	_, err = at["slow"].Follow(ctx, all[6].Cursor, all[6].Cursor)
	require.NoError(t, err, "nothing after this one is gone")
	_, err = at["slow"].Follow(ctx, "", "")
	require.NoError(t, err)
}

func TestTokens(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := newBackend(t, &tickets.Config{}).open(t)
	added, err := s.AddToken(ctx, &local.Token{User: " aaron ", Machine: "m1", Name: "den"}, "h1")
	require.NoError(t, err)
	assert.Equal(t, &local.Token{ID: 1, User: "aaron", Machine: "m1", Name: "den", CreatedAt: t0}, added)
	got, err := s.LiveToken(ctx, "h1")
	require.NoError(t, err)
	assert.Equal(t, added, got)
	_, err = s.LiveToken(ctx, "nope")
	require.ErrorIs(t, err, local.ErrNoToken)

	for name, bad := range map[string]*local.Token{
		"no user": {Machine: "m2"}, "no machine": {User: "aaron", Machine: " "}, "another user's machine": {User: "bob", Machine: "m1"},
	} {
		_, err := s.AddToken(ctx, bad, "h2")
		require.ErrorIs(t, err, tickets.ErrInvalid, name)
	}
	_, err = s.AddToken(ctx, &local.Token{User: "aaron", Machine: "m1"}, "h1")
	require.Error(t, err, "one secret is one token")
	_, err = s.AddToken(ctx, &local.Token{User: "aaron", Machine: "m1"}, "h2")
	require.NoError(t, err, "a second for the machine, to change over without a gap")

	require.NoError(t, s.RevokeToken(ctx, 1))
	_, err = s.LiveToken(ctx, "h1")
	require.ErrorIs(t, err, local.ErrNoToken)
	require.ErrorIs(t, s.RevokeToken(ctx, 1), local.ErrNoToken, "once")
	require.ErrorIs(t, s.RevokeToken(ctx, 9), local.ErrNoToken)
	require.NoError(t, s.RevokeToken(ctx, 2))
	_, err = s.AddToken(ctx, &local.Token{User: "bob", Machine: "m1"}, "h3")
	require.NoError(t, err, "a machine that changed hands")
	list, err := s.Tokens(ctx)
	require.NoError(t, err)
	require.Len(t, list, 3)
	assert.Equal(t, t0, list[0].RevokedAt)
	assert.True(t, list[2].RevokedAt.IsZero())
}

// restore runs a Restore of from over to.
func restore(t *testing.T, from, to string) (string, error) {
	t.Helper()
	return (&local.Restore{From: from, To: to, Logger: slog.New(slog.DiscardHandler), Clock: clock.NewFake(t0)}).Run(t.Context())
}

func TestBackupAndRestore(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	b := newBackend(t, &tickets.Config{})
	s := b.open(t)
	kept := file(t, s, "kept")
	_, err := s.Claim(ctx, theUser, kept, &tickets.Machine{ID: "m1", Provides: []string{"host:den"}})
	require.NoError(t, err)
	for _, h := range []string{"stays", "goes"} {
		_, err := s.AddToken(ctx, &local.Token{User: "aaron", Machine: "m1"}, h)
		require.NoError(t, err)
	}
	backup := filepath.Join(t.TempDir(), "backup.db")
	require.NoError(t, sqlitex.Snapshot(ctx, b.path, backup), "while it is open")

	file(t, s, "after the backup")
	require.NoError(t, s.RevokeToken(ctx, 2))
	m1 := s.ForMachine("m1", nil)
	f, err := m1.Follow(ctx, "", "")
	require.NoError(t, err)
	before := next(t, f)
	require.NoError(t, s.Close())

	aside, err := restore(t, backup, b.path)
	require.NoError(t, err)
	restored := b.open(t)
	all, err := restored.List(ctx, nil)
	require.NoError(t, err)
	require.Len(t, all.Tickets, 1)
	assert.Equal(t, "den", all.Tickets[0].ClaimedHost)
	_, err = restored.LiveToken(ctx, "stays")
	require.NoError(t, err)
	_, err = restored.LiveToken(ctx, "goes")
	require.ErrorIs(t, err, local.ErrNoToken, "a token revoked since the backup stays revoked")

	// The seqs of what was lost are handed out again, for other events.
	file(t, restored, "another")
	_, err = restored.ForMachine("m1", nil).Follow(ctx, before[1].Cursor, before[1].Cursor)
	require.ErrorIs(t, err, tickets.ErrInvalidCursor, "a cursor from before the restore")

	old, err := local.Open(ctx, &local.Options{Path: aside, Logger: slog.New(slog.DiscardHandler), Clock: b.clock})
	require.NoError(t, err)
	defer func() { _ = old.Close() }()
	all, err = old.List(ctx, nil)
	require.NoError(t, err)
	assert.Len(t, all.Tickets, 2, "what was replaced is set aside, whole")
}

func TestRestoreIntoAnEmptyPlaceKeepsTheFilesTokens(t *testing.T) {
	t.Parallel()
	b := newBackend(t, &tickets.Config{})
	s := b.open(t)
	_, err := s.AddToken(t.Context(), &local.Token{User: "aaron", Machine: "m1"}, "h")
	require.NoError(t, err)
	require.NoError(t, s.Close())
	to := newBackend(t, &tickets.Config{})
	to.path = filepath.Join(t.TempDir(), "new", "tickets.db")
	aside, err := restore(t, b.path, to.path)
	require.NoError(t, err)
	assert.Empty(t, aside)
	_, err = to.open(t).LiveToken(t.Context(), "h")
	require.NoError(t, err)
}

// before8 is the store's schema as slop-bot had it before slop-tickets.
func before8(t *testing.T) fs.FS {
	t.Helper()
	out := fstest.MapFS{}
	require.NoError(t, fs.WalkDir(local.Migrations(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || p >= "00008" {
			return err
		}
		data, err := fs.ReadFile(local.Migrations(), p)
		out[p] = &fstest.MapFile{Data: data}
		return err
	}))
	require.Len(t, out, 7)
	return out
}

// A slop-bot's own tickets.db opens in the server as it is, and one can be
// restored over by, or over, a server's.
func TestAnOlderDatabaseOpensAndRestores(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	b := newBackend(t, &tickets.Config{})
	raw, err := sqlitex.Open(ctx, &sqlitex.Options{Path: b.path, Migrations: before8(t), Logger: slog.New(slog.DiscardHandler)})
	require.NoError(t, err)
	require.NoError(t, raw.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		_, err := tx.NewRaw("INSERT INTO tickets (title, status, claimed_by, created_at, updated_at) VALUES ('old', 'open', 'm1', 1, 1)").Exec(ctx)
		return err
	}))
	require.NoError(t, raw.Close())
	other := newBackend(t, &tickets.Config{})
	_, err = restore(t, b.path, other.path)
	require.NoError(t, err)
	_, err = restore(t, other.path, b.path)
	require.NoError(t, err, "over one with no tokens")
	for _, at := range []*backend{b, other} {
		got, err := at.open(t).Get(ctx, "1")
		require.NoError(t, err)
		assert.Equal(t, "old", got.Title)
		assert.Equal(t, ident.MachineID("m1"), got.ClaimedBy)
		assert.Empty(t, got.ClaimedHost)
	}
}

func TestRestoreRefusals(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	b := newBackend(t, &tickets.Config{})
	s := b.open(t)
	file(t, s, "kept")
	require.NoError(t, s.Close())
	was, err := os.ReadFile(b.path)
	require.NoError(t, err)
	dir := t.TempDir()
	backup := filepath.Join(dir, "backup.db")
	require.NoError(t, sqlitex.Snapshot(ctx, b.path, backup))

	_, err = restore(t, filepath.Join(dir, "missing.db"), b.path)
	require.ErrorIs(t, err, fs.ErrNotExist)
	text := filepath.Join(dir, "text")
	require.NoError(t, os.WriteFile(text, []byte("not a database, but long enough to look at"), 0o600))
	_, err = restore(t, text, b.path)
	require.ErrorContains(t, err, "can't be restored")
	empty := filepath.Join(dir, "empty.db")
	require.NoError(t, os.WriteFile(empty, nil, 0o600))
	_, err = restore(t, empty, b.path)
	require.ErrorIs(t, err, tickets.ErrInvalid)
	require.ErrorContains(t, err, "isn't a tickets database")

	newer := filepath.Join(dir, "newer.db")
	require.NoError(t, sqlitex.Snapshot(ctx, backup, newer))
	require.NoError(t, sqlitex.WriteFile(ctx, newer, func(ctx context.Context, q sqlitex.Q) error {
		_, err := q.NewRaw("INSERT INTO goose_db_version (version_id, is_applied) VALUES (999, 1)").Exec(ctx)
		return err
	}))
	_, err = restore(t, newer, b.path)
	require.ErrorIs(t, err, sqlitex.ErrNewerSchema)

	torn := filepath.Join(dir, "torn.db")
	whole, err := os.ReadFile(backup) // #nosec G304 -- made above
	require.NoError(t, err)
	for i := 4096; i < len(whole); i++ {
		whole[i] = 0xff
	}
	require.NoError(t, os.WriteFile(torn, whole, 0o600))
	_, err = restore(t, torn, b.path)
	require.Error(t, err)

	// What it would replace can't be read, so nor can its revoked tokens.
	_, err = restore(t, backup, text)
	require.ErrorContains(t, err, "reading the tokens of")
	// Something that isn't a database is where the copy is made ready.
	busy := filepath.Join(dir, "busy.db")
	require.NoError(t, os.MkdirAll(filepath.Join(busy+".restoring", "x"), 0o700))
	_, err = restore(t, backup, busy)
	require.Error(t, err)
	require.NoFileExists(t, busy)

	lock, err := local.Lock(b.path)
	require.NoError(t, err)
	_, err = restore(t, backup, b.path)
	require.ErrorIs(t, err, local.ErrInUse)
	require.NoError(t, lock.Close())

	now, err := os.ReadFile(b.path)
	require.NoError(t, err)
	assert.Equal(t, was, now, "a refused restore changes nothing")
	left, err := filepath.Glob(b.path + ".*")
	require.NoError(t, err)
	assert.Equal(t, []string{b.path + ".lock"}, left)
	_, err = local.Lock(filepath.Join(text, "x", "db"))
	require.Error(t, err)
	require.NoError(t, os.Mkdir(filepath.Join(dir, "d.lock"), 0o700))
	_, err = local.Lock(filepath.Join(dir, "d"))
	require.Error(t, err)
}

// Two machines after one ticket at once: one gets it.
func TestOneOfTwoMachinesClaims(t *testing.T) {
	t.Parallel()
	s := newBackend(t, &tickets.Config{}).open(t)
	id := file(t, s, "wanted")
	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		wg.Go(func() {
			m := ident.MachineID(rune('a' + i))
			_, errs[i] = s.ForMachine(m, nil).Claim(context.Background(), theUser, id, &tickets.Machine{ID: m})
		})
	}
	wg.Wait()
	won := 0
	for _, err := range errs {
		if err == nil {
			won++
		} else {
			require.ErrorIs(t, err, tickets.ErrClaimed)
		}
	}
	assert.Equal(t, 1, won)
}

// Local mode's request ids expire on reopen, since the server's
// PruneMachines never runs for a local tickets.db.
func TestLocalRequestIdsArePrunedAfterAWeek(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	b := newBackend(t, &tickets.Config{})
	s := b.open(t)
	tk, err := s.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "x"})
	require.NoError(t, err)
	reqCtx := tickets.WithRequestID(ctx, "old-request")
	_, err = s.Update(reqCtx, ident.UserPrincipal(), tk.ID, &tickets.TicketChange{Title: new("y")})
	require.NoError(t, err)
	_, err = s.Update(reqCtx, ident.UserPrincipal(), tk.ID, &tickets.TicketChange{Title: new("z")})
	require.ErrorIs(t, err, tickets.ErrRequestReused)
	require.NoError(t, s.Close())

	b.clock.(interface{ Advance(time.Duration) }).Advance(8 * 24 * time.Hour)
	s2 := b.open(t)
	_, err = s2.Update(reqCtx, ident.UserPrincipal(), tk.ID, &tickets.TicketChange{Title: new("z")})
	require.NoError(t, err, "the old request id was pruned")

	require.NoError(t, sqlitextest.Exec(t, s2.DB(), `DROP TABLE machine_writes`))
	require.Error(t, s2.PruneRequests(ctx, time.Now()), "a failed prune reports the error")
}

// A server opens the store with its own, longer retention: opening it must
// not delete request ids sooner than that.
func TestRequestRetentionKeepsRequestIDsLonger(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "tickets.db")
	clk := clock.NewFake(t0)
	open := func() *local.System {
		s, err := local.Open(ctx, &local.Options{Path: path, Logger: slog.New(slog.DiscardHandler), Clock: clk, RequestRetention: 30 * 24 * time.Hour})
		require.NoError(t, err)
		return s
	}
	s := open()
	tk, err := s.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "x"})
	require.NoError(t, err)
	reqCtx := tickets.WithRequestID(ctx, "server-request")
	_, err = s.Update(reqCtx, ident.UserPrincipal(), tk.ID, &tickets.TicketChange{Title: new("y")})
	require.NoError(t, err)
	require.NoError(t, s.Close())

	clk.Advance(8 * 24 * time.Hour)
	s2 := open()
	_, err = s2.Update(reqCtx, ident.UserPrincipal(), tk.ID, &tickets.TicketChange{Title: new("z")})
	require.ErrorIs(t, err, tickets.ErrRequestReused, "eight days is inside the server's retention")
	require.NoError(t, s2.Close())

	clk.Advance(23 * 24 * time.Hour)
	s3 := open()
	_, err = s3.Update(reqCtx, ident.UserPrincipal(), tk.ID, &tickets.TicketChange{Title: new("z")})
	require.NoError(t, err, "thirty-one days is past the server's retention")
	require.NoError(t, s3.Close())
}

// Open logs a prune that fails instead of dropping it.
func TestOpenLogsAFailedRequestPrune(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "tickets.db")
	s, err := local.Open(ctx, &local.Options{Path: path, Logger: slog.New(slog.DiscardHandler), Clock: clock.NewFake(t0)})
	require.NoError(t, err)
	require.NoError(t, sqlitextest.Exec(t, s.DB(), `DROP TABLE machine_writes`))
	require.NoError(t, s.Close())

	var logs bytes.Buffer
	s2, err := local.Open(ctx, &local.Options{Path: path, Logger: slog.New(slog.NewTextHandler(&logs, nil)), Clock: clock.NewFake(t0)})
	require.NoError(t, err)
	require.NoError(t, s2.Close())
	assert.Contains(t, logs.String(), "pruning request ids")
}

// Workflow progress is written only by the machine that holds the ticket's
// claim.
func TestAMachineRecordsProgressOnlyForItsOwnTickets(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := newBackend(t, &tickets.Config{}).open(t)
	id := file(t, s, "progress")
	_, err := s.EnsureWorkflow(ctx, theUser, &tickets.Workflow{
		Ticket: id, Stage: tickets.StageDevReady,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Dev: "dev"},
	})
	require.NoError(t, err)
	m1, m2 := s.ForMachine("m1", nil), s.ForMachine("m2", nil)
	_, err = m1.Claim(ctx, theUser, id, &tickets.Machine{ID: "m1"})
	require.NoError(t, err)
	progress := &tickets.WorkflowProgress{DeliveredMessageID: 3, AppliedEffects: []string{"stop"}}
	_, err = m2.RecordWorkflowProgress(ctx, theUser, id, "m1", progress)
	require.ErrorIs(t, err, tickets.ErrOtherMachine, "m2's token may not write as m1")
	_, err = m1.RecordWorkflowProgress(ctx, theUser, id, "m2", progress)
	require.ErrorIs(t, err, tickets.ErrOtherMachine, "m1's token may not write as m2")
	w, err := m1.RecordWorkflowProgress(ctx, theUser, id, "m1", progress)
	require.NoError(t, err)
	assert.Equal(t, int64(3), w.DeliveredMessageID)
	assert.Equal(t, []string{"stop"}, w.AppliedEffects)
}
