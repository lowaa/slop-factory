package local_test

import (
	"context"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/conformance"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/local"
	"github.com/lowaa/slop-factory/ticketing/sqlitex/sqlitextest"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

var t0 = time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)

// backend is one database file; each Open is a new System over it, as a
// restarted daemon would open it.
type backend struct {
	path  string
	cfg   tickets.Config
	clock clock.Clock
}

func newBackend(t *testing.T, cfg *tickets.Config) *backend {
	return &backend{path: filepath.Join(t.TempDir(), "tickets.db"), cfg: *cfg, clock: clock.NewFake(t0)}
}

func (b *backend) Open(t *testing.T) tickets.TicketingSystem { return b.open(t) }

func (b *backend) open(t *testing.T) *local.System {
	t.Helper()
	s, err := local.Open(context.Background(), &local.Options{
		Path: b.path, Config: b.cfg, Logger: slog.New(slog.DiscardHandler), Clock: b.clock,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// HoldComment implements conformance.WriteHolder.
func (b *backend) HoldComment(t *testing.T, sys tickets.TicketingSystem, ticket ident.TicketID, body string) func() error {
	t.Helper()
	s, ok := sys.(*local.System)
	require.True(t, ok)
	commit, err := local.HoldComment(t.Context(), s, ticket, body)
	require.NoError(t, err)
	return commit
}

// SerialisesWrites implements conformance.WriteHolder: SQLite has one
// writer.
func (b *backend) SerialisesWrites() bool { return true }

var _ conformance.WriteHolder = (*backend)(nil)

func newConformanceBackend(t *testing.T, cfg *tickets.Config) conformance.Backend {
	return newBackend(t, cfg)
}

func TestConformance(t *testing.T) {
	t.Parallel()
	conformance.Run(t, newConformanceBackend)
	conformance.RunSharing(t, newConformanceBackend)
	conformance.RunReleases(t, newConformanceBackend)
	conformance.RunDependents(t, newConformanceBackend)
	conformance.RunDependentsRetried(t, newConformanceBackend)
	conformance.RunStores(t, newConformanceBackend)
}

// machineBackend opens local systems through a machine view, the way a
// slop-tickets caller reaches its store; the conformance suite runs the same
// progress checks on both the direct local store and this claimed side.
type machineBackend struct{ inner *backend }

func (b *machineBackend) Open(t *testing.T) tickets.TicketingSystem {
	s := b.inner.open(t)
	return machineSystem{TicketingSystem: s, raw: s}
}

type machineSystem struct {
	tickets.TicketingSystem
	raw *local.System
}

func (m machineSystem) RecordWorkflowProgress(ctx context.Context, by ident.Principal, id ident.TicketID, machine ident.MachineID, progress *tickets.WorkflowProgress) (*tickets.Workflow, error) {
	return m.raw.ForMachine(machine, nil).RecordWorkflowProgress(ctx, by, id, machine, progress)
}

func newMachineConformanceBackend(t *testing.T, cfg *tickets.Config) conformance.Backend {
	return &machineBackend{inner: newBackend(t, cfg)}
}

func TestConformanceMachineProgress(t *testing.T) {
	t.Parallel()
	conformance.Run(t, newMachineConformanceBackend)
	conformance.RunDependents(t, newMachineConformanceBackend)
	conformance.RunDependentsRetried(t, newMachineConformanceBackend)
}

// One SQLite writer makes one order across tickets, which local mode keeps.
func TestConformanceTotalOrder(t *testing.T) {
	t.Parallel()
	conformance.RunTotalOrder(t, newConformanceBackend)
}

func TestOpenNeedsALoggerAndAClock(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "x.db")
	_, err := local.Open(context.Background(), nil)
	require.Error(t, err)
	_, err = local.Open(context.Background(), &local.Options{Path: path, Clock: clock.Real{}})
	require.Error(t, err)
	_, err = local.Open(context.Background(), &local.Options{Path: path, Logger: slog.New(slog.DiscardHandler)})
	require.Error(t, err)
}

// Timestamps come from the injected clock, not the wall.
func TestTimestampsAreTheClocks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fake := clock.NewFake(t0)
	b := &backend{path: filepath.Join(t.TempDir(), "x.db"), clock: fake}
	s := b.open(t)

	created, err := s.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "x"})
	require.NoError(t, err)
	assert.True(t, created.CreatedAt.Equal(t0))
	assert.True(t, created.UpdatedAt.Equal(t0))

	fake.Advance(time.Hour)
	updated, err := s.Update(ctx, ident.UserPrincipal(), created.ID, &tickets.TicketChange{Title: ptr("y")})
	require.NoError(t, err)
	assert.True(t, updated.CreatedAt.Equal(t0))
	assert.True(t, updated.UpdatedAt.Equal(t0.Add(time.Hour)))
	comment, err := s.Comment(ctx, ident.UserPrincipal(), created.ID, "hi")
	require.NoError(t, err)
	assert.True(t, comment.CreatedAt.Equal(t0.Add(time.Hour)))

	require.NoError(t, s.Start(ctx, ""))
	ev := <-s.Events()
	assert.True(t, ev.At.Equal(t0))
}

