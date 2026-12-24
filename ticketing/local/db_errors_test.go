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

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/local"
	"github.com/lowaa/slop-factory/ticketing/sqlitex/sqlitextest"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// A database call that fails is reported with the step it was part of. Each
// case breaks the one table that step reads or writes, after a ticket exists.
func TestDatabaseFailuresAreWrappedWithTheirStep(t *testing.T) {
	t.Parallel()
	user := ident.UserPrincipal()
	get := func(ctx context.Context, s tickets.TicketingSystem) error { _, err := s.Get(ctx, "1"); return err }
	tests := []struct {
		name    string
		breakDB string
		call    func(ctx context.Context, s tickets.TicketingSystem) error
		wantMsg string
	}{
		{"reading the ticket", `ALTER TABLE tickets RENAME TO tickets_gone`, get, "local: reading ticket 1"},
		{"decoding repos", `UPDATE tickets SET repos = '[1]'`, get, "local: ticket 1's repos"},
		{"decoding needs", `UPDATE tickets SET needs = '[1]'`, get, "local: ticket 1's needs"},
		{"reading open blockers", `DROP TABLE blockers`, get, "local: reading open blockers"},
		{"reading comments", `DROP TABLE comments`, get, "local: reading comments of tickets [1]"},
		{
			"listing tickets", `ALTER TABLE tickets RENAME TO tickets_gone`,
			func(ctx context.Context, s tickets.TicketingSystem) error { _, err := s.List(ctx, nil); return err },
			"local: listing tickets",
		},
		{
			"reading a listing's open blockers", `DROP TABLE blockers`,
			func(ctx context.Context, s tickets.TicketingSystem) error { _, err := s.List(ctx, nil); return err },
			"local: reading open blockers",
		},
		{
			"reading a listing's comments", `DROP TABLE comments`,
			func(ctx context.Context, s tickets.TicketingSystem) error {
				_, err := s.List(ctx, &tickets.Query{WithComments: true})
				return err
			},
			"local: reading comments of tickets [1]",
		},
		{
			"listing done tickets", `DROP INDEX tickets_done`,
			func(ctx context.Context, s tickets.TicketingSystem) error {
				_, err := s.(*local.System).RecentlyDone(ctx, 1)
				return err
			},
			"local: listing done tickets",
		},
		{
			"pruning the feed", `DROP TABLE events`,
			func(ctx context.Context, s tickets.TicketingSystem) error {
				_, err := s.(*local.System).PruneFeed(ctx, t0, "")
				return err
			},
			"local: pruning the feed",
		},
		{
			"counting agent-filed tickets", `ALTER TABLE tickets RENAME TO tickets_gone`,
			func(ctx context.Context, s tickets.TicketingSystem) error {
				_, err := s.CountOutstandingAgentCreated(ctx)
				return err
			},
			"local: counting agent-filed tickets",
		},
		{
			"recording the update event", `DROP TABLE events`,
			func(ctx context.Context, s tickets.TicketingSystem) error {
				_, err := s.Update(ctx, user, "1", &tickets.TicketChange{Title: ptr("renamed")})
				return err
			},
			"local: recording " + string(tickets.EventUpdated) + " event",
		},
		{
			"commenting the urgent reason", `DROP TABLE comments`,
			func(ctx context.Context, s tickets.TicketingSystem) error {
				_, err := s.Update(ctx, user, "1", &tickets.TicketChange{Urgent: &tickets.UrgentChange{Urgent: true, Reason: "prod is down"}})
				return err
			},
			"local: adding comment",
		},
		{
			"checking an agent's ticket", `ALTER TABLE tickets RENAME TO tickets_gone`,
			func(ctx context.Context, s tickets.TicketingSystem) error {
				_, err := s.Update(ctx, ident.AgentPrincipal("a1", "1"), "1", &tickets.TicketChange{Title: ptr("renamed")})
				return err
			},
			"local: reading agent's ticket",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			b := &backend{path: filepath.Join(t.TempDir(), "x.db"), clock: clock.NewFake(t0)}
			s := b.open(t)
			ctx := context.Background()
			_, err := s.Create(ctx, user, &tickets.NewTicket{Title: "x"})
			require.NoError(t, err)
			err = sqlitextest.Exec(t, s.DB(), tc.breakDB)
			require.NoError(t, err)

			err = tc.call(ctx, s)
			require.Error(t, err)
			assert.ErrorContains(t, err, tc.wantMsg)
			assert.NotErrorIs(t, err, tickets.ErrNotFound)
		})
	}
}

