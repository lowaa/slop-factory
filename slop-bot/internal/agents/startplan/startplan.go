// Package startplan decides which tickets this host starts an agent for. It
// only calculates: the caller reads what a scheduler pass goes by, in the
// order that keeps those reads true of each other, and carries out the
// answer.
package startplan

import (
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/hosts"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Workflow is what the team workflow changes about a ticket's start. A ticket
// outside it gets false from each.
type Workflow interface {
	// Has reports whether t is in the workflow.
	Has(t *tickets.Ticket) bool
	// Blocked reports whether t's blockers would refuse its role's start.
	Blocked(t *tickets.Ticket) bool
	// NeedsReviewer reports whether t waits for a reviewer, which it may
	// have where other work couldn't start.
	NeedsReviewer(t *tickets.Ticket, moved bool) bool
}

// Rules are the start rules over one reading of this host and the workflow.
type Rules struct {
	Machine ident.MachineID
	Config  *config.Config
	// Loaded reports whether a configured harness can start agents.
	Loaded func(harness string) bool
	// Cordoned is a host that starts only the next agents of moved tickets.
	Cordoned bool
	Workflow Workflow
}

// AskMoved is which of ts it matters for whether they were moved to another
// harness with no agent started there yet: ones in progress or in discussion,
// which nothing else would start, ones claimed here that need what this host
// lacks, and open ones in the workflow; or all of them on a cordoned host,
// where it decides whether any may start.
func (r *Rules) AskMoved(ts []*tickets.Ticket) []ident.TicketID {
	var ids []ident.TicketID
	for _, t := range ts {
		if r.Cordoned || underWay(t) || r.Stranded(t, false) || (t.Status == tickets.StatusOpen && r.Workflow.Has(t)) {
			ids = append(ids, t.ID)
		}
	}
	return ids
}

func underWay(t *tickets.Ticket) bool {
	return t.Status == tickets.StatusInProgress || t.Status == tickets.StatusDiscussion
}

// Workable reports whether t, as read, is work for an agent on this machine:
// by the ordinary rules, or because the workflow wants a reviewer for it. A
// workflow ticket whose blockers would refuse its start isn't, so it takes no
// slot to be refused in: for now a lead doesn't refine a blocked epic either.
func (r *Rules) Workable(t *tickets.Ticket, moved bool) bool {
	return !r.Workflow.Blocked(t) && (r.ordinary(t, moved) || r.Workflow.NeedsReviewer(t, moved))
}

// ordinary is a ticket being prepared, open and unblocked, or moved mid-work
// (a moved ticket's blockers are its new agent's to hear of), and no other
// machine's. It requires what this host provides, unless the ticket was moved
// here, which parked its worktrees on this machine.
func (r *Rules) ordinary(t *tickets.Ticket, moved bool) bool {
	switch {
	case underWay(t):
		if !moved {
			return false
		}
	case t.Status != tickets.StatusPreparing && t.Status != tickets.StatusOpen:
		return false
	case t.Status == tickets.StatusOpen && len(t.BlockedBy) > 0:
		return false
	}
	return (t.ClaimedBy == "" || t.ClaimedBy == r.Machine) && (moved || r.meets(t))
}

// Stranded reports whether this machine holds the claim of a ticket that
// waits to be started and can no longer start here: its needs changed, or
// this host's config did, after the claim. A moved ticket isn't stranded:
// its work is in worktrees here, so its next agent starts here whatever it
// needs now.
func (r *Rules) Stranded(t *tickets.Ticket, moved bool) bool {
	waits := t.Status == tickets.StatusPreparing || t.Status == tickets.StatusOpen
	return waits && t.ClaimedBy == r.Machine && !moved && !r.meets(t)
}

// meets reports whether this host has everything t needs.
func (r *Rules) meets(t *tickets.Ticket) bool {
	return hosts.Lacks(t, r.Config, r.Loaded) == ""
}
