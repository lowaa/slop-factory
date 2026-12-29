package api

import (
	"encoding/json"
	"time"

	"github.com/lowaa/slop-factory/harness/transcript"
)

// AgentTokenEnv is the environment variable an agent's token reaches its
// harness in, and from there every `slop-bot` call the agent makes: the
// daemon sets it, the CLI reads it.
const AgentTokenEnv = "SLOP_BOT_AGENT_TOKEN" // #nosec G101 -- the variable's name, not a credential

// HarnessLimit is one of a harness's plan windows in GetStatus.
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
	Held           bool `json:"held,omitempty"`
	Weekly         bool `json:"weekly,omitempty"`
	BackgroundHeld bool `json:"background_held,omitempty"`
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

// Tell is a Tell request.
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

// Told answers Tell.
type Told struct {
	Recipients int `json:"recipients"`
}

// InboxAck is an AckInbox request: the messages the reader has shown, by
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
	ID   int64  `json:"id"`
	From string `json:"from"`
	To   string `json:"to"`
	Kind string `json:"kind"`
	// QuotesStrangers says Body quotes words written on GitHub by someone
	// whose words aren't passed to agents: anyone can write them.
	QuotesStrangers bool      `json:"quotes_strangers"`
	Body            string    `json:"body"`
	Status          string    `json:"status"`
	CreatedAt       time.Time `json:"created_at"`
	// Ticket is the ticket the sending/receiving agent belongs to, when known.
	Ticket string `json:"ticket,omitempty"`
	// Answerable says the peer agent is still live and can receive a reply.
	Answerable bool `json:"answerable"`
	// Links are slop-bot's own, unlike any address in Body.
	Links []MessageLink `json:"links,omitempty"`
}

// MessageLink is a link slop-bot puts with a message.
type MessageLink struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

// NewAsk is a question an agent asks.
type NewAsk struct {
	Question  string   `json:"question"`
	Options   []string `json:"options,omitempty"`
	Recommend string   `json:"recommend,omitempty"`
}

// Ask is an agent's question once asked.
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

// Permit is an AnswerPermission request. Reason is what a denied agent is
// told.
type Permit struct {
	Allow  bool   `json:"allow"`
	Reason string `json:"reason,omitempty"`
}

// Discuss is a Discuss request.
type Discuss struct {
	Decision  string   `json:"decision"`
	Options   []string `json:"options,omitempty"`
	Recommend string   `json:"recommend,omitempty"`
}

// Resolve is a ResolveDiscussion request.
type Resolve struct {
	Resolution string `json:"resolution"`
}

// ReadyToMerge is a ReadyToMerge request.
type ReadyToMerge struct {
	PR string `json:"pr,omitempty"`
}

// Done is a Done request.
type Done struct {
	Summary string `json:"summary"`
}

// Note is a SetNote request.
type Note struct {
	Note string `json:"note"`
}

// AgentStatus is one agent in GetStatus.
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
	// NotAssigned is an agent stopped because its ticket isn't assigned to
	// slop-bot's user any more; Assignee is who has the ticket, "" for no
	// one.
	NotAssigned bool   `json:"not_assigned,omitempty"`
	Assignee    string `json:"assignee,omitempty"`
	// Drain is, on a draining host, DrainPaused or what the drain waits for
	// the agent to end (DoingTurn and the rest).
	Drain string `json:"drain,omitempty"`
	// LeavingHost is an agent paused, or to be once its turn ends, for its
	// ticket to go to another host.
	LeavingHost bool `json:"leaving_host,omitempty"`
	// OutgrewHost is what its ticket has come to need that this host lacks.
	OutgrewHost string `json:"outgrew_host,omitempty"`
	// NetworkSince is when the agent's harness lost its API, nil while it has
	// it. NextTryAt is when slop-bot tries its turn again (state
	// network_wait); nil in a turn, where the harness is trying.
	NetworkSince *time.Time `json:"network_since,omitempty"`
	NextTryAt    *time.Time `json:"next_try_at,omitempty"`
}

// drainLabels are what a drain adds to an agent's state. An attached one's
// state says all there is.
var drainLabels = map[string]string{
	DrainPaused:   "paused",
	DoingTurn:     "finishing its turn",
	DoingStart:    "starting",
	DoingPersonIn: "a person is in its session",
	DoingEnd:      "ending",
	DoingPause:    "pausing",
}

