package api

import (
	"strings"
	"time"
)

// EventType names one kind of event-log entry. The daemon records them, the
// CLI interprets them: a type renamed here is renamed on both sides.
type EventType string

// The agent manager's events.
const (
	EventSpawned      EventType = "agent.spawned"        // SpawnedPayload
	EventResumed      EventType = "agent.resumed"        // ResumedPayload
	EventState        EventType = "agent.state"          // StatePayload
	EventDelivered    EventType = "message.delivered"    // DeliveredPayload
	EventQueued       EventType = "message.queued"       // QueuedPayload
	EventNudged       EventType = "agent.nudged"         // NudgedPayload
	EventUserTold     EventType = "user.told"            // UserToldPayload
	EventAsked        EventType = "agent.asked"          // AskedPayload
	EventFinished     EventType = "agent.finished"       // EndedPayload
	EventReleased     EventType = "agent.released"       // EndedPayload
	EventSpawnFailed  EventType = "agent.spawn_failed"   // ErrorPayload
	EventMisconfigure EventType = "ticket.misconfigured" // ErrorPayload
	// EventHeld is a ticket waiting for its harness's plan window to reset.
	EventHeld EventType = "ticket.held" // HeldPayload
	// EventMoved is a ticket moved to another harness: its agent stops,
	// and the next starts there with a handover.
	EventMoved EventType = "ticket.moved" // MovedPayload
	// EventUnassigned is an agent stopped because its ticket isn't assigned
	// to slop-bot's user any more; EventReassigned is it carrying on, the
	// ticket theirs again.
	EventUnassigned EventType = "agent.unassigned" // AssignmentPayload
	EventReassigned EventType = "agent.reassigned" // AssignmentPayload
	// EventMovedOffHost is a ticket this host let go of for another to work.
	EventMovedOffHost EventType = "ticket.moved_off_host" // MovedOffHostPayload
	// EventStaysOnHost is a ticket that was to leave this host and couldn't:
	// its agent carries on.
	EventStaysOnHost EventType = "ticket.stays_on_host" // StaysOnHostPayload
	// The ticket feed's changes, recorded for the activity view.
	EventTicketCreated         EventType = "ticket.created"          // TicketFeedPayload
	EventTicketUpdated         EventType = "ticket.updated"          // TicketFeedPayload
	EventTicketAssigned        EventType = "ticket.assigned"         // TicketFeedPayload
	EventTicketCommented       EventType = "ticket.commented"        // TicketFeedPayload
	EventTicketBlockersChanged EventType = "ticket.blockers_changed" // TicketFeedPayload
	EventTicketUnblocked       EventType = "ticket.unblocked"        // TicketFeedPayload
	// EventSyncFailed is a ticket whose agent couldn't be brought in step with
	// it, to be tried again. Its payload is a SyncFailedPayload.
	EventSyncFailed EventType = "ticket.sync_failed"
	// EventRetained is an ended agent's transcript, kept.
	EventRetained EventType = "transcript.retained"
	// EventParked is an idle agent stopped to free a process past max_live.
	EventParked EventType = "agent.parked" // ParkedPayload
	// EventParkRefused is a park its session refused (a person may be in it).
	EventParkRefused EventType = "agent.park_refused"
	// EventAskReminded is the one reminder of an unanswered ask.
	EventAskReminded     EventType = "ask.reminded" // AskRemindedPayload
	EventMergeAuthorised EventType = "merge.authorised"
	// EventMergeRefused is the merge guard refusing an agent's merge.
	EventMergeRefused EventType = "merge.refused" // MergeRefusedPayload

	EventAttaching   EventType = "agent.attaching"    // AttachPayload
	EventAttached    EventType = "agent.attached"     // AttachPayload, or AttachReleasedPayload
	EventReattached  EventType = "agent.reattached"   // ReattachedPayload
	EventHandedBack  EventType = "agent.handed_back"  // HandedBackPayload
	EventTUILaunched EventType = "agent.tui_launched" // TUILaunchedPayload
	EventJoinedExit  EventType = "agent.joined_exit"  // JoinedExitPayload

	// EventConcurrencyChanged is one concurrency limit changed at run time.
	EventConcurrencyChanged EventType = "concurrency.changed" // ConcurrencyChangedPayload
	// EventDefaultHarnessChanged is the default harness switched, or reset,
	// at run time.
	EventDefaultHarnessChanged EventType = "default_harness.changed" // DefaultHarnessChangedPayload
	// EventSettingChanged is a config switch (a safe deletion setting)
	// overridden, or put back, at run time.
	EventSettingChanged EventType = "setting.changed" // SettingChangedPayload
	// The host cordoned, draining, drained, and back in service (HostPayload).
	EventHostCordoned   EventType = "host.cordoned"
	EventHostDraining   EventType = "host.draining"
	EventHostDrained    EventType = "host.drained"
	EventHostUncordoned EventType = "host.uncordoned"
	// EventConfigReloaded is the config file reloaded into the running
	// daemon.
	EventConfigReloaded EventType = "config.reloaded" // ConfigReloadedPayload

	// EventWatchStarted is the first event of a watch, never logged: whom it
	// watches. Its payload is a WatchTarget.
	EventWatchStarted EventType = "watch.started"
)

