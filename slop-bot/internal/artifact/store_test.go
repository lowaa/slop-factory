package artifact

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"testing/iotest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/go-server-kit/objectstore"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths/pathstest"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/state/statetest"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/sqlitex/sqlitextest"
)

func fixture(t *testing.T) (*Options, ident.Principal) {
	t.Helper()
	p := pathstest.Linux(t, t.TempDir(), "/run/test")
	logger := slog.New(slog.DiscardHandler)
	statetest.SeedState(t, p.StateDB())
	db, err := state.Open(t.Context(), &state.Options{Path: p.StateDB(), Logger: logger, Clock: clock.Real{}})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	by := ident.AgentPrincipal("t1-aaaaaa", "1")
	_, err = db.Agents.Create(t.Context(), &state.NewAgent{ID: by.Agent, Ticket: by.Ticket, TokenHash: strings.Repeat("a", 64),
		Harness: "claude-code", Driver: "stream-json", Pool: state.PoolNormal, State: state.StateStarting,
		Worktrees: []state.Worktree{{Repo: "one", Path: "/one", Branch: "feature", Primary: true}, {Repo: "two", Path: "/two", Branch: "feature"}}})
	require.NoError(t, err)
	return &Options{Agents: db.Agents, Paths: p, Clock: clock.Real{}, Logger: logger, MaxBytes: 5, TotalBytes: 6}, by
}

func openStore(t *testing.T, o *Options) *Store {
	t.Helper()
	s, err := Open(t.Context(), o)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.Close()) })
	return s
}

func keys(t *testing.T, s *Store) []string {
	t.Helper()
	var got []string
	require.NoError(t, s.objects.List(t.Context(), func(o objectstore.Object) error { got = append(got, o.Key); return nil }))
	return got
}

func TestFailedUploadsLeaveNoBytesOrReservations(t *testing.T) {
	t.Parallel()
	o, by := fixture(t)
	s := openStore(t, o)
	ctx := t.Context()
	for _, u := range []*Upload{
		{Title: "a", Size: 5, Body: strings.NewReader("tiny")},
		{Title: "a", Size: 1, Body: strings.NewReader("extra")},
		{Title: "a", Size: 5, Body: iotest.ErrReader(io.ErrClosedPipe)},
		{Title: "a", Size: -1}, {Title: "a", Size: 6}, {Title: "a\nb"}, {Title: " "}, {Title: strings.Repeat("a", 257)},
	} {
		_, err := s.Add(ctx, by, u)
		require.Error(t, err)
	}
	exec := func(query string) {
		require.NoError(t, s.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
			_, err := tx.NewRaw(query).Exec(ctx)
			return err
		}))
	}
	exec("CREATE TRIGGER fail BEFORE INSERT ON revisions BEGIN SELECT RAISE(ABORT,'cannot publish'); END")
	_, err := s.Add(ctx, by, &Upload{Title: "a", Size: 5, Body: strings.NewReader("hello")})
	require.ErrorContains(t, err, "cannot publish")
	exec("DROP TRIGGER fail")
	assert.Empty(t, keys(t, s))
	list, err := s.List(ctx, by, "1")
	require.NoError(t, err)
	assert.Empty(t, list)
	first, err := s.Add(ctx, by, &Upload{Title: "a", Size: 5, Body: strings.NewReader("hello")})
	require.NoError(t, err)
	assert.Equal(t, int64(1), first.Revision)
	assert.Equal(t, "one", first.Repo)
	second, err := s.Add(ctx, by, &Upload{Title: "a", Repo: "two", Size: 1, Body: strings.NewReader("x")})
	require.NoError(t, err)
	assert.NotEqual(t, first.Series, second.Series)
	assert.Equal(t, int64(1), second.Revision)
	_, err = s.Add(ctx, by, &Upload{Title: "b", Size: 1, Body: strings.NewReader("x")})
	assert.ErrorIs(t, err, ErrQuota)
	assert.ElementsMatch(t, []string{first.ID, second.ID}, keys(t, s))
}