// StateLabel is the agent's state as `status` shows it: what it waits on,
// and whether it is parked, or how far a drain has got with it.
func (a *AgentStatus) StateLabel() string {
	if a.NotAssigned {
		return a.State + " (stopped: " + AssignmentText(a.Assignee) + ")"
	}
	if a.LeavingHost {
		return a.State + " (leaving this host)"
	}
	if what, ok := drainLabels[a.Drain]; ok {
		return a.State + " (" + what + ")"
	}
	if a.ParkedAt != nil {
		return a.State + " (parked)"
	}
	return a.State
}

// AssignmentText says who a ticket is assigned to, when that isn't
// slop-bot's user.
func AssignmentText(assignee string) string {
	if assignee == "" {
		return "unassigned"
	}
	return "assigned to " + assignee
}

// Status answers GetStatus.
type Status struct {
	// Revision is the VCS revision the daemon was built from, or ""
	// when its build carries none.
	Revision string            `json:"revision,omitempty"`
	Triggers []TriggerProgress `json:"triggers,omitempty"`
	Agents   []AgentStatus     `json:"agents"`
	Autonomy bool              `json:"autonomy"`
	// Budget and Outstanding are the autonomy budget and its use.
	Budget      int         `json:"budget"`
	Outstanding int         `json:"outstanding"`
	Pools       []PoolUsage `json:"pools,omitempty"`
	// Workflow is whether a team workflow default for the user's new
	// tickets is on: workflow.enabled, or some repo's own.
	Workflow bool `json:"workflow"`
	// Limits are the harnesses' plan allowances, as last reported.
	Limits []HarnessLimit `json:"limits"`
	// Settings are the values the daemon runs with, outside the harness
	// tables: what its config file said, and what it defaulted or derived.
	Settings []Setting `json:"settings,omitempty"`
	// Debt is the debt log's open items per repo, for repos with any.
	Debt map[string]int `json:"debt,omitempty"`
	// DefaultHarness is the default harness in force.
	DefaultHarness *DefaultHarness `json:"default_harness,omitempty"`
	// Attention is what needs the user. Only the user is given it: it is
	// absent from an agent's status, and from an older daemon's.
	Attention *Attention `json:"attention,omitempty"`
	// Unstartable are the user's tickets waiting for a host that provides
	// what this one doesn't.
	Unstartable []UnstartableTicket `json:"unstartable,omitempty"`
	// Host is set while the user has the host cordoned or drained.
	Host *Host `json:"host,omitempty"`
	// TicketFeed is set while the tickets can't be read. Everything here
	// that comes from them is then missing: only the agents, and what they
	// do, are whole.
	TicketFeed *FeedProblem `json:"ticket_feed,omitempty"`
}

// Attention is what needs the user. Count is the items' counts summed: the
// decisions waiting for them. What needs no decision is beside it, with
// numbers of its own.
type Attention struct {
	Count int             `json:"count"`
	Items []AttentionItem `json:"items"`
	// Unread are the user's unread messages, asks aside, and UnreadCount
	// how many there are.
	UnreadCount int             `json:"unread_count"`
	Unread      []AttentionItem `json:"unread"`
	// PutOff are the agent-filed tickets the user has said "not now" to.
	PutOff []AttentionItem `json:"put_off"`
}

// AttentionItem is one thing that needs the user, or Count repeats of it.
type AttentionItem struct {
	// Kind is question, permission, discussion, merge, stalled,
	// unassigned (an agent-filed ticket no one has taken), cancelled_blocker
	// (a cancelled ticket that unfinished ones still wait on) or doctor (a
	// failing check of the machine); message among the unread, and put_off
	// among those put off.
	Kind   string `json:"kind"`
	Count  int    `json:"count"`
	Agent  string `json:"agent,omitempty"`
	Ticket string `json:"ticket,omitempty"`
	// Text is what it is about: the question, the ticket's title, the
	// message's first line, what is wrong.
	Text string `json:"text"`
	// Reason is why a ticket is put off, when the user said.
	Reason string `json:"reason,omitempty"`
	// Check is the failing check a doctor item is about.
	Check string `json:"check,omitempty"`
	// Ask is a question's or permission's id.
	Ask int64 `json:"ask,omitempty"`
	// Messages are the unread messages a message item stands for, or a
	// stalled agent's stall notices, which it counts as one.
	Messages []int64 `json:"messages,omitempty"`
	// Dependents are the unfinished tickets that wait on a cancelled blocker.
	Dependents []string  `json:"dependents,omitempty"`
	Since      time.Time `json:"since,omitzero"`
}

