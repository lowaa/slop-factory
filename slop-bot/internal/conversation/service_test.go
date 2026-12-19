package conversation

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"
	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex"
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
	exec("CREATE TRIGGER fail AFTER INSERT ON messages BEGIN SELECT raise(FAIL,'rejected'); END")
	m, _, err := f.Append(ctx, c.ID, &Send{RequestID: "a", Role: "user", Body: "text"})
	require.ErrorContains(t, err, "rejected")
	assert.Nil(t, m)
	assert.Equal(t, c, f.get(c.ID))
	history, err := f.History(ctx, c.ID, 0, 10)
	require.NoError(t, err)
	assert.Empty(t, history)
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
 INSERT INTO messages(conversation_id,request_id,role,body,sent_at) VALUES(1,'a','user','before',2)`).Exec(ctx)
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
}
