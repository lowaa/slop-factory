// Package local is local mode's TicketingSystem: tickets, comments,
// blockers and the event feed in a SQLite database of their own.
//
// The feed's wake-ups are in-process: a write wakes this System's follower
// as it commits. Every write is meant to go through the daemon's one
// System (the CLI and agents reach it over the control socket), so that is
// every write. A write by another process to the same file is still in the
// log, and is delivered at this System's next write or Start.
//
// Tickets are user data, so the database is opened Durable
// (synchronous=FULL): a commit the feed has delivered survives an OS crash
// or power loss. Should a cursor still be past the end of the log (a
// restored backup), Start refuses it with ErrInvalidCursor rather than skip
// what is written next under the same seqs, and the bot replays from the
// start, which at-least-once consumers handle.
package local

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/uptrace/bun"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// Migrations is the database's goose migrations.
func Migrations() fs.FS {
	sub, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		panic(err) // the embed pattern above guarantees the directory
	}
	return sub
}

// Options configures Open.
type Options struct {
	// Path is the database file, under $XDG_DATA_HOME in production.
	Path   string
	Config tickets.Config
	// Logger and Clock are required.
	Logger *slog.Logger
	Clock  clock.Clock
	// QueryHook is sqlitex.Options.QueryHook, for tests.
	QueryHook bun.QueryHook
	// RequestRetention is how long request ids are kept for replay;
	// Open prunes older ones. Zero means requestRetention.
	RequestRetention time.Duration
}

// requestRetention is how long a local tickets.db keeps request ids for
// replay. The server prunes its own through PruneMachines.
const requestRetention = 7 * 24 * time.Hour

// System is the local TicketingSystem. Close it when done.
type System struct {
	db    *sqlitex.DB
	log   *slog.Logger
	clock clock.Clock
	cfg   tickets.Config
	wake  *sqlitex.Notifier
	feed  *feed
	// pruneChunk is how many events one PruneFeed transaction deletes;
	// tests make it small.
	pruneChunk int
	remote     *remoteIDs
	storeID    ident.StoreID
	// call is set on the System a Machine calls through.
	call *call
}

var _ tickets.TicketingSystem = (*System)(nil)
var _ tickets.LocalMode = (*System)(nil)

// LocalMode reports that this is one host's own store, called directly.
func (*System) LocalMode() bool { return true }

// Open opens (creating and migrating if needed) the database at opts.Path.
func Open(ctx context.Context, opts *Options) (*System, error) {
	if opts == nil || opts.Logger == nil || opts.Clock == nil {
		return nil, errors.New("local: Open needs Logger and Clock")
	}
	db, err := sqlitex.Open(ctx, &sqlitex.Options{Path: opts.Path, Migrations: Migrations(), Logger: opts.Logger, Durable: true, QueryHook: opts.QueryHook})
	if err != nil {
		return nil, err
	}
	s := &System{db: db, log: opts.Logger, clock: opts.Clock, cfg: opts.Config, wake: sqlitex.NewNotifier(), pruneChunk: pruneChunk}
	s.feed = newFeed(s)
	if s.storeID, err = readStoreID(ctx, db); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	retention := opts.RequestRetention
	if retention <= 0 {
		retention = requestRetention
	}
	if err := s.PruneRequests(ctx, opts.Clock.Now().Add(-retention)); err != nil {
		s.log.Warn("local: pruning request ids", "err", err)
	}
	return s, nil
}

// Close stops the feed if it is running and closes the database.
func (s *System) Close() error {
	stopErr := s.Stop(context.Background())
	return errors.Join(stopErr, s.db.Close())
}

// write runs fn in one transaction and wakes the feed once it commits, never
// on rollback.
func (s *System) write(ctx context.Context, fn func(ctx context.Context, tx *sqlitex.Tx) error) error {
	return s.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		tx.AfterCommit(s.wake.Notify)
		return fn(ctx, tx)
	})
}

// read runs fn in one read transaction, so a ticket, its blockers and its
// comments come from one state of the database, not from either side of a
// write that landed between two queries.
func (s *System) read(ctx context.Context, fn func(ctx context.Context, q sqlitex.Q) error) error {
	return s.db.Read(ctx, fn)
}

func (s *System) now() int64 { return sqlitex.Nanos.Encode(s.clock.Now()) }

// actor is a validated principal, in the columns it is stored as.
type actor struct {
	by     ident.Principal
	agent  *string
	ticket *int64
}

// actorFor validates by, and that an agent's ticket exists: an agent is
// only ever an agent of a real ticket.
func (s *System) actorFor(ctx context.Context, tx sqlitex.Q, by ident.Principal) (*actor, error) {
	if err := tickets.CheckPrincipal(by); err != nil {
		return nil, err
	}
	agent, ticket, err := s.principalCols(by)
	if err != nil {
		return nil, err
	}
	if ticket != nil {
		exists, err := tx.NewSelect().Model((*ticketRow)(nil)).Where("id = ?", *ticket).Exists(ctx)
		if err != nil {
			return nil, fmt.Errorf("local: reading agent's ticket: %w", err)
		}
		if !exists {
			return nil, fmt.Errorf("%w: %s's ticket does not exist", tickets.ErrInvalidPrincipal, by)
		}
		if err := s.onMachine(ctx, tx, *ticket); err != nil {
			return nil, err
		}
	}
	return &actor{by: by, agent: agent, ticket: ticket}, nil
}

// event appends to the feed, in the transaction of the change it records.
func (s *System) event(ctx context.Context, tx sqlitex.Q, a *actor, kind tickets.EventKind, ticket int64) error {
	row := &eventRow{Kind: string(kind), TicketID: ticket, ByAgent: a.agent, ByTicket: a.ticket, At: s.now()}
	if _, err := tx.NewInsert().Model(row).Exec(ctx); err != nil {
		return fmt.Errorf("local: recording %s event: %w", kind, err)
	}
	return nil
}

func (s *System) insertComment(ctx context.Context, tx sqlitex.Q, a *actor, ticket int64, body string) (*commentRow, error) {
	row := &commentRow{TicketID: ticket, AuthorAgent: a.agent, AuthorTicket: a.ticket, Body: body, CreatedAt: s.now()}
	if _, err := tx.NewInsert().Model(row).Exec(ctx); err != nil {
		return nil, fmt.Errorf("local: adding comment: %w", err)
	}
	return row, nil
}

// Ping reports whether the database can be read.
func (s *System) Ping(ctx context.Context) error {
	_, err := feedEnd(ctx, s.db.Reader())
	return err
}