// UnstartableTicket is a ticket this host can't start, and why.
type UnstartableTicket struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Why   string `json:"why"`
}

// DefaultHarness is the harness a ticket that leaves its harness blank
// goes to, and where that comes from.
type DefaultHarness struct {
	Name string `json:"name"`
	// Source is "override" for `harness default`'s, otherwise the file's
	// ("file", or "default" when the file leaves it out).
	Source string `json:"source"`
	// File is the config file's default_harness.
	File string `json:"file"`
	// Ignored is an override kept in state.db that the config file didn't
	// configure when the daemon started.
	Ignored string `json:"ignored,omitempty"`
}

// DefaultHarnessSet is a SetDefaultHarness request.
type DefaultHarnessSet struct {
	Name string `json:"name"`
}

// Harnesses answers ListHarnesses: every harness the daemon runs or is
// configured with, by name.
type Harnesses struct {
	Default   DefaultHarness `json:"default"`
	Harnesses []Harness      `json:"harnesses"`
	// FileError says why the config file couldn't be read to compare: its
	// changes aren't shown.
	FileError string `json:"file_error,omitempty"`
}

// Harness is one configured harness as the daemon runs it.
type Harness struct {
	Name   string `json:"name"`
	Driver string `json:"driver"`
	// Model is what its agents run when their ticket names none; "" is
	// the harness's own default.
	Model string `json:"model,omitempty"`
	// APIKeyOptIn is the config's api_key_opt_in: doctor's checks need it.
	APIKeyOptIn bool `json:"api_key_opt_in,omitempty"`
	// Loaded says agents can start on it; NotLoaded says why not.
	Loaded    bool   `json:"loaded"`
	NotLoaded string `json:"not_loaded,omitempty"`
	Default   bool   `json:"default,omitempty"`
	// LiveAgents counts its agents that haven't ended.
	LiveAgents int `json:"live_agents"`
	// HeldUntil is when its plan-limit hold ends; absent when it isn't
	// held.
	HeldUntil time.Time `json:"held_until,omitzero"`
	// Limits are its plan windows, as last reported.
	Limits []HarnessLimit `json:"limits,omitempty"`
	// File says how the config file differs from what runs, until a
	// `config reload`: "added", "removed" or "changed".
	File string `json:"file,omitempty"`
}

// ConfigReload answers ReloadConfig: what the reload changed, and the
// changed keys that wait for a restart.
type ConfigReload struct {
	// Applied are the live keys' changes, e.g. "harnesses.codex added".
	Applied []string         `json:"applied"`
	Pending []PendingSetting `json:"pending"`
}

// PendingSetting is a changed key a reload didn't apply.
type PendingSetting struct {
	Key     string `json:"key"`
	Running string `json:"running"`
	File    string `json:"file"`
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

// Event is one entry of StreamEvents.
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

// ConcurrencySet is a SetConcurrency request: new values by the config file's
// key (concurrency.max_active, concurrency.urgent.max_active,
// concurrency.max_live).
type ConcurrencySet struct {
	Set map[string]int `json:"set"`
}

// ConcurrencyReset is a ResetConcurrency request: the keys whose override
// is dropped, or none for every one.
type ConcurrencyReset struct {
	Keys []string `json:"keys,omitempty"`
}

// Autonomy answers GetAutonomy, and is a SetAutonomy request and its answer.
type Autonomy struct {
	Enabled bool `json:"enabled"`
}

// TriggerProgress is the most recent sweep of one configured trigger.
type TriggerProgress struct {
	Repo                 string    `json:"repo"`
	Name                 string    `json:"name"`
	MergedPRs            int       `json:"merged_prs"`
	MergedPRThreshold    int       `json:"merged_pr_threshold"`
	ChangedLines         int       `json:"changed_lines"`
	ChangedLineThreshold int       `json:"changed_line_threshold"`
	LastFiredAt          time.Time `json:"last_fired_at,omitzero"`
	NextAllowedAt        time.Time `json:"next_allowed_at,omitzero"`
	OpenTicket           string    `json:"open_ticket,omitempty"`
	Failed               bool      `json:"failed,omitempty"`
}
