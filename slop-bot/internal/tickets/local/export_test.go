package local

import (
	"context"

	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// HoldComment starts a Comment by the user whose write has done everything
// but commit when it returns: it holds SQLite's one write lock, so every
// other write queues behind it. commit lets it commit.
func HoldComment(ctx context.Context, s *System, ticket ident.TicketID, body string) (commit func() error, err error) {
	n, err := s.parseID(ticket)
	if err != nil {
		return nil, err
	}
	held, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		done <- s.write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
			_, err := s.comment(ctx, tx, ident.UserPrincipal(), n, body)
			close(held)
			<-release
			return err
		})
	}()
	select {
	case <-held:
	case err := <-done:
		return nil, err
	}
	return func() error {
		close(release)
		return <-done
	}, nil
}

// SetOnOffer installs a hook the feed calls with each event's seq as it is
// about to offer it to the consumer. Call it before Start.
func SetOnOffer(s *System, f func(seq int64)) { s.feed.onOffer = f }

// SetOnRead installs a hook the feed calls after each read of the log, with
// the read's error. Call it before Start.
func SetOnRead(s *System, f func(err error)) { s.feed.onRead = f }

// SetPruneChunk makes PruneFeed delete n events per transaction.
func SetPruneChunk(s *System, n int) { s.pruneChunk = n }

// DB is the System's database, for tests that break a table to see the
// error a read or write reports.
func (s *System) DB() *sqlitex.DB { return s.db }
