package state_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

func TestCursorsArePerSystem(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	_, ok, err := f.Cursors.Get(ctx, "local")
	require.NoError(t, err)
	assert.False(t, ok)

	require.NoError(t, f.Cursors.Set(ctx, "local", "17"))
	require.NoError(t, f.Cursors.Set(ctx, "slop-tickets", "abc"))
	require.NoError(t, f.Cursors.Set(ctx, "local", "18"))

	pos, ok, err := f.Cursors.Get(ctx, "local")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "18", pos)
	pos, _, err = f.Cursors.Get(ctx, "slop-tickets")
	require.NoError(t, err)
	assert.Equal(t, "abc", pos)
}

// Migration 00007 keys the ticket feed's cursor by system: local mode's,
// kept under "tickets" before, moves to "local", so a daemon upgraded
// mid-feed resumes where it was. Another system's cursor is left alone.
func TestTheCursorMigrationKeepsLocalModesPlace(t *testing.T) {
	t.Parallel()
	path := t.TempDir() + "/state.db"
	ctx := context.Background()
	before, err := sqlitex.Open(ctx, &sqlitex.Options{Path: path, Migrations: migrationsUpTo(t, 6), Logger: discardLogger()})
	require.NoError(t, err)
	old := state.New(before, newFakeClock())
	require.NoError(t, old.Cursors.Set(ctx, "tickets", "00000000000000000042"))
	require.NoError(t, old.Cursors.Set(ctx, "slop-tickets https://x acme", "tok"))
	require.NoError(t, old.Queue.PushFront(ctx, state.PoolNormal, "42"))
	require.NoError(t, before.Close())

	db, err := sqlitex.Open(ctx, &sqlitex.Options{Path: path, Migrations: state.Migrations(), Logger: discardLogger()})
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	s := state.New(db, newFakeClock())
	pos, ok, err := s.Cursors.Get(ctx, "local")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "00000000000000000042", pos)
	_, ok, err = s.Cursors.Get(ctx, "tickets")
	require.NoError(t, err)
	assert.False(t, ok)
	pos, _, err = s.Cursors.Get(ctx, "slop-tickets https://x acme")
	require.NoError(t, err)
	assert.Equal(t, "tok", pos)
	queued, err := s.Queue.List(ctx, state.PoolNormal)
	require.NoError(t, err)
	assert.Equal(t, ident.TicketID("42"), queued[0].Ticket, "local ticket ids are as they were")
}

// The machine id is made once and kept: a new one would orphan the claims
// the old one holds.
func TestMachineIDIsMadeOnceAndKept(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := t.TempDir() + "/state.db"
	opts := &state.Options{Path: path, Logger: discardLogger(), Clock: newFakeClock()}
	s, err := state.Open(ctx, opts)
	require.NoError(t, err)
	first, err := s.Settings.MachineID(ctx)
	require.NoError(t, err)
	assert.Len(t, first, 32)
	again, err := s.Settings.MachineID(ctx)
	require.NoError(t, err)
	assert.Equal(t, first, again)
	require.NoError(t, s.Close())

	s, err = state.Open(ctx, opts)
	require.NoError(t, err)
	defer func() { _ = s.Close() }()
	reopened, err := s.Settings.MachineID(ctx)
	require.NoError(t, err)
	assert.Equal(t, first, reopened)

	other := newFixture(t)
	elsewhere, err := other.Settings.MachineID(ctx)
	require.NoError(t, err)
	assert.NotEqual(t, first, elsewhere, "each installation has its own")
}

func TestAutonomySetting(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	_, ok, err := f.Settings.Autonomy(ctx)
	require.NoError(t, err)
	assert.False(t, ok, "unset: the config's default applies")

	for _, want := range []bool{true, false, true} {
		require.NoError(t, f.Settings.SetAutonomy(ctx, want))
		got, ok, err := f.Settings.Autonomy(ctx)
		require.NoError(t, err)
		assert.True(t, ok)
		assert.Equal(t, want, got)
	}
}

