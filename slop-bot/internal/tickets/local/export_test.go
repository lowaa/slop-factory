package local

// SetOnOffer installs a hook the feed calls with each event's seq as it is
// about to offer it to the consumer. Call it before Start.
func SetOnOffer(s *System, f func(seq int64)) { s.feed.onOffer = f }