// The tickets survive a restart: they are in the file, not the System.
func TestTicketsSurviveAReopen(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	b := &backend{path: filepath.Join(t.TempDir(), "x.db"), clock: clock.NewFake(t0)}
	first := b.open(t)
	work, err := first.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "kept"})
	require.NoError(t, err)
	require.NoError(t, first.Close())

	got, err := b.open(t).Get(ctx, work.ID)
	require.NoError(t, err)
	assert.Equal(t, work, got)
}

// A child ticket that commented on its parent leaves a comment row whose
// author_ticket points at the child; deleting the child must clear that row
// rather than hit the foreign key and fail.
func TestDeletingATicketClearsItsCommentsOnOtherTickets(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	b := &backend{path: filepath.Join(t.TempDir(), "x.db"), clock: clock.NewFake(t0)}
	s := b.open(t)
	parent, err := s.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "epic"})
	require.NoError(t, err)
	child, err := s.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "child"})
	require.NoError(t, err)
	_, err = s.Comment(ctx, ident.AgentPrincipal("t2-a", child.ID), parent.ID, "done on the child")
	require.NoError(t, err)

	require.NoError(t, s.Delete(ctx, ident.UserPrincipal(), child.ID, nil))
	got, err := s.Get(ctx, parent.ID)
	require.NoError(t, err)
	assert.Empty(t, got.Comments)
}

// A cursor past the end of this feed came from another database (or a
// restored backup); following it would silently skip that many events.
func TestStartRefusesACursorPastTheEnd(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	other := newBackend(t, &tickets.Config{}).open(t)
	for range 3 {
		_, err := other.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "x"})
		require.NoError(t, err)
	}
	require.NoError(t, other.Start(ctx, ""))
	var last tickets.TicketEvent
	for range 3 {
		last = <-other.Events()
	}

	fresh := newBackend(t, &tickets.Config{}).open(t)
	require.ErrorIs(t, fresh.Start(ctx, last.Cursor), tickets.ErrInvalidCursor)
	for _, c := range []tickets.Cursor{"-1", "12", "0000000000000000000x"} {
		require.ErrorIs(t, fresh.Start(ctx, c), tickets.ErrInvalidCursor, "%q", c)
	}
	require.NoError(t, fresh.Start(ctx, ""), "a refused Start doesn't count as one")
}

// A write by another process to the same file is in the log, and reaches
// a follower at its next wake-up. Two Systems on one file stand in for the
// two processes: their wake-ups are separate.
func TestAnotherProcesssWriteIsDeliveredAtTheNextWakeUp(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	b := newBackend(t, &tickets.Config{})
	daemon, other := b.open(t), b.open(t)
	require.NoError(t, daemon.Start(ctx, ""))

	foreign, err := other.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "from elsewhere"})
	require.NoError(t, err)
	own, err := daemon.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "own"})
	require.NoError(t, err)

	assert.Equal(t, foreign.ID, (<-daemon.Events()).Ticket, "delivered in log order")
	assert.Equal(t, own.ID, (<-daemon.Events()).Ticket)
}