func TestHarnessLimitsKeepTheLatestPerHarness(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	got, err := f.Settings.HarnessLimits(ctx)
	require.NoError(t, err)
	assert.Empty(t, got)

	require.NoError(t, f.Settings.SetAutonomy(ctx, true))
	require.NoError(t, f.Settings.SetHarnessLimit(ctx, &state.HarnessLimit{Harness: "codex", Window: "codex/primary", UsedPercent: 40, ResetsAt: t0.Add(time.Hour), ReportedAt: t0}))
	require.NoError(t, f.Settings.SetHarnessLimit(ctx, &state.HarnessLimit{Harness: "claude-code", UsedPercent: 90, ReportedAt: t0}))
	require.NoError(t, f.Settings.SetHarnessLimit(ctx, &state.HarnessLimit{Harness: "codex", Window: "codex/secondary", UsedPercent: 3, ReportedAt: t0}))
	require.NoError(t, f.Settings.SetHarnessLimit(ctx, &state.HarnessLimit{Harness: "codex", Window: "codex/primary", UsedPercent: 96, ResetsAt: t0.Add(2 * time.Hour), ReportedAt: t0.Add(time.Minute)}))
	got, err = f.Settings.HarnessLimits(ctx)
	require.NoError(t, err)
	assert.Equal(t, []state.HarnessLimit{
		{Harness: "claude-code", UsedPercent: 90, ReportedAt: t0},
		{Harness: "codex", Window: "codex/primary", UsedPercent: 96, ResetsAt: t0.Add(2 * time.Hour), ReportedAt: t0.Add(time.Minute)},
		{Harness: "codex", Window: "codex/secondary", UsedPercent: 3, ReportedAt: t0},
	}, got, "the autonomy setting isn't a limit")
	require.Error(t, f.Settings.SetHarnessLimit(ctx, &state.HarnessLimit{UsedPercent: 1}))
	require.Error(t, f.Settings.SetHarnessLimit(ctx, &state.HarnessLimit{Harness: "a/b"}))
}

func TestStateSurvivesAReopen(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := t.TempDir() + "/state.db"
	opts := &state.Options{Path: path, Logger: discardLogger(), Clock: newFakeClock()}

	s, err := state.Open(ctx, opts)
	require.NoError(t, err)
	require.NoError(t, s.Settings.SetAutonomy(ctx, true))
	require.NoError(t, s.Queue.PushFront(ctx, state.PoolNormal, "7"))
	require.NoError(t, s.Close())

	s, err = state.Open(ctx, opts)
	require.NoError(t, err)
	defer func() { _ = s.Close() }()
	on, ok, err := s.Settings.Autonomy(ctx)
	require.NoError(t, err)
	assert.True(t, ok && on)
	list, err := s.Queue.List(ctx, state.PoolNormal)
	require.NoError(t, err)
	assert.Equal(t, []state.QueuedTicket{{Ticket: "7", Pool: state.PoolNormal, Front: true, EnqueuedAt: t0}}, list)
}

func TestOpenNeedsAClock(t *testing.T) {
	t.Parallel()
	_, err := state.Open(context.Background(), &state.Options{Path: t.TempDir() + "/x.db", Logger: discardLogger()})
	assert.Error(t, err)
}

func TestTranscripts(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	add := func(path string, agent string, retain time.Duration) {
		t.Helper()
		require.NoError(t, f.Transcripts.Add(ctx, &state.NewTranscript{
			Path: path, Agent: ident.AgentID(agent), Ticket: "1", RetainUntil: t0.Add(retain),
		}))
	}
	add("/t/a1-1.jsonl", "a1", time.Hour)
	add("/t/a1-2.jsonl", "a1", 2*time.Hour)
	add("/t/a2.jsonl", "a2", 3*time.Hour)

	mine, err := f.Transcripts.ForAgent(ctx, "a1")
	require.NoError(t, err)
	require.Len(t, mine, 2)
	assert.Equal(t, state.Transcript{Path: "/t/a1-1.jsonl", Agent: "a1", Ticket: "1", RetainUntil: t0.Add(time.Hour), CreatedAt: t0}, mine[0])

	expired, err := f.Transcripts.Expired(ctx, t0.Add(2*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, []string{"/t/a1-1.jsonl", "/t/a1-2.jsonl"}, []string{expired[0].Path, expired[1].Path}, "at the deadline counts")
	assert.Len(t, expired, 2)

	// Re-adding a path extends it.
	add("/t/a1-1.jsonl", "a1", 10*time.Hour)
	expired, err = f.Transcripts.Expired(ctx, t0.Add(2*time.Hour))
	require.NoError(t, err)
	require.Len(t, expired, 1)
	assert.Equal(t, "/t/a1-2.jsonl", expired[0].Path)

	require.NoError(t, f.Transcripts.Remove(ctx, "/t/a1-2.jsonl"))
	assert.ErrorIs(t, f.Transcripts.Remove(ctx, "/t/a1-2.jsonl"), state.ErrNotFound)
}
