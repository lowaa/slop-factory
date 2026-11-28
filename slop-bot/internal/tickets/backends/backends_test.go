package backends

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lowaa/slop-factory/go-clock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/slop-bot/internal/tickets/local"
	"github.com/lowaa/slop-factory/ticketing/conformance"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

var t0 = time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC)

func openLocalAt(t *testing.T, path string, cfg *tickets.Config) *local.System {
	t.Helper()
	sys, err := local.Open(context.Background(), &local.Options{
		Path: path, Config: *cfg, Logger: slog.New(slog.DiscardHandler), Clock: clock.NewFake(t0),
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sys.Close() })
	return sys
}

// nsBackend is local mode behind a namespace, as a remote system's client
// would be: the conformance suite then proves the namespacing changes
// nothing about what the system does.
type nsBackend struct {
	path string
	cfg  tickets.Config
}

func (b *nsBackend) Open(t *testing.T) tickets.TicketingSystem {
	return newNamespaced(openLocalAt(t, b.path, &b.cfg), "st-test")
}

func TestNamespacedConformance(t *testing.T) {
	t.Parallel()
	conformance.Run(t, func(t *testing.T, cfg *tickets.Config) conformance.Backend {
		return &nsBackend{path: filepath.Join(t.TempDir(), "tickets.db"), cfg: *cfg}
	})
}

// Every id slop-bot sees is qualified, and one of another namespace names
// nothing: local mode's ticket 1 isn't the tenant's ticket 1.
func TestNamespacedQualifiesEveryID(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	inner := openLocalAt(t, filepath.Join(t.TempDir(), "tickets.db"), &tickets.Config{AgentsMaySetUrgent: true})
	sys := newNamespaced(inner, "st-acme")
	user := ident.UserPrincipal()

	home, err := sys.Create(ctx, user, &tickets.NewTicket{Title: "home", Status: tickets.StatusOpen})
	require.NoError(t, err)
	assert.Equal(t, ident.TicketID("st-acme:1"), home.ID)
	_, err = sys.Update(ctx, user, home.ID, &tickets.TicketChange{Status: new(tickets.StatusInProgress)})
	require.NoError(t, err)
	agent := ident.AgentPrincipal("t1-a", home.ID)
	blocker, err := sys.Create(ctx, user, &tickets.NewTicket{Title: "blocker"})
	require.NoError(t, err)
	filed, err := sys.Create(ctx, agent, &tickets.NewTicket{Title: "filed", BlockedOn: []ident.TicketID{blocker.ID}})
	require.NoError(t, err)
	assert.Equal(t, ident.TicketID("st-acme:3"), filed.ID)
	assert.Equal(t, home.ID, filed.Parent)
	assert.Equal(t, agent, filed.CreatedBy)
	assert.Equal(t, []ident.TicketID{blocker.ID}, []ident.TicketID{filed.BlockedBy[0].ID})
	require.Len(t, filed.Comments, 1)
	assert.Equal(t, filed.ID, filed.Comments[0].Ticket)
	assert.Equal(t, agent, filed.Comments[0].Author)

	set, err := sys.Blockers(ctx, blocker.ID)
	require.NoError(t, err)
	assert.Equal(t, filed.ID, set.Blocks[0].Ticket.ID)
	assert.Equal(t, agent, set.Blocks[0].AddedBy)

	for _, other := range []ident.TicketID{"1", "st-other:1"} {
		_, err := sys.Get(ctx, other)
		require.ErrorIs(t, err, tickets.ErrNotFound, "%q", other)
	}
	_, err = sys.Comment(ctx, ident.AgentPrincipal("x", "1"), home.ID, "hi")
	require.ErrorIs(t, err, tickets.ErrInvalidPrincipal, "an agent of another namespace's ticket")
	_, err = sys.Create(ctx, user, &tickets.NewTicket{Title: "x", BlockedOn: []ident.TicketID{"2"}})
	require.ErrorIs(t, err, tickets.ErrNotFound)

	// A namespace long enough that a qualified id passes the limit: what a
	// system issues must still fit once qualified.
	long := newNamespaced(inner, ident.Namespace(strings.Repeat("n", 63)))
	_, err = long.Get(ctx, ident.Namespace(strings.Repeat("n", 63)).Qualify("1"))
	require.ErrorIs(t, err, ident.ErrInvalidID)
	_, err = long.List(ctx, nil)
	require.ErrorIs(t, err, ident.ErrInvalidID)

	require.NoError(t, sys.Start(ctx, ""))
	ev := <-sys.Events()
	assert.Equal(t, home.ID, ev.Ticket)
	native, err := inner.Get(ctx, "1")
	require.NoError(t, err)
	assert.Equal(t, ident.TicketID("1"), native.ID, "the system behind it keeps its own ids")
	assert.True(t, sys.Health().Healthy())
	require.NoError(t, sys.Stop(ctx))
	_, ok := <-sys.Events()
	assert.False(t, ok)
}

