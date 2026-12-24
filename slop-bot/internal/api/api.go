// Package api holds the wire types the daemon and the CLI exchange over the
// control socket. Both sides import it, so a field renamed on one side is a
// compile error on the other.
package api

import "time"

// Version is the API the CLI and the daemon speak: each refuses the other
// unless they agree on it. Within a version, changes are additive only;
// docs/development.md says what that allows and when to bump it.
const Version = 2

// Health answers GetHealth. It is the call every version answers, so
// a CLI can always learn what the daemon runs: its fields are only ever
// added.
type Health struct {
	WebAddr string `json:"web_addr,omitempty"`
	// WebExternalOrigin is the HTTPS address a proxy serves WebAddr at.
	WebExternalOrigin string `json:"web_external_origin,omitempty"`
	ConfigFile        string `json:"config_file,omitempty"`
	Version           string `json:"version"`
	// Revision is the VCS revision the daemon was built from, or ""
	// when its build carries none.
	Revision string `json:"revision,omitempty"`
	// APIVersion is the daemon's Version; 0 from a daemon that predates it.
	APIVersion int       `json:"api_version"`
	PID        int       `json:"pid"`
	StartedAt  time.Time `json:"started_at"`
	Socket     string    `json:"socket"`
	// TicketFeed is set while the ticket feed can't read its system: the
	// daemon hears of no ticket change until it recovers.
	TicketFeed *FeedProblem `json:"ticket_feed,omitempty"`
	// Host is set while the user has the host cordoned or drained.
	Host *Host `json:"host,omitempty"`
	// Machine is this machine's id to its tickets: a slop-tickets server
	// makes its token for it.
	Machine string `json:"machine,omitempty"`
}

// FeedProblem is why the ticket feed is failing, and since when.
type FeedProblem struct {
	Error string    `json:"error"`
	Since time.Time `json:"since"`
}
