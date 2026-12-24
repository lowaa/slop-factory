package memory

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func sortedKeys[V any](m map[int]V) []int { return slices.Sorted(maps.Keys(m)) }

// AddBlocker implements tickets.TicketingSystem.
func (s *Store) AddBlocker(_ context.Context, by ident.Principal, ticket, blocker ident.TicketID) (*tickets.BlockerChange, error) {
	return s.editBlockers(by, ticket, blocker, s.addEdge)
}

// RemoveBlocker implements tickets.TicketingSystem.
func (s *Store) RemoveBlocker(_ context.Context, by ident.Principal, ticket, blocker ident.TicketID) (*tickets.BlockerChange, error) {
	return s.editBlockers(by, ticket, blocker, s.removeEdge)
}

type edgeEdit func(a *actor, ticket, blocker int) (bool, error)

// editBlockers is the frame both edits share: the permission check and the
// edit in one write, and the ticket as the edit left it.
func (s *Store) editBlockers(by ident.Principal, ticket, blocker ident.TicketID, edit edgeEdit) (*tickets.BlockerChange, error) {
	tid, err := parseID(ticket)
	if err != nil {
		return nil, err
	}
	bid, err := parseID(blocker)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.unlock()
	a, err := s.actorFor(by)
	if err != nil {
		return nil, err
	}
	if _, err := s.at(tid); err != nil {
		return nil, err
	}
	if err := tickets.CheckBlockerEdit(by, s.view(tid, false)); err != nil {
		return nil, err
	}
	changed, err := edit(a, tid, bid)
	if err != nil {
		return nil, err
	}
	return &tickets.BlockerChange{Ticket: s.view(tid, true), Changed: changed}, nil
}

// addEdge records that ticket waits on blocker, refusing an edge that would
// close a cycle, and reports whether it is new. Every edge comes through
// here, Create's BlockedOn included, so no route skips the check. The check
// and the insert are one critical section: two opposite edges added at once
// would each look acyclic alone.
func (s *Store) addEdge(a *actor, ticket, blocker int) (bool, error) {
	if _, err := s.at(blocker); err != nil {
		return false, err
	}
	if err := s.checkCycle(ticket, blocker); err != nil {
		return false, err
	}
	added := s.putEdge(a, ticket, blocker)
	if added {
		s.emit(a, tickets.EventBlockersChanged, ticket)
	}
	return added, nil
}

func (s *Store) checkCycle(ticket, blocker int) error {
	if ticket == blocker {
		return fmt.Errorf("%w: %d cannot wait on itself", tickets.ErrCycle, ticket)
	}
	// The new edge closes a cycle exactly when blocker already reaches ticket.
	if s.waitsOn(blocker, ticket) {
		return fmt.Errorf("%w: %d already waits on %d", tickets.ErrCycle, blocker, ticket)
	}
	return nil
}

// putEdge records a judged edge with its comment, and reports whether it is
// new. The event is the caller's.
func (s *Store) putEdge(a *actor, ticket, blocker int) bool {
	r := s.recs[ticket-1]
	// Re-adding keeps whoever added the edge first: an agent re-adding a
	// person's edge must not gain the right to remove it.
	if _, there := r.blockedBy[blocker]; there {
		return false
	}
	r.blockedBy[blocker] = a.by
	s.recs[blocker-1].blocks[ticket] = true
	s.addComment(a, ticket, tickets.BlockedOnComment(s.view(blocker, false)))
	return true
}

// removeEdge lifts the edge, if there is one and the actor may remove it.
func (s *Store) removeEdge(a *actor, ticket, blocker int) (bool, error) {
	r := s.recs[ticket-1]
	addedBy, there := r.blockedBy[blocker]
	if !there {
		return false, nil
	}
	if err := tickets.CheckBlockerRemoval(a.by, addedBy); err != nil {
		return false, err
	}
	b := s.dropEdge(a, ticket, blocker)
	s.emit(a, tickets.EventBlockersChanged, ticket)
	if tickets.RemovalMayUnblock(b) && tickets.Unblocked(s.view(ticket, false)) {
		s.emit(a, tickets.EventUnblocked, ticket)
	}
	return true, nil
}

// dropEdge lifts a judged edge, with its comment. The events are the caller's.
func (s *Store) dropEdge(a *actor, ticket, blocker int) *tickets.Ticket {
	delete(s.recs[ticket-1].blockedBy, blocker)
	delete(s.recs[blocker-1].blocks, ticket)
	b := s.view(blocker, false)
	s.addComment(a, ticket, tickets.UnblockedOnComment(b))
	return b
}

// waitsOn reports whether from waits on to, directly or not.
func (s *Store) waitsOn(from, to int) bool {
	seen := map[int]bool{from: true}
	stack := []int{from}
	for len(stack) > 0 {
		n := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for b := range s.recs[n-1].blockedBy {
			if b == to {
				return true
			}
			if !seen[b] {
				seen[b] = true
				stack = append(stack, b)
			}
		}
	}
	return false
}
