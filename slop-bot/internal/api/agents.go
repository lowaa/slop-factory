package api

import (
	"encoding/json"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/transcript"
)

// AgentTokenEnv is the environment variable an agent's token reaches its
// harness in, and from there every `slop-bot` call the agent makes: the
// daemon sets it, the CLI reads it.
const AgentTokenEnv = "SLOP_BOT_AGENT_TOKEN" // #nosec G101 -- the variable's name, not a credential

// HarnessLimit is one of a harness's plan windows in GET /v1/status.
type HarnessLimit struct {
	Harness string `json:"harness"`
	// Window is which of the plan's windows; "" for a harness with one.
	Window      string    `json:"window,omitempty"`
	UsedPercent float64   `json:"used_percent"`
	ResetsAt    time.Time `json:"resets_at,omitzero"`
	ReportedAt  time.Time `json:"reported_at"`
	// LapsesAt is when the report stops describing the window, the daemon's
	// call: past it, UsedPercent is history, not the window's use now.
	LapsesAt  time.Time `json:"lapses_at,omitzero"`
	Threshold float64   `json:"threshold"`
	// Held means the window is at the threshold: no new agent starts on
	// the harness until it resets.
	Held bool `json:"held,omitempty"`
}

// Name is the harness, and the window when it has more than one.
func (l *HarnessLimit) Name() string {
	if l.Window == "" {
		return l.Harness
	}
	return l.Harness + " " + l.Window
}

// Lapsed reports whether, as of now, the window has reset or gone stale
// since its last report.
func (l *HarnessLimit) Lapsed(now time.Time) bool {
	return !l.LapsesAt.IsZero() && !now.Before(l.LapsesAt)
}

// Tell is POST /v1/tell.
type Tell struct {
	// To is "user", an agent id, or a ticket id; ignored with All.
	To        string `json:"to,omitempty"`
	Text      string `json:"text"`
	All       bool   `json:"all,omitempty"`
	Interrupt bool   `json:"interrupt,omitempty"`
	// Merge authorises the agent to merge its ticket's work (user only);
	// a Text of just "merge" does too.
	Merge bool `json:"merge,omitempty"`
}

// Told answers POST /v1/tell.
type Told struct {
	Recipients int `json:"recipients"`
}

// InboxAck is POST /v1/inbox/ack: the messages the reader has shown, by
// id. Ids that aren't the caller's are skipped.
type InboxAck struct {
	IDs []int64 `json:"ids"`
}

// InboxAcked answers an InboxAck.
type InboxAcked struct {
	Read int64 `json:"read"`
}

// TranscriptEntry is one line of a transcript stream: an entry, and its
// position in the whole transcript (from 1), which a follower resumes after.
type TranscriptEntry struct {
	Pos int `json:"pos"`
	transcript.Entry
}

