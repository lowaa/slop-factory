package memory

import (
	"slices"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// cancelled is a cancellation to judge: every ticket it takes, the one the
// caller named first, and the caller's decision about those waiting on them.
type cancelled struct {
	ns       []int
	decision *tickets.DependentsDecision
	// decided is whether the ticket was cancelled before this.
	decided bool
}

// lift is one waiting ticket taken off what it waits on.
type lift struct {
	ticket int
	from   []int
}

// settlement is what a judged decision does, once the cancellation is
// written: nothing left to refuse. with is the replacement, 0 for none.
type settlement struct {
	lifts []lift
	with  int
}

func (s *Store) judgeDependents(by ident.Principal, of *cancelled) (*settlement, error) {
	out := &settlement{}
	if of.decided && of.decision == nil {
		return out, nil
	}
	lifts, waiting := s.waitingOn(of.ns)
	c := &tickets.Cancellation{By: by, Ticket: ticketID(of.ns[0]), Waiting: waiting, Decision: of.decision}
	if err := tickets.CheckDependents(c); err != nil || !c.Lifts() {
		return out, err
	}
	out.lifts = lifts
	if of.decision.Choice != tickets.DependentsReplace {
		return out, nil
	}
	n, _, err := s.lookup(of.decision.ReplaceWith)
	if err != nil {
		return nil, err
	}
	taken := make([]ident.TicketID, len(of.ns))
	for i, c := range of.ns {
		taken[i] = ticketID(c)
	}
	if err := tickets.CheckReplacement(s.view(n, false), taken); err != nil {
		return nil, err
	}
	out.with = n
	return out, s.checkReplacementCycle(out)
}

// checkReplacementCycle judges the graph without the lifted edges, putting
// them back before anyone can see: the caller holds the lock.
func (s *Store) checkReplacementCycle(of *settlement) error {
	for _, l := range of.lifts {
		r := s.recs[l.ticket-1]
		for _, b := range l.from {
			by := r.blockedBy[b]
			delete(r.blockedBy, b)
			defer func() { r.blockedBy[b] = by }()
		}
	}
	for _, l := range of.lifts {
		if err := s.checkCycle(l.ticket, of.with); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) waitingOn(blockers []int) (lifts []lift, waiting []tickets.WaitingEdge) {
	for i, r := range s.recs {
		n := i + 1
		if r.ticket.Status.Terminal() || slices.Contains(blockers, n) {
			continue
		}
		l := lift{ticket: n}
		for _, b := range sortedKeys(r.blockedBy) {
			if slices.Contains(blockers, b) {
				l.from = append(l.from, b)
				waiting = append(waiting, tickets.WaitingEdge{Ticket: s.view(n, false), WaitsOn: ticketID(b), AddedBy: r.blockedBy[b]})
			}
		}
		if len(l.from) > 0 {
			lifts = append(lifts, l)
		}
	}
	return lifts, waiting
}

func (s *Store) settle(a *actor, of *settlement) {
	for _, l := range of.lifts {
		for _, b := range l.from {
			s.dropEdge(a, l.ticket, b)
		}
		if of.with != 0 {
			s.putEdge(a, l.ticket, of.with)
		}
		s.emit(a, tickets.EventBlockersChanged, l.ticket)
		if tickets.Unblocked(s.view(l.ticket, false)) {
			s.emit(a, tickets.EventUnblocked, l.ticket)
		}
	}
}

// cancelledWith is the ticket and the children cancelling it takes along:
// an epic's open children, and those of an epic among them.
func (s *Store) cancelledWith(n int, withChildren bool) []int {
	all := []int{n}
	if !withChildren {
		return all
	}
	for next := 0; next < len(all); next++ {
		if w := s.workflows[all[next]]; w == nil || w.workflow.Ctx.Kind != tickets.WorkflowEpic {
			continue
		}
		for _, id := range s.openChildren(all[next]) {
			if child, _, err := s.lookup(id); err == nil && !slices.Contains(all, child) {
				all = append(all, child)
			}
		}
	}
	return all
}
