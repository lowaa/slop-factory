package api

import "time"

// The host's states.
const (
	HostInService = "in_service"
	HostCordoned  = "cordoned"
	HostDraining  = "draining"
	HostDrained   = "drained"
)

// DrainPaused is AgentStatus.Drain for an agent the drain has paused. An
// agent it still waits for has one of the Doing values.
const DrainPaused = "paused"

// What a drain can wait for an agent to end.
const (
	DoingStart    = "starting"
	DoingTurn     = "in_turn"
	DoingAttached = "attached"
	// DoingPersonIn is a person typing in its session, unattached.
	DoingPersonIn = "person_in_session"
	DoingEnd      = "ending"
	DoingPause    = "pausing"
)

// Host is a host the user has taken out of service.
type Host struct {
	// State is HostCordoned, HostDraining or HostDrained; HostInService only
	// in the answer to UncordonHost.
	State string `json:"state"`
	// Since is when it came to be in State.
	Since time.Time `json:"since,omitzero"`
	// Deadline is when a drain cuts short the turns still running.
	Deadline time.Time `json:"deadline,omitzero"`
	// Agents is how many agents a draining host has, paused ones included,
	// and Left are those the drain still waits for.
	Agents int         `json:"agents,omitempty"`
	Left   []HostAgent `json:"left,omitempty"`
}

// HostAgent is an agent a drain waits for.
type HostAgent struct {
	// Agent is empty for a ticket whose agent is still being made.
	Agent  string `json:"agent,omitempty"`
	Ticket string `json:"ticket"`
	Doing  string `json:"doing"`
	// Since is when its turn began, for one in a turn.
	Since time.Time `json:"since,omitzero"`
}

// HostDrain is a DrainHost request.
type HostDrain struct {
	// TimeoutMS cuts short the turns still running after that long; 0 waits
	// for them.
	TimeoutMS int64 `json:"timeout_ms,omitempty"`
}

// HostChange answers CordonHost, DrainHost and UncordonHost.
type HostChange struct {
	Host Host `json:"host"`
	// Changed is false when the host was as asked already.
	Changed bool `json:"changed"`
}
