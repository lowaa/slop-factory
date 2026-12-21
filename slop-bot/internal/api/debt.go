package api

import "time"

// Debt is one item of the tech-debt log.
type Debt struct {
	ID   int64  `json:"id"`
	Repo string `json:"repo"`
	// Path is repo-relative; empty for the repo as a whole.
	Path string `json:"path,omitempty"`
	Line int    `json:"line,omitempty"`
	Kind string `json:"kind,omitempty"`
	Body string `json:"body"`
	// RecordedBy is the ticket whose agent recorded it; empty for the user.
	RecordedBy string    `json:"recorded_by,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	// Paydown is the live ticket filed to pay it down.
	Paydown string `json:"paydown,omitempty"`
	// Open is false once it is closed, with ClosedAt and CloseReason, and
	// ClosedBy when a ticket fixed it.
	Open        bool       `json:"open"`
	ClosedAt    *time.Time `json:"closed_at,omitempty"`
	CloseReason string     `json:"close_reason,omitempty"`
	ClosedBy    string     `json:"closed_by,omitempty"`
}

// NewDebt is an AddDebt request.
type NewDebt struct {
	Repo string `json:"repo"`
	// Where is "path", "path:line" or "path:line:column", repo-relative;
	// a column is dropped.
	Where string `json:"where,omitempty"`
	Kind  string `json:"kind,omitempty"`
	Body  string `json:"body"`
}

// DebtAdded answers NewDebt: Duplicate means an open item already said
// it, and Debt is that one, unchanged.
type DebtAdded struct {
	Debt      Debt `json:"debt"`
	Duplicate bool `json:"duplicate"`
}

// CloseDebt is a CloseDebt request.
type CloseDebt struct {
	Reason string `json:"reason"`
	// Ticket is the ticket that fixed it, if one did.
	Ticket string `json:"ticket,omitempty"`
}
