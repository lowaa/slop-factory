// Package ticketfeed keeps what the ticket feed has brought and not yet got
// through: the tickets still to sync, the failed ones waiting for their
// retry, and the cursor to save once there are none of either.
package ticketfeed

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/lowaa/go-server-kit/clock"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// How a failed sync is tried again: after RetryFirst, then twice as long
// each time, up to RetryMax.
const (
	RetryFirst = time.Second
	RetryMax   = time.Minute
)

// DrainMax bounds one Drain, so a feed that never runs dry still lets its
// reader save the cursor and do its other work.
const DrainMax = 256

// Cursors is where the feed's cursor outlives the daemon: state.Cursors.
type Cursors interface {
	Set(ctx context.Context, key, value string) error
}

// Server is a ticket server that keeps the feed's events for each host
// until it is told they are handled.
type Server interface {
	Handled(ctx context.Context, upTo tickets.Cursor) error
}

// Deps are what a Feed works with. Server is nil for a ticketing system
// that keeps no events for this host.
type Deps struct {
	Clock   clock.Clock
	Cursors Cursors
	// Key is the feed's entry in Cursors.
	Key    string
	Server Server
	Logger *slog.Logger

	// Sync brings one ticket's agent in step with it. One that fails is
	// tried again.
	Sync func(ctx context.Context, id ident.TicketID) error
	// Synced runs after a pass's syncs and before its cursor is saved.
	Synced func(ctx context.Context)
	// Failed hears of each sync that failed, once the pass has decided the
	// cursor and the retry, so whoever it tells sees the pass's outcome.
	Failed func(ctx context.Context, id ident.TicketID, err error, retryIn time.Duration)
}

// Feed is one goroutine's record of the ticket feed, and isn't safe for
// use by more. The cursor is saved only once no ticket is pending or
// failed, so a restart replays every event whose sync hadn't got through:
// the feed is at-least-once only if a failure doesn't move it on.
type Feed struct {
	d       *Deps
	pending map[ident.TicketID]bool
	// failed wait for the retry timer, with its backoff: other tickets'
	// events don't retry them early. An event for one does, or a Want.
	failed  map[ident.TicketID]bool
	cursor  tickets.Cursor
	unsaved bool
	// acked is the last cursor the server was told of (Ack).
	acked   tickets.Cursor
	backoff time.Duration
	retry   <-chan time.Time
}

// New is a Feed with nothing to sync.
func New(d *Deps) *Feed {
	return &Feed{d: d, pending: map[ident.TicketID]bool{}, failed: map[ident.TicketID]bool{}}
}

// Want has the next SyncPending sync id, as if it had sent an event.
func (f *Feed) Want(id ident.TicketID) { f.pending[id] = true }

// Add has the next SyncPending sync ev's ticket, and save ev's cursor.
func (f *Feed) Add(ev tickets.TicketEvent) {
	f.Want(ev.Ticket)
	f.cursor, f.unsaved = ev.Cursor, true
}

// Drain adds what events has ready, up to DrainMax, without waiting, shows
// each to seen, and reports whether events is still open.
func (f *Feed) Drain(events <-chan tickets.TicketEvent, seen func(tickets.TicketEvent)) (open bool) {
	for range DrainMax {
		select {
		case ev, ok := <-events:
			if !ok {
				return false
			}
			f.Add(ev)
			seen(ev)
		default:
			return true
		}
	}
	return true
}

// Retry is ready when the failed syncs are due again (RetryFailed); nil
// while none waits.
func (f *Feed) Retry() <-chan time.Time { return f.retry }

// RetryFailed syncs what is pending and every ticket whose sync failed. It
// is for when Retry has fired.
func (f *Feed) RetryFailed(ctx context.Context) {
	f.retry = nil
	for id := range f.failed {
		f.pending[id] = true
		delete(f.failed, id)
	}
	f.SyncPending(ctx)
}

// SyncPending syncs every pending ticket, then saves the cursor if none is
// left failed, or arms a retry with backoff for the ones that are.
func (f *Feed) SyncPending(ctx context.Context) {
	failed := map[ident.TicketID]error{}
	for id := range f.pending {
		delete(f.pending, id)
		if err := f.d.Sync(ctx, id); err != nil {
			failed[id] = err
			f.failed[id] = true
			continue
		}
		delete(f.failed, id)
	}
	f.d.Synced(ctx)
	if len(f.failed) == 0 {
		f.backoff, f.retry = 0, nil
		f.save(ctx)
		return
	}
	if ctx.Err() != nil || len(failed) == 0 {
		// Stopping (the cursor stays where it was, for the next start), or
		// nothing new failed: the retry already armed stands.
		return
	}
	if f.retry == nil {
		f.backoff = min(max(2*f.backoff, RetryFirst), RetryMax)
		f.retry = f.d.Clock.After(f.backoff)
	}
	for id, err := range failed {
		if errors.Is(err, tickets.ErrUnreachable) {
			continue // health and status say so, once, and not for each ticket
		}
		f.d.Logger.Warn("agents: keeping an agent in step with its ticket", "ticket", id, "err", err, "retry_in", f.backoff)
		f.d.Failed(ctx, id, err, f.backoff)
	}
}

func (f *Feed) save(ctx context.Context) {
	if !f.unsaved {
		return
	}
	if err := f.d.Cursors.Set(ctx, f.d.Key, string(f.cursor)); err != nil {
		f.d.Logger.Warn("agents: saving the ticket feed cursor", "err", err)
		return
	}
	f.unsaved = false
}

// Ack tells the server which of the events it keeps for this host are done
// with: those up to the saved cursor.
func (f *Feed) Ack(ctx context.Context) {
	if f.d.Server == nil || f.unsaved || f.cursor == "" || f.cursor == f.acked {
		return
	}
	if err := f.d.Server.Handled(ctx, f.cursor); err != nil {
		f.d.Logger.Debug("agents: telling the ticket server what is handled", "err", err)
		return
	}
	f.acked = f.cursor
}