// Message is one inbox message.
type Message struct {
	ID        int64     `json:"id"`
	From      string    `json:"from"`
	To        string    `json:"to"`
	Kind      string    `json:"kind"`
	Body      string    `json:"body"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
}

// Ask is POST /v1/ask, and an entry of GET /v1/asks.
type Ask struct {
	ID        int64     `json:"id,omitempty"`
	Agent     string    `json:"agent,omitempty"`
	Question  string    `json:"question"`
	Options   []string  `json:"options,omitempty"`
	Recommend string    `json:"recommend,omitempty"`
	CreatedAt time.Time `json:"created_at,omitzero"`
	// Permission is set on a permission ask: a harness asking, mid-turn,
	// whether a tool call may run. It is answered with PermitRoute, never
	// a tell.
	Permission *Permission `json:"permission,omitempty"`
}

// Permission is the tool call a permission ask is for: the whole input,
// exactly as the harness sent it.
type Permission struct {
	Tool   string          `json:"tool"`
	Input  json.RawMessage `json:"input"`
	Cwd    string          `json:"cwd"`
	Reason string          `json:"reason,omitempty"`
}

// Permit is POST /v1/asks/{ask}/permit. Reason is what a denied agent is
// told.
type Permit struct {
	Allow  bool   `json:"allow"`
	Reason string `json:"reason,omitempty"`
}

// Discuss is POST /v1/discuss.
type Discuss struct {
	Decision  string   `json:"decision"`
	Options   []string `json:"options,omitempty"`
	Recommend string   `json:"recommend,omitempty"`
}

// Resolve is POST /v1/discussions/{ticket}/resolve.
type Resolve struct {
	Resolution string `json:"resolution"`
}

// ReadyToMerge is POST /v1/ready-to-merge.
type ReadyToMerge struct {
	PR string `json:"pr,omitempty"`
}

// Done is POST /v1/done.
type Done struct {
	Summary string `json:"summary"`
}

// Note is POST /v1/status/note.
type Note struct {
	Note string `json:"note"`
}

// AgentStatus is one agent in GET /v1/status.
type AgentStatus struct {
	ID     string `json:"id"`
	Ticket string `json:"ticket"`
	Title  string `json:"title"`
	// TicketStatus is the ticket's own status, e.g. preparing or in_progress.
	TicketStatus string `json:"ticket_status,omitempty"`
	// Blockers are the ticket's blockers that aren't done.
	Blockers []string  `json:"blockers,omitempty"`
	State    string    `json:"state"`
	Since    time.Time `json:"since"`
	Harness  string    `json:"harness"`
	Model    string    `json:"model,omitempty"`
	Effort   string    `json:"effort,omitempty"`
	Pool     string    `json:"pool"`
	Note     string    `json:"note,omitempty"`
	Nudges   int       `json:"nudges,omitempty"`
	// ParkedAt is when the agent was stopped to free a process past
	// max_live: it has no process, and is resumed when it next has work.
	ParkedAt *time.Time `json:"parked_at,omitempty"`
	// LastEventAt is when the agent last did anything in its conversation
	// (its newest harness event), nil before it has: a turn that has been
	// silent for 40 minutes shows as that, not as busy.
	LastEventAt *time.Time `json:"last_event_at,omitempty"`
	// LastTool is the tool it last started.
	LastTool string `json:"last_tool,omitempty"`
	// Reviews are its ticket's reviews, one per repo, as last found.
	Reviews []Review `json:"reviews,omitempty"`
	// OutlivesRestart says its harness's session runs on through a daemon
	// restart, mid-turn too, and the next daemon takes it back: a restart
	// doesn't interrupt it.
	OutlivesRestart bool `json:"outlives_restart,omitempty"`
}

// StateLabel is the agent's state as `status` shows it: what it waits on,
// and whether it is parked.
func (a *AgentStatus) StateLabel() string {
	if a.ParkedAt != nil {
		return a.State + " (parked)"
	}
	return a.State
}

// Status is GET /v1/status.
type Status struct {
	Agents   []AgentStatus `json:"agents"`
	Autonomy bool          `json:"autonomy"`
	// Budget and Outstanding are the autonomy budget and its use.
	Budget      int         `json:"budget"`
	Outstanding int         `json:"outstanding"`
	Pools       []PoolUsage `json:"pools,omitempty"`
	// Limits are the harnesses' plan allowances, as last reported.
	Limits []HarnessLimit `json:"limits"`
	// Settings are the values the daemon runs with, outside the harness
	// tables: what its config file said, and what it defaulted or derived.
	Settings []Setting `json:"settings,omitempty"`
}

// Setting is one of the daemon's effective config values.
type Setting struct {
	Key   string `json:"key"`
	Value string `json:"value"`
	// Source is "file", "default", "derived" or "override".
	Source string `json:"source"`
	// Note says what the value means when that isn't plain: what a 0
	// turns off, or what a derived value follows from.
	Note string `json:"note,omitempty"`
}

// PoolUsage is how many of a pool's slots are taken: by a turn, or held by
// an attached agent into its first turn after the hand-back.
type PoolUsage struct {
	Pool   string `json:"pool"`
	Active int    `json:"active"`
	Max    int    `json:"max"`
}

// Event is one entry of GET /v1/events.
type Event struct {
	Seq     int64           `json:"seq"`
	At      time.Time       `json:"at"`
	Type    EventType       `json:"type"`
	Agent   string          `json:"agent,omitempty"`
	Ticket  string          `json:"ticket,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// Concurrency is the concurrency limits in force, each with its source:
// "override" for a runtime override, else the file's own.
type Concurrency struct {
	Settings []Setting `json:"settings"`
}

// ConcurrencySet is POST /v1/concurrency: new values by the config file's
// key (concurrency.max_active, concurrency.urgent.max_active,
// concurrency.max_live).
type ConcurrencySet struct {
	Set map[string]int `json:"set"`
}

// ConcurrencyReset is POST /v1/concurrency/reset: the keys whose override
// is dropped, or none for every one.
type ConcurrencyReset struct {
	Keys []string `json:"keys,omitempty"`
}

// Autonomy is GET and POST /v1/autonomy.
type Autonomy struct {
	Enabled bool `json:"enabled"`
}
