package conversation

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"
	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/sqlitex/sqlitextest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fixture struct {
	t   *testing.T
	p   *paths.Paths
	clk *clock.Fake
	log *slog.Logger
	*Service
}

func setup(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, p: &paths.Paths{Data: paths.Dir{Path: t.TempDir()}}, clk: clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)), log: slog.New(slog.DiscardHandler)}
	f.open()
	return f
}

func (f *fixture) open() {
	s, err := Open(f.t.Context(), f.p, f.clk, f.log)
	require.NoError(f.t, err)
	f.Service = s
	f.t.Cleanup(func() { require.NoError(f.t, s.Close()) })
}

func (f *fixture) create(scope Scope, title string) *Conversation {
	f.t.Helper()
	c, err := f.Create(f.t.Context(), &New{Scope: scope, Title: title, Settings: Settings{Harness: "scripted"}})
	require.NoError(f.t, err)
	return c
}

func (f *fixture) get(id int64) *Conversation {
	f.t.Helper()
	c, err := f.Get(f.t.Context(), id)
	require.NoError(f.t, err)
	return c
}

func (f *fixture) send(id int64, key, body string) *Message {
	f.t.Helper()
	m, _, err := f.Append(f.t.Context(), id, &Send{Role: "user", Body: body, RequestID: key})
	require.NoError(f.t, err)
	return m
}

func TestRestartAndLostNativeSession(t *testing.T) {
	t.Parallel()
	f := setup(t)
	ctx := t.Context()
	c := f.create(Scope{Ticket, "repo:42"}, "first")
	assert.Equal(t, Developer, c.Settings.Mode)
	assert.Equal(t, f.clk.Now().UnixNano(), c.CreatedAt)
	settings := Settings{Harness: "scripted", Model: "small", Effort: "low", Directory: "work", Mode: Management, Options: map[string]string{"theme": "blue"}}
	f.clk.Advance(time.Hour)
	require.NoError(t, f.Update(ctx, c.ID, &Change{Title: new("renamed"), Pinned: new(true), NativeID: new("opaque"), Settings: &settings}))
	assert.Equal(t, c.CreatedAt, f.get(c.ID).Activity)
	input := &Send{Role: "assistant", RequestID: "reply", Body: "hello", Artifacts: []ArtifactRef{{RevisionID: uuid.NewString()}}}
	m, _, err := f.Append(ctx, c.ID, input)
	require.NoError(t, err)
	assert.Equal(t, input.Artifacts, m.Artifacts)
	assert.Equal(t, f.clk.Now().UnixNano(), m.SentAt)
	require.NoError(t, f.Close())
	f.open()
	got := f.get(c.ID)
	assert.Equal(t, "renamed", got.Title)
	assert.True(t, got.Pinned)
	assert.Equal(t, "opaque", got.NativeID)
	assert.Equal(t, settings, got.Settings)
	assert.Equal(t, m.SentAt, got.Activity)
	f.clk.Advance(time.Hour)
	require.NoError(t, f.Update(ctx, c.ID, &Change{NativeID: new("")}))
	assert.Empty(t, f.get(c.ID).NativeID)
	history, err := f.History(ctx, c.ID, 0, 10)
	require.NoError(t, err)
	assert.Equal(t, []Message{*m}, history)
	again, inserted, err := f.Append(ctx, c.ID, input)
	require.NoError(t, err)
	assert.False(t, inserted)
	assert.Equal(t, m, again)
	assert.Equal(t, m.SentAt, f.get(c.ID).Activity)
	input.Artifacts = nil
	_, _, err = f.Append(ctx, c.ID, input)
	require.ErrorIs(t, err, ErrConflict)
	require.NoError(t, f.Update(ctx, c.ID, &Change{NativeID: new("next")}))
	require.NoError(t, f.Update(ctx, c.ID, &Change{Settings: &Settings{Harness: "other"}}))
	assert.Empty(t, f.get(c.ID).NativeID)
}