// A feed that can't read its log says so in Health, from the first failure
// on, and is healthy again at its next good read: its retry, on the clock.
func TestHealthReportsAFeedThatCantRead(t *testing.T) {
	t.Parallel()
	fake := clock.NewFake(t0)
	b := &backend{path: filepath.Join(t.TempDir(), "x.db"), clock: fake}
	s := b.open(t)
	ctx := context.Background()
	work, err := s.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "x"})
	require.NoError(t, err)
	reads := make(chan error)
	local.SetOnRead(s, func(err error) { reads <- err })
	require.NoError(t, s.Start(ctx, ""))
	require.NoError(t, <-reads)
	<-s.Events()
	assert.True(t, s.Health().Healthy())

	require.NoError(t, sqlitextest.Exec(t, s.DB(), `ALTER TABLE events RENAME TO events_gone`))
	// A claim writes no event, so it commits with the log gone, and its
	// commit wakes the feed to read again.
	_, err = s.Claim(ctx, ident.UserPrincipal(), work.ID, &tickets.Machine{ID: "m1"})
	require.NoError(t, err)
	require.Error(t, <-reads)
	h := s.Health()
	require.ErrorContains(t, h.Err, "local: reading events after 1")
	assert.True(t, h.Since.Equal(t0))

	require.NoError(t, sqlitextest.Exec(t, s.DB(), `ALTER TABLE events_gone RENAME TO events`))
	fake.BlockUntil(1)
	fake.Advance(time.Second)
	require.NoError(t, <-reads)
	assert.Equal(t, tickets.FeedHealth{}, s.Health())
}

func TestUpdateReportsAFailedTicketWrite(t *testing.T) {
	t.Parallel()
	b := &backend{path: filepath.Join(t.TempDir(), "x.db"), clock: clock.NewFake(t0)}
	s := b.open(t)
	ctx := context.Background()
	user := ident.UserPrincipal()
	_, err := s.Create(ctx, user, &tickets.NewTicket{Title: "x"})
	require.NoError(t, err)
	err = sqlitextest.Exec(t, s.DB(), `CREATE TRIGGER no_ticket_updates BEFORE UPDATE ON tickets
		BEGIN SELECT RAISE(ABORT, 'ticket updates refused'); END`)
	require.NoError(t, err)

	_, err = s.Update(ctx, user, "1", &tickets.TicketChange{Title: ptr("renamed")})
	require.Error(t, err)
	assert.ErrorContains(t, err, "local: updating ticket 1")
	assert.ErrorContains(t, err, "ticket updates refused")
}

// A change and its comment are one write: a comment that can't be written
// takes the change with it, so a discussion never lands without its
// decision. Both the change that changes something and the retried move
// that changes nothing but its comment roll back.
func TestAChangeWhoseCommentFailsChangesNothing(t *testing.T) {
	t.Parallel()
	b := &backend{path: filepath.Join(t.TempDir(), "x.db"), clock: clock.NewFake(t0)}
	s := b.open(t)
	ctx := context.Background()
	user := ident.UserPrincipal()
	_, err := s.Create(ctx, user, &tickets.NewTicket{Title: "x"})
	require.NoError(t, err)
	require.NoError(t, sqlitextest.Exec(t, s.DB(), `CREATE TRIGGER no_comments BEFORE INSERT ON comments
		BEGIN SELECT RAISE(ABORT, 'comments refused'); END`))

	discussion := tickets.StatusDiscussion
	_, err = s.Update(ctx, user, "1", &tickets.TicketChange{Status: &discussion, Title: ptr("renamed"), Comment: ptr("which schema?")})
	require.ErrorContains(t, err, "comments refused")
	got, err := s.Get(ctx, "1")
	require.NoError(t, err)
	assert.Equal(t, tickets.StatusPreparing, got.Status, "the move went back with its comment")
	assert.Equal(t, "x", got.Title)

	preparing := tickets.StatusPreparing
	_, err = s.Update(ctx, user, "1", &tickets.TicketChange{Status: &preparing, Comment: ptr("a retried move's comment")})
	require.ErrorContains(t, err, "comments refused")
}

func TestOpenFailsWithoutTheStoresID(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "tickets.db")
	opts := &local.Options{Path: path, Logger: slog.New(slog.DiscardHandler), Clock: clock.NewFake(time.Unix(0, 0))}
	s, err := local.Open(t.Context(), opts)
	require.NoError(t, err)
	require.NoError(t, sqlitextest.Exec(t, s.DB(), `DELETE FROM store`))
	require.NoError(t, s.Close())
	_, err = local.Open(t.Context(), opts)
	assert.ErrorContains(t, err, "local: reading the store's id")
}
