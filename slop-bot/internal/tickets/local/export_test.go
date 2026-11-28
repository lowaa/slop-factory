package local

// SetOnOffer installs a hook the feed calls with each event's seq as it is
// about to offer it to the consumer. Call it before Start.
func SetOnOffer(s *System, f func(seq int64)) { s.feed.onOffer = f }

// SetPruneChunk makes PruneFeed delete n events per transaction.
func SetPruneChunk(s *System, n int) { s.pruneChunk = n }