func TestConcurrentRetries(t *testing.T) {
	t.Parallel()
	f := setup(t)
	c := f.create(Scope{Kind: Global}, "busy")
	var wg sync.WaitGroup
	var fresh atomic.Int32
	start := make(chan struct{})
	for i := range 48 {
		wg.Go(func() {
			<-start
			key := fmt.Sprint(i % 12)
			_, inserted, err := f.Append(t.Context(), c.ID, &Send{RequestID: key, Role: "user", Body: key})
			assert.NoError(t, err)
			if inserted {
				fresh.Add(1)
			}
		})
	}
	close(start)
	wg.Wait()
	assert.EqualValues(t, 12, fresh.Load())
	rows, err := f.History(t.Context(), c.ID, 0, MaxPage)
	require.NoError(t, err)
	require.Len(t, rows, 12)
	var last int64
	for _, r := range rows {
		assert.Greater(t, r.ID, last)
		last = r.ID
		assert.Equal(t, &r, f.send(c.ID, r.RequestID, r.Body))
	}
	_, _, err = f.Append(t.Context(), c.ID, &Send{RequestID: "1", Role: "user", Body: "changed"})
	require.ErrorIs(t, err, ErrConflict)
}

func TestAppendRollback(t *testing.T) {
	t.Parallel()
	f := setup(t)
	ctx := t.Context()
	c := f.create(Scope{Kind: Global}, "test")
	f.clk.Advance(time.Hour)
	exec := func(query string) {
		require.NoError(t, f.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
			_, err := tx.NewRaw(query).Exec(ctx)
			return err
		}))
	}
	exec("CREATE TRIGGER deny BEFORE UPDATE OF live ON conversations BEGIN SELECT raise(FAIL,'denied'); END")
	_, _, err := f.BeginTurn(ctx, c, &Send{Role: "user", RequestID: "a", Body: "text"})
	require.ErrorContains(t, err, "denied")
	assert.Equal(t, c, f.get(c.ID))
	exec("DROP TRIGGER deny")
	exec("CREATE TRIGGER fail AFTER INSERT ON messages BEGIN SELECT raise(FAIL,'rejected'); END")
	m, _, err := f.BeginTurn(ctx, c, &Send{Role: "user", RequestID: "a", Body: "text"})
	require.ErrorContains(t, err, "rejected")
	assert.Nil(t, m)
	assert.Equal(t, c, f.get(c.ID))
	history, err := f.History(ctx, c.ID, 0, 10)
	require.NoError(t, err)
	assert.Empty(t, history)
	require.NoError(t, f.Update(ctx, c.ID, &Change{Live: new(true)}))
	require.ErrorContains(t, f.RecoverTurns(ctx), "rejected")
	assert.True(t, f.get(c.ID).Live)
	exec("DROP TRIGGER fail")
	assert.Equal(t, f.clk.Now().UnixNano(), f.send(c.ID, "a", "text").SentAt)
}

func TestMigrateExistingHistory(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	data, err := migrations.ReadFile("00001_history.sql")
	require.NoError(t, err)
	p := &paths.Paths{Data: paths.Dir{Path: t.TempDir()}}
	log := slog.New(slog.DiscardHandler)
	db, err := sqlitex.Open(ctx, &sqlitex.Options{Path: p.ConversationsDB(), Logger: log, Migrations: fstest.MapFS{"00001_history.sql": {Data: data}}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		_, err := tx.NewRaw(`INSERT INTO conversations(scope,target,title,settings,created_at,activity)
 VALUES('global','','saved','{"Harness":"fake","Mode":"developer"}',1,2);
 INSERT INTO messages(conversation_id,request_id,role,body,sent_at) VALUES(1,'a','user','before',2);
 INSERT INTO conversations(scope,target,title,settings,created_at,activity) VALUES
 ('global','','Voice chat, 27 December at 12:05 pm','{}',1,2), ('global','','Voice chat, December 27 at 9:05 AM','{}',1,2),
 ('global','','Voice chat, about the 12 dogs','{}',1,2), ('global','','My voice chat, 12:05','{}',1,2),
 ('ticket','7','Voice chat, 27 December at 12:05 pm','{}',1,2)`).Exec(ctx)
		return err
	}))
	require.NoError(t, db.Close())
	s, err := Open(ctx, p, clock.NewFake(time.Now()), log)
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	m, _, err := s.Append(ctx, 1, &Send{RequestID: "a", Role: "user", Body: "before"})
	require.NoError(t, err)
	assert.EqualValues(t, 2, m.SentAt)
	assert.Empty(t, m.Artifacts)
	_, _, err = s.Append(ctx, 1, &Send{RequestID: "b", Role: "user", Artifacts: []ArtifactRef{{RevisionID: uuid.NewString()}}})
	require.NoError(t, err)
	rows, err := s.History(ctx, 1, 0, 10)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, "before", rows[0].Body)
	assert.Len(t, rows[1].Artifacts, 1)
	saved, err := s.Get(ctx, 1)
	require.NoError(t, err)
	assert.False(t, saved.Unnamed)
	for id, unnamed := range map[int64]bool{2: true, 3: true, 4: false, 5: false, 6: false} {
		c, err := s.Get(ctx, id)
		require.NoError(t, err)
		assert.Equal(t, unnamed, c.Unnamed, c.Title)
	}
	_, ok, err := s.BeginTurn(ctx, saved, &Send{Role: "user", RequestID: "c", Body: "after migration"})
	require.NoError(t, err)
	require.True(t, ok)
}

