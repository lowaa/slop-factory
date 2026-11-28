// Package ident holds the identifiers a ticketing system and its clients
// share: tickets, agents, machines, and who is making a call (the user, or
// one of the agents).
package ident

import "fmt"

// TicketID identifies a ticket. It is a string because ticketing systems
// differ: local mode numbers its tickets, and others may not (PROJ-123, a
// UUID). A system issues native ids; a client that may meet more than one
// system or tenant qualifies them with a Namespace before it stores or keys
// on them (see Namespace.Qualify). CheckTicketID is the charset both obey.
type TicketID string

// AgentID identifies one agent: the one slop-bot runs for one ticket. It
// is unique across machines, not just on the one that made it: a remote
// system records which agent filed a ticket or added a blocker, and an
// agent may later change only what it did itself.
type AgentID string

// MachineID identifies one slop-bot installation: what holds a ticket's
// claim (see tickets.TicketingSystem.Claim), so two machines of one user
// never both work a ticket.
type MachineID string

// PrincipalKind says who a Principal is.
type PrincipalKind int

const (
	// User is the person slop-bot runs for, calling through the CLI with no
	// agent token, or through the controller session.
	User PrincipalKind = iota + 1
	// Agent is one of slop-bot's agents, calling with its token.
	Agent
)

// Principal is who is making a call. The rules that tell the user and agents
// apart (only the user may set AutoMerge, an agent may remove only the
// blockers it added, ...) key on it. They guard against a confused agent,
// not a malicious one: agents run as the user's uid (see the design doc,
// "Control socket").
type Principal struct {
	Kind PrincipalKind
	// Agent and Ticket are set only for Kind == Agent.
	Agent  AgentID
	Ticket TicketID
}

// UserPrincipal is the user.
func UserPrincipal() Principal { return Principal{Kind: User} }

// AgentPrincipal is the agent working ticket.
func AgentPrincipal(agent AgentID, ticket TicketID) Principal {
	return Principal{Kind: Agent, Agent: agent, Ticket: ticket}
}

// IsUser reports whether p is the user.
func (p Principal) IsUser() bool { return p.Kind == User }

// Valid reports whether p is a well-formed principal.
func (p Principal) Valid() bool {
	switch p.Kind {
	case User:
		return p.Agent == "" && p.Ticket == ""
	case Agent:
		return p.Agent != "" && p.Ticket != ""
	default:
		return false
	}
}

func (p Principal) String() string {
	if p.IsUser() {
		return "user"
	}
	return fmt.Sprintf("agent %s (ticket %s)", p.Agent, p.Ticket)
}
