// Package state is slop-bot's own database, state.db: the daemon's records
// that belong to no ticketing system and must survive a restart (agents,
// the inbox, the event log, the queue, ...). See the design doc, "slop-bot's
// own state database".
//
// Each table has a store type implemented on bun; a consumer that wants to
// depend on only some of its methods declares its own interface. The daemon
// is the only writer.
package state

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"time"

	clock "github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// Migrations is state.db's goose migration set.
func Migrations() fs.FS {
	sub, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		// Only a wrong literal above can get here, and every test would fail.
		panic(err)
	}
	return sub
}

var (
	// ErrNotFound is returned when the row asked for doesn't exist.
	ErrNotFound = errors.New("state: not found")
	// ErrConflict is returned when a write's precondition no longer holds:
	// the agent isn't in the state the caller expected, or it already has
	// what the caller tried to add.
	ErrConflict = errors.New("state: conflict")
	// ErrEnded is returned when a write targets an agent that has ended.
	ErrEnded = errors.New("state: agent has ended")
	// ErrClosed is returned by a follower whose EventLog was closed.
	ErrClosed = errors.New("state: closed")
	// ErrCursorPruned is a read of the event log from a cursor that pruning
	// has passed: events after it are gone, so carrying on would skip them
	// without a word. The follower starts again from Latest.
	ErrCursorPruned = errors.New("state: events after the cursor were pruned")
	// ErrInvalidTransition is a state change the store refuses whatever
	// the agent's current state: an unknown target, or a flag that doesn't
	// go with it.
	ErrInvalidTransition = errors.New("state: invalid transition")
)

// Options configures Open.
type Options struct {
	// Path is the state.db file.
	Path   string
	Logger *slog.Logger
	// Clock stamps every row. Required.
	Clock clock.Clock
}

// State is every store over one state.db.
type State struct {
	Agents           *Agents
	Receipts         *TicketReceipts
	Writes           *TicketWrites
	Messages         *Messages
	Events           *Events
	Queue            *Queue
	Cursors          *Cursors
	Transcripts      *Transcripts
	Settings         *Settings
	Concurrency      *Concurrency
	MergeGrants      *MergeGrants
	Reviews          *Reviews
	TicketBranches   *TicketBranches
	ReviewBases      *ReviewBases
	StartTimeouts    *StartTimeouts
	Debts            *Debts
	WorkflowSessions *WorkflowSessions
	WorkflowJournal  *WorkflowJournal
	IssueShares      *IssueShares
	GitHubWatches    *GitHubWatches
	CheckNotices     *CheckNotices
	Pruner           *Pruner

	// tickets is the database, whoever opened it (UseTicketStore).
	tickets *sqlitex.DB
	// db is set only when State opened it, and so owns it.
	db *sqlitex.DB
}

// Open opens and migrates state.db, and returns its stores. Close the State
// when done.
func Open(ctx context.Context, opts *Options) (*State, error) {
	if opts == nil || opts.Clock == nil {
		return nil, errors.New("state: Open needs a Clock")
	}
	db, err := sqlitex.Open(ctx, &sqlitex.Options{Path: opts.Path, Migrations: Migrations(), Logger: opts.Logger})
	if err != nil {
		return nil, err
	}
	s := New(db, opts.Clock)
	s.db = db
	return s, nil
}

// New returns the stores over db, which must hold state.db's migrations.
// The caller keeps ownership of db; Close still ends the event followers.
func New(db *sqlitex.DB, clk clock.Clock) *State {
	events := newEvents(db, clk)
	messages := &Messages{db: db, clock: clk}
	return &State{
		tickets:          db,
		Receipts:         &TicketReceipts{db: db},
		Writes:           &TicketWrites{db: db, clock: clk},
		Agents:           &Agents{db: db, clock: clk, events: events},
		Messages:         messages,
		Events:           events,
		Queue:            &Queue{db: db, clock: clk},
		Cursors:          &Cursors{db: db, clock: clk},
		Transcripts:      &Transcripts{db: db, clock: clk},
		Settings:         &Settings{db: db, clock: clk, events: events},
		Concurrency:      &Concurrency{db: db, clock: clk, events: events},
		MergeGrants:      &MergeGrants{db: db, clock: clk},
		Reviews:          &Reviews{db: db, clock: clk},
		TicketBranches:   &TicketBranches{db: db},
		ReviewBases:      &ReviewBases{db: db},
		StartTimeouts:    &StartTimeouts{db: db},
		Debts:            &Debts{db: db, clock: clk},
		WorkflowSessions: &WorkflowSessions{db: db, clock: clk},
		WorkflowJournal:  &WorkflowJournal{db: db, clock: clk},
		IssueShares:      &IssueShares{db: db, clock: clk},
		GitHubWatches:    &GitHubWatches{db: db, messages: messages},
		CheckNotices:     &CheckNotices{db: db, clock: clk},
		Pruner:           &Pruner{db: db, chunk: pruneChunk},
	}
}

// Close wakes every event follower with ErrClosed, then closes the database
// if Open opened it.
func (s *State) Close() error {
	s.Events.Close()
	if s.db == nil {
		return nil
	}
	if err := s.db.Close(); err != nil {
		return fmt.Errorf("state: closing: %w", err)
	}
	return nil
}

// ms is state.db's time codec; see the first migration for why integers.
var ms = sqlitex.Millis

// now is the clock's time at the precision it is stored at, so what a write
// returns equals what a later read returns.
func now(clk clock.Clock) time.Time { return ms.Round(clk.Now()) }
