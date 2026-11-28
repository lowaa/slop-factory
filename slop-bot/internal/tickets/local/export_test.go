package local

import "github.com/lowaa/slop-factory/slop-bot/internal/sqlitex"

// SetOnOffer installs a hook the feed calls with each event's seq as it is
// about to offer it to the consumer. Call it before Start.
func SetOnOffer(s *System, f func(seq int64)) { s.feed.onOffer = f }

// SetPruneChunk makes PruneFeed delete n events per transaction.
func SetPruneChunk(s *System, n int) { s.pruneChunk = n }

// DB is the System's database, for tests that break a table to see the
// error a read or write reports.
func (s *System) DB() *sqlitex.DB { return s.db }