// harnessPrefix prefixes the conversation's own events, which `watch`
// shows: one per harness.EventKind.
const harnessPrefix = "harness."

// The conversation's own events; each carries a HarnessPayload.
const (
	EventTurnStarted EventType = harnessPrefix + "turn_started"
	EventTurnEnded   EventType = harnessPrefix + "turn_ended"
	EventToolStarted EventType = harnessPrefix + "tool_started"
	EventToolEnded   EventType = harnessPrefix + "tool_ended"
	EventText        EventType = harnessPrefix + "text"
	EventUsage       EventType = harnessPrefix + "usage"
	EventLimit       EventType = harnessPrefix + "limit"
	// EventReconnecting is a harness that can't reach its API mid-turn and
	// keeps trying: Text is what it said.
	EventReconnecting EventType = harnessPrefix + "reconnecting"
	// EventWarning is the driver's: Text says what looks wrong.
	EventWarning EventType = harnessPrefix + "warning"
	// EventPermissionAsked is the harness asking whether Tool may run;
	// EventPermissionClosed is a request closing, Text saying how.
	EventPermissionAsked  EventType = harnessPrefix + "permission_asked"
	EventPermissionClosed EventType = harnessPrefix + "permission_closed"
)

// HarnessEvent is the event type a harness event of kind is logged as.
func HarnessEvent(kind string) EventType { return EventType(harnessPrefix + kind) }

// IsHarness reports whether t is one of the conversation's own events:
// what the agent said and did, which only the user watches.
func (t EventType) IsHarness() bool { return strings.HasPrefix(string(t), harnessPrefix) }

// StatePayload is EventState's: an agent's state change.
type StatePayload struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Reason string `json:"reason,omitempty"`
}

// HostPayload is the host events'.
type HostPayload struct {
	// Deadline is when a drain cuts short the turns still running.
	Deadline time.Time `json:"deadline,omitzero"`
}

// AssignmentPayload is EventUnassigned's and EventReassigned's.
type AssignmentPayload struct {
	// Assignee is who the ticket is assigned to now; empty for no one.
	Assignee string `json:"assignee,omitempty"`
}

// QueuedPayload is EventQueued's.
type QueuedPayload struct {
	To   string `json:"to"`
	From string `json:"from,omitempty"`
}

// UserToldPayload is EventUserTold's: a message to the user.
type UserToldPayload struct {
	Body string `json:"body"`
}

// AskedPayload is EventAsked's.
type AskedPayload struct {
	Question string `json:"question"`
}

// TUILaunchedPayload is EventTUILaunched's.
type TUILaunchedPayload struct {
	PID int `json:"pid"`
}

// MergeRefusedPayload is EventMergeRefused's.
type MergeRefusedPayload struct {
	Kind   string `json:"kind"`
	Detail string `json:"detail"`
}

// The payloads below keep their fields in the alphabetical order of their
// JSON keys: the events were once built as maps, and logged events stay
// byte-identical to those.

// SpawnedPayload is EventSpawned's.
type SpawnedPayload struct {
	Driver  string `json:"driver"`
	Harness string `json:"harness"`
}

// ResumedPayload is EventResumed's: Adopted is a conversation taken over
// rather than started again.
type ResumedPayload struct {
	Adopted bool `json:"adopted"`
}

// DeliveredPayload is EventDelivered's: Count messages, written to Path.
type DeliveredPayload struct {
	Count int    `json:"count"`
	Path  string `json:"path"`
}

// NudgedPayload is EventNudged's: Nudge counts the nudges so far.
type NudgedPayload struct {
	Nudge int `json:"nudge"`
}

// EndedPayload is EventFinished's and EventReleased's.
type EndedPayload struct {
	Reason string `json:"reason"`
}

// ErrorPayload is EventSpawnFailed's and EventMisconfigure's.
type ErrorPayload struct {
	Error string `json:"error"`
}

// TicketFeedPayload is a ticket-feed change recorded as an activity event.
type TicketFeedPayload struct {
	Kind string    `json:"kind"`
	By   Principal `json:"by"`
}