func TestRecoverInterruptedPublication(t *testing.T) {
	t.Parallel()
	o, by := fixture(t)
	ctx := t.Context()
	s, err := Open(ctx, o)
	require.NoError(t, err)
	func() {
		defer func() { require.NoError(t, s.Close()) }()
		require.NoError(t, s.reserve(ctx, &Revision{ID: "in-flight", Size: 5}))
		require.NoError(t, s.objects.PutIfAbsent(ctx, "in-flight", strings.NewReader("hello"), 5))
		require.NoError(t, s.reserve(ctx, &Revision{ID: "no-bytes", Size: 1}))
	}()
	// Simulate a crash before the kit links its private temporary file.
	shard := filepath.Join(o.Paths.ObjectsDir(), "ab")
	require.NoError(t, os.MkdirAll(shard, 0o700))
	staging := filepath.Join(shard, ".upload-"+rand.Text())
	keep := filepath.Join(shard, ".upload-note")
	require.NoError(t, os.WriteFile(staging, []byte("x"), 0o600))
	require.NoError(t, os.WriteFile(keep, []byte("keep"), 0o600))
	link := filepath.Join(shard, ".upload-"+rand.Text())
	require.NoError(t, os.Symlink(keep, link))
	s = openStore(t, o)
	assert.NoFileExists(t, staging)
	assert.FileExists(t, keep)
	assert.FileExists(t, link)
	assert.Empty(t, keys(t, s))
	r, err := s.Add(ctx, by, &Upload{Title: "a", Size: 5, Body: strings.NewReader("hello")})
	require.NoError(t, err)
	got, body, err := s.Get(ctx, ident.UserPrincipal(), r.ID)
	require.NoError(t, err)
	defer func() { _ = body.Close() }()
	assert.Equal(t, r, got)
	data, err := io.ReadAll(body)
	require.NoError(t, err)
	assert.Equal(t, "hello", string(data))
}

func TestArtifactStoreEnforcesScope(t *testing.T) {
	t.Parallel()
	o, by := fixture(t)
	s := openStore(t, o)
	ctx := t.Context()
	_, err := s.Add(ctx, ident.UserPrincipal(), &Upload{Title: "a"})
	assert.ErrorIs(t, err, ErrScope)
	_, err = s.Add(ctx, ident.AgentPrincipal(by.Agent, "2"), &Upload{Title: "a"})
	assert.ErrorIs(t, err, ErrScope)
	_, err = s.Add(ctx, by, &Upload{Title: "a", Repo: "other"})
	assert.ErrorIs(t, err, ErrScope)
	_, err = s.List(ctx, by, "2")
	assert.ErrorIs(t, err, ErrScope)
	_, _, err = s.Get(ctx, by, "missing")
	assert.ErrorIs(t, err, ErrScope)
	_, _, err = s.Get(ctx, ident.UserPrincipal(), "missing")
	assert.ErrorIs(t, err, ErrMissing)
}

type blockedReader struct {
	reading chan struct{}
	release chan struct{}
}

func (b *blockedReader) Read([]byte) (int, error) {
	close(b.reading)
	<-b.release
	return 0, errors.New("transfer interrupted")
}

func TestInFlightUploadCountsAgainstQuota(t *testing.T) {
	t.Parallel()
	o, by := fixture(t)
	ctx := t.Context()
	s := openStore(t, o)
	b := &blockedReader{reading: make(chan struct{}), release: make(chan struct{})}
	done := make(chan error, 1)
	go func() {
		_, err := s.Add(ctx, by, &Upload{Title: "a", Size: 5, Body: b})
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("upload exited early: %v", err)
	case <-b.reading:
	}
	_, err := s.Add(ctx, by, &Upload{Title: "b", Size: 2, Body: strings.NewReader("ab")})
	close(b.release)
	assert.ErrorIs(t, err, ErrQuota)
	assert.ErrorContains(t, <-done, "transfer interrupted")
	assert.Empty(t, keys(t, s))
}

func TestFailedReservationCleanupIsInternal(t *testing.T) {
	t.Parallel()
	o, by := fixture(t)
	s := openStore(t, o)
	ctx := t.Context()
	require.NoError(t, s.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		_, err := tx.NewRaw("CREATE TRIGGER fail BEFORE DELETE ON objects BEGIN SELECT RAISE(ABORT,'cannot release'); END").Exec(ctx)
		return err
	}))
	_, err := s.Add(ctx, by, &Upload{Title: "a", Size: 5, Body: strings.NewReader("tiny")})
	require.ErrorContains(t, err, "cannot release")
	assert.NotErrorIs(t, err, ErrInvalid)
}

func TestPrivateAttachmentsAndPages(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	o, agent := fixture(t)
	s := openStore(t, o)
	user := ident.UserPrincipal()
	u := &Upload{Title: "name", Body: strings.NewReader("")}
	_, err := s.Attach(ctx, agent, u)
	assert.ErrorIs(t, err, ErrScope)
	_, _, err = s.Page(ctx, agent, "", "")
	assert.ErrorIs(t, err, ErrScope)
	var ids []string
	for range 51 {
		r, err := s.Attach(ctx, user, u)
		require.NoError(t, err)
		require.Equal(t, r.ID, r.Series)
		ids = append(ids, r.ID)
	}
	rows, next, err := s.Page(ctx, user, "", "")
	require.NoError(t, err)
	assert.Len(t, rows, 50)
	assert.Equal(t, ids[49], next)
	rows, next, err = s.Page(ctx, user, "", next)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, ids[50], rows[0].ID)
	assert.Empty(t, next)
	_, err = s.Show(ctx, agent, ids[0])
	assert.ErrorIs(t, err, ErrMissing)
	r, err := s.Add(ctx, agent, u)
	require.NoError(t, err)
	rows, _, err = s.Page(ctx, user, r.Ticket, ids[0])
	require.NoError(t, err)
	assert.Empty(t, rows)
	rows, _, err = s.Page(ctx, user, "", r.ID)
	require.NoError(t, err)
	assert.Empty(t, rows)
}