func TestTurnClaimAndRecovery(t *testing.T) {
	t.Parallel()
	f := setup(t)
	ctx := t.Context()
	c := f.create(Scope{Kind: Global}, "chat")
	m, ok, err := f.BeginTurn(ctx, c, &Send{Role: "user", RequestID: "one", Body: "first"})
	require.NoError(t, err)
	require.True(t, ok)
	assert.True(t, f.get(c.ID).Live)
	_, _, err = f.BeginTurn(ctx, c, &Send{Role: "user", RequestID: "two", Body: "second"})
	require.ErrorIs(t, err, ErrUnavailable)
	other := c.Settings
	other.Directory = "elsewhere"
	require.ErrorIs(t, f.Update(ctx, c.ID, &Change{Settings: &other}), ErrUnavailable)
	require.NoError(t, f.Close())
	f.open()
	require.NoError(t, f.RecoverTurns(ctx))
	require.NoError(t, f.RecoverTurns(ctx))
	history, err := f.History(ctx, c.ID, 0, 10)
	require.NoError(t, err)
	require.Len(t, history, 2)
	assert.Equal(t, *m, history[0])
	assert.Equal(t, "system", history[1].Role)
	assert.Contains(t, history[1].Body, "Interrupted")
	_, ok, err = f.BeginTurn(ctx, c, &Send{Role: "user", RequestID: "one", Body: "first"})
	require.NoError(t, err)
	assert.False(t, ok)
	assert.False(t, f.get(c.ID).Live)
	require.NoError(t, f.Update(ctx, c.ID, &Change{NativeID: new("original")}))
	require.NoError(t, f.Update(ctx, c.ID, &Change{Settings: &other}))
	assert.Empty(t, f.get(c.ID).NativeID)
	_, _, err = f.BeginTurn(ctx, c, &Send{Role: "user", RequestID: "two", Body: "second"})
	require.ErrorIs(t, err, ErrUnavailable)
	require.False(t, f.get(c.ID).Live)
	require.NoError(t, f.Update(ctx, c.ID, &Change{Archived: new(true)}))
	_, _, err = f.BeginTurn(ctx, f.get(c.ID), &Send{Role: "user", RequestID: "two", Body: "second"})
	require.ErrorIs(t, err, ErrUnavailable)
}

func TestExcerpt(t *testing.T) {
	t.Parallel()
	f := setup(t)
	c := f.create(Scope{Kind: Global}, "chat")
	f.send(c.ID, "a", "first")
	f.send(c.ID, "b", "prefix"+strings.Repeat("字", 4096))
	rows, err := f.Excerpt(t.Context(), c.ID)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, "first", rows[0].Body)
	assert.Equal(t, "user", rows[1].Role)
	assert.Equal(t, strings.Repeat("字", 4096), rows[1].Body)
}

