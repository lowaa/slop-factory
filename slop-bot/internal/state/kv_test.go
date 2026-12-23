package state_test

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
)

func TestCursorsArePerSystem(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	_, ok, err := f.Cursors.Get(ctx, "local")
	require.NoError(t, err)
	assert.False(t, ok)

	require.NoError(t, f.Cursors.Set(ctx, "local", "17"))
	require.NoError(t, f.Cursors.Set(ctx, "another-system", "abc"))
	require.NoError(t, f.Cursors.Set(ctx, "local", "18"))

	pos, ok, err := f.Cursors.Get(ctx, "local")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "18", pos)
	pos, _, err = f.Cursors.Get(ctx, "another-system")
	require.NoError(t, err)
	assert.Equal(t, "abc", pos)
	positions, err := f.Cursors.Positions(ctx, "another-")
	require.NoError(t, err)
	assert.Equal(t, []string{"abc"}, positions)
}

// Migration 00008 keys the ticket feed's cursor by system: local mode's,
// kept under "tickets" before, moves to "local", so a daemon upgraded
// mid-feed resumes where it was. Another system's cursor is left alone.
func TestTheCursorMigrationKeepsLocalModesPlace(t *testing.T) {
	t.Parallel()
	path := t.TempDir() + "/state.db"
	ctx := context.Background()
	before, err := sqlitex.Open(ctx, &sqlitex.Options{Path: path, Migrations: migrationsUpTo(t, 7), Logger: discardLogger()})
	require.NoError(t, err)
	old := state.New(before, newFakeClock())
	require.NoError(t, old.Cursors.Set(ctx, "tickets", "00000000000000000042"))
	require.NoError(t, old.Cursors.Set(ctx, "another-system", "tok"))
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
	pos, _, err = s.Cursors.Get(ctx, "another-system")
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

func TestOutageToldSetting(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	told, err := f.Settings.OutageTold(ctx)
	require.NoError(t, err)
	assert.False(t, told, "unset")
	for _, want := range []bool{true, false} {
		require.NoError(t, f.Settings.SetOutageTold(ctx, want))
		told, err = f.Settings.OutageTold(ctx)
		require.NoError(t, err)
		assert.Equal(t, want, told)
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

func TestTheDefaultHarnessOverrideIsSetAndDroppedWithItsEvents(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	got, err := f.Settings.DefaultHarness(ctx)
	require.NoError(t, err)
	assert.Empty(t, got, "none until one is set")

	var befores []string
	change := func(name string) error {
		return f.Settings.ChangeDefaultHarness(ctx, &state.DefaultHarnessChange{Name: name, Check: func(before string) ([]*state.NewEvent, error) {
			befores = append(befores, before)
			return []*state.NewEvent{{Type: "default_harness.changed"}}, nil
		}})
	}
	require.NoError(t, change("codex"))
	require.NoError(t, change("pi"))
	got, err = f.Settings.DefaultHarness(ctx)
	require.NoError(t, err)
	assert.Equal(t, "pi", got)
	require.NoError(t, change(""))
	got, err = f.Settings.DefaultHarness(ctx)
	require.NoError(t, err)
	assert.Empty(t, got)
	assert.Equal(t, []string{"", "codex", "pi"}, befores)
	evs, err := f.Events.ReadAfter(ctx, 0, 0)
	require.NoError(t, err)
	assert.Len(t, evs, 3)
}

// A refused change writes neither the override nor its events.
func TestARefusedDefaultHarnessChangeWritesNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	refused := errors.New("refused")
	err := f.Settings.ChangeDefaultHarness(ctx, &state.DefaultHarnessChange{Name: "codex", Check: func(string) ([]*state.NewEvent, error) {
		return nil, refused
	}})
	require.ErrorIs(t, err, refused)
	got, err := f.Settings.DefaultHarness(ctx)
	require.NoError(t, err)
	assert.Empty(t, got)
	evs, err := f.Events.ReadAfter(ctx, 0, 0)
	require.NoError(t, err)
	assert.Empty(t, evs)
}

func TestDefaultHarnessAndEventRollBackTogether(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	change := func(name string) error {
		return f.Settings.ChangeDefaultHarness(ctx, &state.DefaultHarnessChange{Name: name, Check: func(string) ([]*state.NewEvent, error) {
			return []*state.NewEvent{{Type: "default_harness.changed"}}, nil
		}})
	}
	require.NoError(t, change("codex"))
	require.NoError(t, f.exec(t, `CREATE TRIGGER no_reset BEFORE DELETE ON settings
		BEGIN SELECT RAISE(ABORT, 'reset refused'); END`))
	require.ErrorContains(t, change(""), "reset refused")
	require.NoError(t, f.exec(t, `CREATE TRIGGER no_events BEFORE INSERT ON events
		BEGIN SELECT RAISE(ABORT, 'events refused'); END`))
	require.ErrorContains(t, change("pi"), "events refused")
	got, err := f.Settings.DefaultHarness(ctx)
	require.NoError(t, err)
	assert.Equal(t, "codex", got)
	evs, err := f.Events.ReadAfter(ctx, 0, 0)
	require.NoError(t, err)
	assert.Len(t, evs, 1)
}

func TestUnreadableHarnessSettingsAreNotTreatedAsUnset(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	require.NoError(t, f.exec(t, `INSERT INTO settings (key, value, updated_at) VALUES ('limit.pi/week', 'broken', 1)`))
	_, err := f.Settings.HarnessLimits(ctx)
	require.ErrorContains(t, err, "limit.pi/week")
	require.NoError(t, f.exec(t, "DROP TABLE settings"))
	_, err = f.Settings.HarnessLimits(ctx)
	require.ErrorContains(t, err, "reading harness limits")
	_, err = f.Settings.DefaultHarness(ctx)
	require.ErrorContains(t, err, "reading setting harness.default")
	err = f.Settings.ChangeDefaultHarness(ctx, &state.DefaultHarnessChange{Name: "pi", Check: func(string) ([]*state.NewEvent, error) {
		t.Fatal("cannot change an unreadable override")
		return nil, nil
	}})
	require.ErrorContains(t, err, "reading setting harness.default")
}

func TestReadMachineIDReadsTheFileAsItIs(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := t.TempDir() + "/state.db"
	_, ok, err := state.ReadMachineID(ctx, path)
	require.NoError(t, err)
	assert.False(t, ok)
	assert.NoFileExists(t, path)

	s, err := state.Open(ctx, &state.Options{Path: path, Logger: discardLogger(), Clock: newFakeClock()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	_, ok, err = state.ReadMachineID(ctx, path)
	require.NoError(t, err)
	assert.False(t, ok, "reading makes none")
	made, err := s.Settings.MachineID(ctx)
	require.NoError(t, err)
	got, ok, err := state.ReadMachineID(ctx, path)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, made, got)
}

func TestReadMachineIDOfAFileThatIsNoDatabase(t *testing.T) {
	t.Parallel()
	path := t.TempDir() + "/state.db"
	require.NoError(t, os.WriteFile(path, []byte("not a database, and longer than its header would be"), 0o600))
	_, _, err := state.ReadMachineID(context.Background(), path)
	require.ErrorContains(t, err, "reading the machine id")
}
