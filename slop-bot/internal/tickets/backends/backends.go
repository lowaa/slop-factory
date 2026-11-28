// Package backends opens the ticketing system the config names
// (ticketing.system): local mode, or slop-tickets once its client exists.
// It is the one place that knows the systems by name, and gives the daemon
// a tickets.TicketingSystem whatever is behind it, with its ids namespaced
// (ident.Namespace) and its feed cursor keyed so no system's state is taken
// for another's.
package backends

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/lowaa/slop-factory/go-clock"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/slop-bot/internal/tickets/local"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// ErrUnavailable is a system the config names that this build has no
// client for.
var ErrUnavailable = errors.New("not available in this build")

// FeedPruner prunes a feed's log that lives on this machine; see
// local.System.PruneFeed.
type FeedPruner interface {
	PruneFeed(ctx context.Context, before time.Time, handled tickets.Cursor) (int64, error)
}

// Backend is the open ticketing system. Close it when done.
type Backend struct {
	// System is the ticketing system, its ids qualified by Namespace.
	System tickets.TicketingSystem
	// Namespace qualifies the system's ticket ids: the default for local
	// mode, so its tickets keep their look.
	Namespace ident.Namespace
	// CursorKey is the system's entry in state.db's cursors. It names the
	// system, and for a remote one the server and tenant, so a config that
	// switches never resumes one feed from another's cursor.
	CursorKey string
	// Pruner prunes the feed's log when it is kept on this machine; nil
	// when the system prunes its own (a server).
	Pruner FeedPruner

	closer io.Closer
}

// Close releases what Open opened.
func (b *Backend) Close() error { return b.closer.Close() }

// RemoteClient connects to a remote system with its config section, and
// returns the system with what closes it.
type RemoteClient[C any] func(ctx context.Context, cfg *C) (tickets.TicketingSystem, io.Closer, error)

// Options configures Open.
type Options struct {
	Config *config.Config
	Paths  *paths.Paths
	Logger *slog.Logger
	Clock  clock.Clock
	// SlopTickets connects to slop-tickets; nil is this build's, which has
	// no client yet. Tests hand in one over another system.
	SlopTickets RemoteClient[config.SlopTickets]
}

// opener opens one system by name.
type opener func(ctx context.Context, o *Options) (*Backend, error)

var openers = map[string]opener{
	config.TicketingLocal:       openLocal,
	config.TicketingSlopTickets: openSlopTickets,
}

// Open opens the system the config's ticketing.system names.
func Open(ctx context.Context, o *Options) (*Backend, error) {
	open, ok := openers[o.Config.Ticketing.System]
	if !ok {
		// The config refuses an unknown name; this is a name added there
		// and not here.
		return nil, fmt.Errorf("ticketing.system %q: %w", o.Config.Ticketing.System, ErrUnavailable)
	}
	return open(ctx, o)
}

// LocalCursorKey is local mode's entry in state.db's cursors.
const LocalCursorKey = config.TicketingLocal

func openLocal(ctx context.Context, o *Options) (*Backend, error) {
	sys, err := local.Open(ctx, &local.Options{
		Path:   o.Paths.TicketsDB(),
		Config: tickets.Config{AgentsMaySetUrgent: *o.Config.AgentsMaySetUrgent},
		Logger: o.Logger, Clock: o.Clock,
	})
	if err != nil {
		return nil, err
	}
	return &Backend{System: sys, CursorKey: LocalCursorKey, Pruner: sys, closer: sys}, nil
}

func openSlopTickets(ctx context.Context, o *Options) (*Backend, error) {
	s := o.Config.Ticketing.SlopTickets
	connect := o.SlopTickets
	if connect == nil {
		return nil, fmt.Errorf("ticketing.system slop-tickets: %w: its client comes with slop-tickets", ErrUnavailable)
	}
	ns := SlopTicketsNamespace(s)
	if err := ident.CheckNamespace(ns); err != nil {
		return nil, err
	}
	sys, closer, err := connect(ctx, s)
	if err != nil {
		return nil, fmt.Errorf("connecting to slop-tickets at %s: %w", s.URL, err)
	}
	return &Backend{System: newNamespaced(sys, ns), Namespace: ns, CursorKey: SlopTicketsCursorKey(s), closer: closer}, nil
}

// SlopTicketsNamespace is a slop-tickets tenant's ticket namespace. It is
// the tenant's alone, not the server's: a tenant that moves server keeps
// its tickets, and with them its agents and worktrees here.
func SlopTicketsNamespace(s *config.SlopTickets) ident.Namespace {
	return ident.Namespace("st-" + s.Tenant)
}

// SlopTicketsCursorKey is a slop-tickets tenant's entry in state.db's
// cursors: the server as well as the tenant, since a cursor is the
// server's token and means nothing to another.
func SlopTicketsCursorKey(s *config.SlopTickets) string {
	return config.TicketingSlopTickets + " " + s.URL + " " + s.Tenant
}
