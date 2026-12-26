// Package startplan decides which tickets this host starts an agent for next,
// in what order and in which pool. It only calculates: the caller reads what a scheduler
// pass goes by, in the order that keeps those reads true of each other, and
// carries out the answer. Whether a pool has a free slot isn't decided here:
// only the slot scheduler can check that and take the slot in one step.
package startplan

import (
	"slices"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/hosts"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Workflow is what the team workflow changes about a ticket's start. A ticket
// outside it gets false from each.
type Workflow interface {
	// Has reports whether t is in the workflow.
	Has(t *tickets.Ticket) bool
	// Pool is the pool of the role t's next agent has.
	Pool(t *tickets.Ticket) (state.Pool, bool)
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

// Offer is a ticket to start an agent for; Moved, its next agent.
type Offer struct {
	Ticket *tickets.Ticket
	Moved  bool
}

// Plan is what a pass does about the tickets it read.
type Plan struct {
	// Normal is offered a slot first, in order; Background only once none of
	// it waits for one.
	Normal, Background []Offer
	// LetGo are tickets whose claim this host holds and can't use.
	LetGo []*tickets.Ticket
}

// Plan decides about ts, the tickets that may want an agent and have none,
// oldest first. moved is which were moved to another harness (see AskMoved),
// starting which had a start in flight.
//
// Those that need something come before the rest: a ticket that can run on few
// hosts shouldn't wait here behind those that can run anywhere. Only within a
// priority: urgent tickets have their own pool, and background ones go last.
func (r *Rules) Plan(ts []*tickets.Ticket, moved, starting map[ident.TicketID]bool) *Plan {
	p := &Plan{}
	for _, t := range ts {
		switch {
		case r.stranded(t, moved[t.ID]):
			if !starting[t.ID] {
				p.LetGo = append(p.LetGo, t)
			}
		case !r.Workable(t, moved[t.ID]), r.Cordoned && !moved[t.ID]:
		case t.Background:
			p.Background = append(p.Background, Offer{Ticket: t, Moved: moved[t.ID]})
		default:
			p.Normal = append(p.Normal, Offer{Ticket: t, Moved: moved[t.ID]})
		}
	}
	slices.SortStableFunc(p.Normal, byNeeds)
	slices.SortStableFunc(p.Background, byNeeds)
	return p
}

// byNeeds puts tickets that need something first.
func byNeeds(a, b Offer) int { return needsRank(a.Ticket) - needsRank(b.Ticket) }

func needsRank(t *tickets.Ticket) int {
	if len(t.Needs) > 0 {
		return 0
	}
	return 1
}

// AskMoved is which of ts it matters for whether they were moved to another
// harness with no agent started there yet: ones in progress or in discussion,
// which nothing else would start, ones claimed here that need what this host
// lacks, and open ones in the workflow; or all of them on a cordoned host,
// where it decides whether any may start.
func (r *Rules) AskMoved(ts []*tickets.Ticket) []ident.TicketID {
	var ids []ident.TicketID
	for _, t := range ts {
		if r.Cordoned || underWay(t) || r.stranded(t, false) || (t.Status == tickets.StatusOpen && r.Workflow.Has(t)) {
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

// stranded reports whether this machine holds the claim of a ticket that
// waits to be started and can no longer start here: its needs changed, or
// this host's config did, after the claim. A moved ticket isn't stranded:
// its work is in worktrees here, so its next agent starts here whatever it
// needs now.
func (r *Rules) stranded(t *tickets.Ticket, moved bool) bool {
	waits := t.Status == tickets.StatusPreparing || t.Status == tickets.StatusOpen
	return waits && t.ClaimedBy == r.Machine && !moved && !r.meets(t)
}

// meets reports whether this host has everything t needs.
func (r *Rules) meets(t *tickets.Ticket) bool {
	return hosts.Lacks(t, r.Config, r.Loaded) == ""
}
