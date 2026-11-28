// Package api holds the wire types the daemon and the CLI exchange over the
// control socket. Both sides import it, so a field renamed on one side is a
// compile error on the other.
package api

import "time"

// Health answers GET /v1/health.
type Health struct {
	Version   string    `json:"version"`
	PID       int       `json:"pid"`
	StartedAt time.Time `json:"started_at"`
	Socket    string    `json:"socket"`
	// TicketFeed is set while the ticket feed can't read its system: the
	// daemon hears of no ticket change until it recovers.
	TicketFeed *FeedProblem `json:"ticket_feed,omitempty"`
}

// FeedProblem is why the ticket feed is failing, and since when.
type FeedProblem struct {
	Error string    `json:"error"`
	Since time.Time `json:"since"`
}