func testOptions(t *testing.T, yml string) *Options {
	t.Helper()
	dir := t.TempDir()
	cfg, err := config.Parse([]byte(yml), dir, dir)
	require.NoError(t, err)
	return &Options{
		Config: cfg, Paths: &paths.Paths{Data: paths.Dir{Path: dir}},
		Logger: slog.New(slog.DiscardHandler), Clock: clock.NewFake(t0),
	}
}

func TestOpenLocal(t *testing.T) {
	t.Parallel()
	b, err := Open(t.Context(), testOptions(t, ""))
	require.NoError(t, err)
	t.Cleanup(func() { _ = b.Close() })
	assert.Equal(t, ident.Namespace(""), b.Namespace, "local mode is the default namespace")
	assert.Equal(t, "local", b.CursorKey)
	assert.NotNil(t, b.Pruner, "its feed's log is on this machine")
	_, isLocal := b.System.(*local.System)
	assert.True(t, isLocal, "no namespacing in the way")
}

const slopTicketsYAML = "ticketing:\n  system: slop-tickets\n" +
	"  slop-tickets: {url: 'https://tickets.example', tenant: acme, credentials: /c}\n"

func TestOpenSlopTicketsIsNotInThisBuild(t *testing.T) {
	t.Parallel()
	_, err := Open(t.Context(), testOptions(t, slopTicketsYAML))
	require.ErrorIs(t, err, ErrUnavailable)
	assert.ErrorContains(t, err, "ticketing.system slop-tickets: not available in this build")
}

func TestOpenSlopTicketsNamespacesItsClient(t *testing.T) {
	t.Parallel()
	o := testOptions(t, slopTicketsYAML)
	var got *config.SlopTickets
	o.SlopTickets = func(_ context.Context, s *config.SlopTickets) (tickets.TicketingSystem, io.Closer, error) {
		got = s
		sys := openLocalAt(t, filepath.Join(t.TempDir(), "remote.db"), &tickets.Config{})
		return sys, sys, nil
	}
	b, err := Open(t.Context(), o)
	require.NoError(t, err)
	t.Cleanup(func() { _ = b.Close() })
	assert.Equal(t, o.Config.Ticketing.SlopTickets, got)
	assert.Equal(t, ident.Namespace("st-acme"), b.Namespace)
	assert.Equal(t, "slop-tickets https://tickets.example acme", b.CursorKey)
	assert.Nil(t, b.Pruner, "the server prunes its own feed")
	created, err := b.System.Create(t.Context(), ident.UserPrincipal(), &tickets.NewTicket{Title: "x"})
	require.NoError(t, err)
	assert.Equal(t, ident.TicketID("st-acme:1"), created.ID)

	o.SlopTickets = func(context.Context, *config.SlopTickets) (tickets.TicketingSystem, io.Closer, error) {
		return nil, nil, io.ErrUnexpectedEOF
	}
	_, err = Open(t.Context(), o)
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	assert.ErrorContains(t, err, "connecting to slop-tickets at https://tickets.example")
}
