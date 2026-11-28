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
	EventSpawned      EventType = "agent.spawned"
	EventResumed      EventType = "agent.resumed"
	EventState        EventType = "agent.state" // StatePayload
	EventDelivered    EventType = "message.delivered"
	EventQueued       EventType = "message.queued" // QueuedPayload
	EventNudged       EventType = "agent.nudged"
	EventUserTold     EventType = "user.told"   // UserToldPayload
	EventAsked        EventType = "agent.asked" // AskedPayload
	EventFinished     EventType = "agent.finished"
	EventReleased     EventType = "agent.released"
	EventSpawnFailed  EventType = "agent.spawn_failed"
	EventMisconfigure EventType = "ticket.misconfigured"
	// EventHeld is a ticket waiting for its harness's plan window to reset.
	EventHeld EventType = "ticket.held"
	// EventRetained is an ended agent's transcript, kept.
	EventRetained EventType = "transcript.retained"
	// EventParked is an idle agent stopped to free a process past max_live.
	EventParked EventType = "agent.parked"
	// EventParkRefused is a park its session refused (a person may be in it).
	EventParkRefused EventType = "agent.park_refused"
	// EventAskReminded is the one reminder of an unanswered ask.
	EventAskReminded     EventType = "ask.reminded"
	EventMergeAuthorised EventType = "merge.authorised"
	// EventMergeRefused is the merge guard refusing an agent's merge.
	EventMergeRefused EventType = "merge.refused" // MergeRefusedPayload

	EventAttaching   EventType = "agent.attaching"
	EventAttached    EventType = "agent.attached"
	EventReattached  EventType = "agent.reattached"
	EventHandedBack  EventType = "agent.handed_back"
	EventTUILaunched EventType = "agent.tui_launched" // TUILaunchedPayload
	EventJoinedExit  EventType = "agent.joined_exit"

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
	// EventWarning is the driver's: Text says what looks wrong.
	EventWarning EventType = harnessPrefix + "warning"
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