// MovedPayload is EventMoved's: the harness the agent ran on and the spec
// the ticket moved to, and why (the user, or a plan-limit hold).
type MovedPayload struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
	Why    string `json:"why"`
}

// MovedOffHostPayload is EventMovedOffHost's, as MovedOffHost has them.
type MovedOffHostPayload struct {
	Pushed    []PushedBranch `json:"pushed,omitempty"`
	Needs     []string       `json:"needs,omitempty"`
	Artifacts int            `json:"artifacts,omitempty"`
}

// StaysOnHostPayload is EventStaysOnHost's.
type StaysOnHostPayload struct {
	Why string `json:"why"`
}

// HeldPayload is EventHeld's: the ticket waits for Harness's plan window
// to reset at Until.
type HeldPayload struct {
	Harness string    `json:"harness"`
	Until   time.Time `json:"until"`
}

// ParkedPayload is EventParked's: State is what the agent was parked from.
type ParkedPayload struct {
	State string `json:"state"`
}

// ConcurrencyChangedPayload is EventConcurrencyChanged's: who changed Key,
// and the limit in force before and after. Source is where the new value
// comes from: "override", or the file's own ("file", "default",
// "derived") once an override is reset.
type ConcurrencyChangedPayload struct {
	By     string `json:"by"`
	Key    string `json:"key"`
	Old    int    `json:"old"`
	New    int    `json:"new"`
	Source string `json:"source"`
}

// DefaultHarnessChangedPayload is EventDefaultHarnessChanged's: who
// switched it, the default before and after, and where the new one comes
// from ("override", or the file's own once reset).
type DefaultHarnessChangedPayload struct {
	By     string `json:"by"`
	Old    string `json:"old"`
	New    string `json:"new"`
	Source string `json:"source"`
}

// SettingChangedPayload is EventSettingChanged's: who changed Key, its
// value before and after, and where the new one comes from ("override",
// or the file's own once put back).
type SettingChangedPayload struct {
	By     string `json:"by"`
	Key    string `json:"key"`
	Old    bool   `json:"old"`
	New    bool   `json:"new"`
	Source string `json:"source"`
}

// ConfigReloadedPayload is EventConfigReloaded's: who reloaded, the live
// keys it changed ("harnesses.codex added") and the changed keys left for
// a restart.
type ConfigReloadedPayload struct {
	By      string   `json:"by"`
	Applied []string `json:"applied"`
	Pending []string `json:"pending,omitempty"`
}

// AskRemindedPayload is EventAskReminded's: the ask's id.
type AskRemindedPayload struct {
	Ask int64 `json:"ask"`
}

// AttachPayload is EventAttaching's and EventAttached's.
type AttachPayload struct {
	Holder string `json:"holder"`
	Now    bool   `json:"now"`
}

// AttachReleasedPayload is EventAttached's when the attach ends with the
// holder letting go.
type AttachReleasedPayload struct {
	Holder   string `json:"holder"`
	Released bool   `json:"released"`
}

// ReattachedPayload is EventReattached's.
type ReattachedPayload struct {
	Holder string `json:"holder"`
}

// HandedBackPayload is EventHandedBack's. ConversationWas is set when the
// harness gave the conversation a new id across the attach.
type HandedBackPayload struct {
	ConversationWas string `json:"conversation_was,omitempty"`
	Outcome         string `json:"outcome"`
	Why             string `json:"why"`
}

// JoinedExitPayload is EventJoinedExit's: the harness's exit code.
type JoinedExitPayload struct {
	Exit int `json:"exit"`
}

// SyncFailedPayload is EventSyncFailed's: RetryIn is a duration.
type SyncFailedPayload struct {
	Error   string `json:"error"`
	RetryIn string `json:"retry_in"`
}

// HarnessPayload is every harness event's: each kind fills its own fields.
type HarnessPayload struct {
	Tool    string `json:"tool,omitempty"`
	Outcome string `json:"outcome,omitempty"`
	Text    string `json:"text,omitempty"`
	// Truncated is how many bytes of Text were cut: the log is for
	// following an agent, the transcript for its full output.
	Truncated    int       `json:"truncated,omitempty"`
	InputTokens  int64     `json:"input_tokens,omitempty"`
	OutputTokens int64     `json:"output_tokens,omitempty"`
	UsedPercent  float64   `json:"used_percent,omitempty"`
	Window       string    `json:"window,omitempty"`
	ResetsAt     time.Time `json:"resets_at,omitzero"`
}

// WatchTarget is EventWatchStarted's payload.
type WatchTarget struct {
	State string `json:"state"`
	Ended bool   `json:"ended,omitempty"`
}