func TestCollectCannotRemovePublishedBytes(t *testing.T) {
	t.Parallel()
	o, by := fixture(t)
	s := openStore(t, o)
	ctx := t.Context()
	item, err := s.Add(ctx, by, &Upload{Title: "live", Body: strings.NewReader("live"), Size: 4})
	require.NoError(t, err)
	require.NoError(t, s.Collect(ctx, item.ID))
	assert.Equal(t, []string{item.ID}, keys(t, s))
}

func TestATicketsAttachmentsGoWithIt(t *testing.T) {
	t.Parallel()
	o, agent := fixture(t)
	s := openStore(t, o)
	ctx := t.Context()
	user := ident.UserPrincipal()
	item := func() *Upload { return &Upload{Title: "a", Size: 1, Body: strings.NewReader("a")} }

	mine, err := s.AttachToTicket(ctx, user, "1", item())
	require.NoError(t, err)
	theirs, err := s.AttachToTicket(ctx, agent, "1", item())
	require.NoError(t, err)
	other, err := s.AttachToTicket(ctx, user, "2", item())
	require.NoError(t, err)
	private, err := s.Attach(ctx, user, item())
	require.NoError(t, err)
	work, err := s.Add(ctx, agent, item())
	require.NoError(t, err)

	_, err = s.AttachToTicket(ctx, agent, "2", item())
	require.ErrorIs(t, err, ErrScope, "an agent attaches only to its own ticket")
	_, err = s.AttachToTicket(ctx, ident.AgentPrincipal("t1-bbbbbb", "1"), "1", item())
	require.Error(t, err, "an unknown agent")
	_, err = s.AttachToTicket(ctx, user, "", item())
	require.ErrorIs(t, err, ErrScope)
	_, err = s.Resolve(ctx, user, Reference{ID: mine.ID})
	require.ErrorIs(t, err, ErrMissing, "a ticket's isn't a private input")
	page, _, err := s.Page(ctx, user, "", "")
	require.NoError(t, err)
	require.Len(t, page, 1, "only the private input")
	assert.Equal(t, private.ID, page[0].ID)

	require.ErrorIs(t, s.DropTicket(ctx, ""), ErrScope, "it would drop every private input")
	require.NoError(t, s.DropTicket(ctx, "1"))
	require.NoError(t, s.DropTicket(ctx, "1"), "nothing left to drop")
	assert.ElementsMatch(t, []string{other.ID, private.ID, work.ID}, keys(t, s))
	for _, gone := range []string{mine.ID, theirs.ID} {
		_, _, err = s.Get(ctx, user, gone)
		require.ErrorIs(t, err, ErrMissing)
	}
	_, err = s.AttachToTicket(ctx, user, "2", item())
	require.NoError(t, err, "what was dropped no longer counts towards the quota")
	_, err = s.AttachToTicket(ctx, user, "2", &Upload{Title: "a", Size: 3, Body: strings.NewReader("abc")})
	require.ErrorIs(t, err, ErrQuota)
}

func TestATicketRetiredBeforeStoresWereNamedStaysSoInItsOwn(t *testing.T) {
	t.Parallel()
	o, _ := fixture(t)
	old := fstest.MapFS{}
	entries, err := migrations.ReadDir(".")
	require.NoError(t, err)
	for _, e := range entries {
		if e.Name() >= "00005" {
			continue
		}
		b, err := migrations.ReadFile(e.Name())
		require.NoError(t, err)
		old[e.Name()] = &fstest.MapFile{Data: b}
	}
	db, err := sqlitex.Open(t.Context(), &sqlitex.Options{Path: o.Paths.ArtifactsDB(), Logger: o.Logger, Migrations: old})
	require.NoError(t, err)
	require.NoError(t, sqlitextest.Exec(t, db, "INSERT INTO retired_tickets (id) VALUES ('3')"))
	require.NoError(t, db.Close())
	s := openStore(t, o)
	attach := func() error {
		_, err := s.AttachToTicket(t.Context(), ident.UserPrincipal(), "3", &Upload{Title: "x", Size: 1, Body: strings.NewReader("x")})
		return err
	}
	require.ErrorContains(t, attach(), "ticket expired")
	require.NoError(t, s.UseTicketStore(t.Context(), "s0000000001"))
	require.ErrorContains(t, attach(), "ticket expired")
	require.NoError(t, s.UseTicketStore(t.Context(), state.ServerTickets))
	require.NoError(t, attach())
}