func TestCreationReceiptAndSnapshot(t *testing.T) {
	t.Parallel()
	f := setup(t)
	ctx := t.Context()
	in := &New{RequestID: "request", Fingerprint: "original", Title: "title", Scope: Scope{Kind: Global}, Settings: Settings{Harness: "fake"}}
	c, err := f.Create(ctx, in)
	require.NoError(t, err)
	again, err := f.Create(ctx, in)
	require.NoError(t, err)
	require.Equal(t, c, again)
	in.Fingerprint = "different"
	_, err = f.Create(ctx, in)
	require.ErrorIs(t, err, ErrConflict)
	_, err = f.Snapshot(ctx, c.ID, 0, MaxPage+1)
	require.ErrorIs(t, err, ErrInvalid)
	m, _, err := f.BeginTurn(ctx, c, &Send{Role: "user", RequestID: "prompt", Body: "hello"})
	require.NoError(t, err)
	page, err := f.Snapshot(ctx, c.ID, 0, 1)
	require.NoError(t, err)
	assert.Zero(t, page.Older)
	assert.True(t, page.Chat.Live)
	assert.Equal(t, []Message{*m}, page.Messages)
}

func TestAStandInName(t *testing.T) {
	t.Parallel()
	f := setup(t)
	ctx := t.Context()
	c, err := f.Create(ctx, &New{Scope: Scope{Global, ""}, Title: "New chat", Unnamed: true, Settings: Settings{Harness: "scripted"}})
	require.NoError(t, err)
	assert.True(t, c.Unnamed)
	require.NoError(t, f.Update(ctx, c.ID, &Change{Pinned: new(true)}))
	assert.True(t, f.get(c.ID).Unnamed, "nobody has named it")
	require.NoError(t, f.Update(ctx, c.ID, &Change{Title: new("Mars"), IfUnnamed: true}))
	assert.False(t, f.get(c.ID).Unnamed)
	require.ErrorIs(t, f.Update(ctx, c.ID, &Change{Title: new("Venus"), IfUnnamed: true}), ErrUnavailable)
	assert.Equal(t, "Mars", f.get(c.ID).Title)
	require.ErrorIs(t, f.Update(ctx, c.ID+1, &Change{Title: new("Venus"), IfUnnamed: true}), ErrMissing)

	// The same words are a name once somebody chose them.
	own := f.create(Scope{Global, ""}, "Scratch")
	require.NoError(t, f.Update(ctx, own.ID, &Change{Title: new("New chat")}))
	require.ErrorIs(t, f.Update(ctx, own.ID, &Change{Title: new("Venus"), IfUnnamed: true}), ErrUnavailable)
	assert.Equal(t, "New chat", f.get(own.ID).Title)
}

func TestATicketRetiredBeforeStoresWereNamedStaysSoInItsOwn(t *testing.T) {
	t.Parallel()
	f := setup(t)
	require.NoError(t, f.Close())
	old := fstest.MapFS{}
	entries, err := migrations.ReadDir(".")
	require.NoError(t, err)
	for _, e := range entries {
		if e.Name() >= "00007" {
			continue
		}
		b, err := migrations.ReadFile(e.Name())
		require.NoError(t, err)
		old[e.Name()] = &fstest.MapFile{Data: b}
	}
	f.p = &paths.Paths{Data: paths.Dir{Path: t.TempDir()}}
	db, err := sqlitex.Open(t.Context(), &sqlitex.Options{Path: f.p.ConversationsDB(), Logger: f.log, Migrations: old})
	require.NoError(t, err)
	require.NoError(t, sqlitextest.Exec(t, db, "INSERT INTO retired_tickets (id) VALUES ('3')"))
	require.NoError(t, db.Close())
	f.open()
	chat := func() error {
		_, err := f.Create(t.Context(), &New{Scope: Scope{Kind: Ticket, Target: "3"}, Title: "t", Settings: Settings{Harness: "fake"}})
		return err
	}
	require.ErrorContains(t, chat(), "ticket expired")
	require.NoError(t, f.UseTicketStore(t.Context(), "s0000000001"))
	require.ErrorContains(t, chat(), "ticket expired")
	require.NoError(t, f.UseTicketStore(t.Context(), state.ServerTickets))
	require.NoError(t, chat())
}
