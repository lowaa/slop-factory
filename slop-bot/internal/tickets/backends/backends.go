// Package backends opens the ticketing system the config names
// (ticketing.system). It is the one place that knows the systems by name,
// and gives the daemon a tickets.TicketingSystem whatever is behind it, with
// its feed cursor keyed so no system's state is taken for another's.
package backends

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/lowaa/go-server-kit/clock"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/execx"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/tickets/github"
	"github.com/lowaa/slop-factory/slop-bot/internal/tickets/remote"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/local"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// ErrUnavailable is a system the config names that this build has no
// opener for.
var ErrUnavailable = errors.New("not available in this build")

var ErrPartialWrite = github.ErrPartialWrite

// FeedPruner prunes a feed's log that lives on this machine; see
// local.System.PruneFeed.
type FeedPruner interface {
	PruneFeed(ctx context.Context, before time.Time, handled tickets.Cursor) (int64, error)
}

// Completions lists the done tickets that changed last, newest first; see
// local.System.RecentlyDone.
type Completions interface {
	RecentlyDone(ctx context.Context, n int) ([]*tickets.Ticket, error)
}

// Backend is the open ticketing system. Close it when done.
type Backend struct {
	System tickets.TicketingSystem
	User   tickets.UserID
	// CursorKey is the system's entry in state.db's cursors. It names the
	// system, so a config that switches never resumes one feed from
	// another's cursor.
	CursorKey string
	// Store is what this machine's records of retired tickets call the
	// system's store (state.UseTicketStore).
	Store string
	// Pruner prunes the feed's log, when it is kept on this machine.
	Pruner      FeedPruner
	Completions Completions

	closer io.Closer
}

// Close releases what Open opened.
func (b *Backend) Close() error { return b.closer.Close() }

// Options configures Open.
type Options struct {
	Config *config.Config
	// Live is the config in force, for what a reload changes; nil keeps to
	// Config.
	Live   github.LiveConfig
	Paths  *paths.Paths
	Logger *slog.Logger
	Clock  clock.Clock
	// User, Machine and Writes are for a server that several machines share:
	// who the token must speak for, and what names an unanswered write.
	User    tickets.UserID
	Machine ident.MachineID
	Writes  remote.Writes
	// PendingWorkflow says whether the host has a journal entry owed for a
	// ticket (GitHub mode leaves pending tickets alone).
	PendingWorkflow func(ctx context.Context, id ident.TicketID) (bool, error)
}

// opener opens one system by name.
type opener func(ctx context.Context, o *Options) (*Backend, error)

var openers = map[string]opener{
	config.TicketingLocal:       openLocal,
	config.TicketingGitHub:      openGitHub,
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

// LocalCursorKey is local mode's entry in state.db's cursors. State
// migration 00008 moved local mode's cursor here, so it can't change.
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
	return &Backend{System: sys, CursorKey: LocalCursorKey, Store: string(sys.StoreID()), Pruner: sys, Completions: sys, closer: sys}, nil
}

// openSlopTickets opens the server's tickets, whether or not it is up. The
// feed's log is the server's to prune.
func openSlopTickets(_ context.Context, o *Options) (*Backend, error) {
	sys, err := remote.Open(&remote.Options{
		URL: o.Config.Ticketing.URL, TokenFile: o.Config.Ticketing.TokenFile,
		User: o.User, Machine: o.Machine, Writes: o.Writes, Logger: o.Logger, Clock: o.Clock,
	})
	if err != nil {
		return nil, err
	}
	return &Backend{System: sys, CursorKey: config.TicketingSlopTickets, Store: state.ServerTickets, Completions: sys, closer: sys}, nil
}

func openGitHub(ctx context.Context, o *Options) (*Backend, error) {
	sys, err := github.Open(ctx, &github.Options{Config: o.Config, Live: o.Live, Runner: execx.Exec{Timeout: 30 * time.Second}, PendingWorkflow: o.PendingWorkflow, Store: local.Options{
		Path: o.Paths.GitHubDB(), Config: tickets.Config{AgentsMaySetUrgent: *o.Config.AgentsMaySetUrgent}, Logger: o.Logger, Clock: o.Clock,
	}})
	if err != nil {
		return nil, err
	}
	return &Backend{System: sys, User: sys.User(), CursorKey: "github.com", Store: state.GitHubTickets, Pruner: sys, Completions: sys, closer: sys}, nil
}