func TestCloseStopsARunningFeed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	b := newBackend(t, &tickets.Config{})
	s := b.open(t)
	_, err := s.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "unread"})
	require.NoError(t, err)
	require.NoError(t, s.Start(ctx, ""))
	require.NoError(t, s.Close())
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		for range s.Events() {
			// Closed by Close, whatever it held.
		}
	}()
	// A safety net so a feed that never closes fails here, not at go test's
	// own timeout; the wait is on the channel closing.
	select {
	case <-closed:
	case <-time.After(sqlitextest.WaitLimit):
		require.FailNow(t, "Close left the feed's events channel open")
	}
}

func ptr[T any](v T) *T { return &v }

// Only the canonical spelling of a positive integer names a ticket.
func TestGetRefusesNonCanonicalIDs(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := newBackend(t, &tickets.Config{}).open(t)
	created, err := s.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "x"})
	require.NoError(t, err)
	require.Equal(t, ident.TicketID("1"), created.ID)

	for _, id := range []ident.TicketID{"0", "-1", "01", "+1", "1 ", "", "x"} {
		_, err := s.Get(ctx, id)
		assert.ErrorIs(t, err, tickets.ErrNotFound, "%q", id)
	}
	_, err = s.Get(ctx, "1")
	require.NoError(t, err)
}

// The zero cursor spelt out is the start of the feed, like the empty one.
func TestStartAcceptsTheZeroPaddedZeroCursor(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := newBackend(t, &tickets.Config{}).open(t)
	_, err := s.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "x"})
	require.NoError(t, err)
	require.NoError(t, s.Start(ctx, "00000000000000000000"))
	ev := <-s.Events()
	assert.Equal(t, tickets.EventCreated, ev.Kind)
}

// The id check refuses "0" itself rather than leaving it to the row lookup.
func TestZeroIDIsRefusedBeforeAnyLookup(t *testing.T) {
	t.Parallel()
	s := newBackend(t, &tickets.Config{}).open(t)
	_, err := s.Get(t.Context(), "0")
	require.ErrorIs(t, err, tickets.ErrNotFound)
	assert.ErrorContains(t, err, `ticket "0"`)
}

func TestListPageTokens(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := newBackend(t, &tickets.Config{}).open(t)
	for _, title := range []string{"a", "b"} {
		_, err := s.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: title})
		require.NoError(t, err)
	}
	_, err := s.List(ctx, &tickets.Query{After: "0"})
	assert.ErrorIs(t, err, tickets.ErrInvalid)

	page, err := s.List(ctx, &tickets.Query{Limit: 2})
	require.NoError(t, err)
	assert.Len(t, page.Tickets, 2)
	assert.Empty(t, page.Next)

	page, err = s.List(ctx, &tickets.Query{Limit: 1})
	require.NoError(t, err)
	assert.Len(t, page.Tickets, 1)
	assert.NotEmpty(t, page.Next)
}

func TestAssignVersionChecksTheVersion(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := newBackend(t, &tickets.Config{}).open(t)
	u := ident.UserPrincipal()
	tk, err := s.Create(ctx, u, &tickets.NewTicket{Title: "a"})
	require.NoError(t, err)

	_, err = s.AssignVersion(ctx, u, tk.ID, "bob", tk.Version+"x")
	require.ErrorIs(t, err, tickets.ErrVersionChanged)
	got, err := s.AssignVersion(ctx, u, tk.ID, "bob", tk.Version)
	require.NoError(t, err)
	assert.Equal(t, tickets.UserID("bob"), got.AssigneeID)
}
