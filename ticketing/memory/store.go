// Package memory is an in-memory tickets.TicketingSystem. It runs the
// conformance suite from the ticketing module's own tests, which shows the
// shared rules and event policy are all a second backend needs, and it is a
// fast fake for clients that don't want a database.
//
// A Store holds the tickets and the feed's log; each System opened over it
// has a feed of its own, so the conformance suite can restart one the way a
// daemon restarts over its database.
package memory

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// record is a ticket as stored: what views are built from.
type record struct {
	ticket   tickets.Ticket
	comments []tickets.Comment
	// version counts the writes of the fields Update and Assign write.
	version int
	// blockedBy maps each ticket this one waits on to who added the edge;
	// blocks is the same edges seen from the blocker.
	blockedBy map[int]ident.Principal
	blocks    map[int]bool
}

// Store is the tickets, comments, blocker edges and event log. Its methods
// are every TicketingSystem method but the feed's, which a System adds.
// Every write is atomic under one lock, and an event takes its position in
// the log when its write commits, so the log is in commit order.
type Store struct {
	cfg tickets.Config
	now func() time.Time
	// id is the store's ident.StoreID, random as local mode's is.
	id ident.StoreID

	mu          sync.RWMutex
	recs        []*record // ticket n is recs[n-1]
	nextComment int
	workflows   map[int]*storedWorkflow
	nextMessage int64
	log         []tickets.TicketEvent // the event at position p is log[p-1]
	// wake is closed, and replaced, by the write that appends to the log.
	// A follower takes it in the same read as the log, so it can't miss a
	// write between reading and waiting.
	wake  chan struct{}
	dirty bool
}

// NewStore returns an empty store enforcing cfg, stamping times from now
// (time.Now when nil).
func NewStore(cfg *tickets.Config, now func() time.Time) *Store {
	if now == nil {
		now = time.Now
	}
	return &Store{cfg: *cfg, now: now, id: newStoreID(), workflows: map[int]*storedWorkflow{}, wake: make(chan struct{})}
}

// unlock ends a write, waking the feeds if it logged anything.
func (s *Store) unlock() {
	if s.dirty {
		s.dirty = false
		close(s.wake)
		s.wake = make(chan struct{})
	}
	s.mu.Unlock()
}

func ticketID(n int) ident.TicketID { return ident.TicketID(strconv.Itoa(n)) }

// canonicalInt parses a positive decimal in its one spelling: "01" and "+1"
// are other ids to anything comparing the strings, so they must not reach
// ticket 1.
func canonicalInt(s string) (int, bool) {
	n, err := strconv.Atoi(s)
	return n, err == nil && n > 0 && strconv.Itoa(n) == s
}

func parseID(id ident.TicketID) (int, error) {
	n, ok := canonicalInt(string(id))
	if !ok {
		return 0, fmt.Errorf("%w: ticket %q", tickets.ErrNotFound, id)
	}
	return n, nil
}

// at is ticket n's record. The caller holds the lock.
func (s *Store) at(n int) (*record, error) {
	if n > len(s.recs) {
		return nil, fmt.Errorf("%w: ticket %d", tickets.ErrNotFound, n)
	}
	return s.recs[n-1], nil
}

// lookup is at for an id.
func (s *Store) lookup(id ident.TicketID) (int, *record, error) {
	n, err := parseID(id)
	if err != nil {
		return 0, nil, err
	}
	r, err := s.at(n)
	return n, r, err
}

// actor is a validated principal.
type actor struct {
	by ident.Principal
	// ticket is the agent's ticket, 0 for the user.
	ticket int
}

// actorFor validates by, and that an agent's ticket exists: an agent is
// only ever an agent of a real ticket. The caller holds the lock.
func (s *Store) actorFor(by ident.Principal) (*actor, error) {
	if err := tickets.CheckPrincipal(by); err != nil {
		return nil, err
	}
	if by.IsUser() {
		return &actor{by: by}, nil
	}
	n, err := parseID(by.Ticket)
	if err != nil || n > len(s.recs) {
		return nil, fmt.Errorf("%w: %s's ticket does not exist", tickets.ErrInvalidPrincipal, by)
	}
	return &actor{by: by, ticket: n}, nil
}

// view is ticket n as the interface returns it: a copy, with its open
// blockers, and its comments if asked. The caller holds the lock.
func (s *Store) view(n int, withComments bool) *tickets.Ticket {
	r := s.recs[n-1]
	t := r.ticket
	t.Repos, t.Needs = slices.Clone(t.Repos), slices.Clone(t.Needs)
	t.Version = strconv.Itoa(r.version)
	for _, b := range slices.Sorted(maps.Keys(r.blockedBy)) {
		if tickets.OpenBlocker(s.recs[b-1].ticket.Status) {
			t.BlockedBy = append(t.BlockedBy, s.ref(b))
		}
	}
	if withComments {
		t.Comments = slices.Clone(r.comments)
		if t.Comments == nil {
			t.Comments = []tickets.Comment{}
		}
	}
	return &t
}

func (s *Store) ref(n int) tickets.TicketRef {
	t := &s.recs[n-1].ticket
	return tickets.TicketRef{ID: t.ID, Title: t.Title, Status: t.Status}
}

// emit appends to the log, in the write it records. The caller holds the
// lock.
func (s *Store) emit(a *actor, kind tickets.EventKind, ticket int) {
	s.log = append(s.log, tickets.TicketEvent{
		Cursor: tickets.Cursor(strconv.Itoa(len(s.log) + 1)),
		Kind:   kind, Ticket: ticketID(ticket), By: a.by, At: s.now(),
	})
	s.dirty = true
}

// addComment appends a comment to ticket n, without an event: whichever
// write posts it records its own. The caller holds the lock.
func (s *Store) addComment(a *actor, n int, body string) tickets.Comment {
	s.nextComment++
	c := tickets.Comment{
		ID: strconv.Itoa(s.nextComment), Ticket: ticketID(n), Author: a.by, Body: body, CreatedAt: s.now(),
	}
	r := s.recs[n-1]
	r.comments = append(r.comments, c)
	return c
}

// Get implements tickets.TicketingSystem.
func (s *Store) Get(_ context.Context, id ident.TicketID) (*tickets.Ticket, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	n, _, err := s.lookup(id)
	if err != nil {
		return nil, err
	}
	return s.view(n, true), nil
}

// List implements tickets.TicketingSystem. A page token is the id of the
// last ticket of the page before.
func (s *Store) List(_ context.Context, q *tickets.Query) (*tickets.TicketPage, error) {
	if q == nil {
		q = &tickets.Query{}
	}
	after := 0
	if q.After != "" {
		var ok bool
		if after, ok = canonicalInt(string(q.After)); !ok {
			return nil, fmt.Errorf("%w: page token %q", tickets.ErrInvalid, q.After)
		}
	}
	if q.Limit < 0 {
		return nil, fmt.Errorf("%w: a negative limit", tickets.ErrInvalid)
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	page := &tickets.TicketPage{Tickets: []*tickets.Ticket{}}
	for n := after + 1; n <= len(s.recs); n++ {
		if !matches(&s.recs[n-1].ticket, q) {
			continue
		}
		if q.Limit > 0 && len(page.Tickets) == q.Limit {
			page.Next = tickets.PageToken(page.Tickets[len(page.Tickets)-1].ID)
			break
		}
		page.Tickets = append(page.Tickets, s.view(n, q.WithComments))
	}
	return page, nil
}

func matches(t *tickets.Ticket, q *tickets.Query) bool {
	switch {
	case len(q.IDs) > 0 && !slices.Contains(q.IDs, t.ID):
		return false
	case len(q.Statuses) > 0 && !slices.Contains(q.Statuses, t.Status):
		return false
	case q.Assignee != nil && t.AssigneeID != *q.Assignee:
		return false
	case q.Urgent != nil && t.Urgent != *q.Urgent:
		return false
	case q.Background != nil && t.Background != *q.Background:
		return false
	case q.AgentCreated != nil && t.AgentCreated() != *q.AgentCreated:
		return false
	}
	return true
}

// CountOutstandingAgentCreated implements tickets.TicketingSystem.
func (s *Store) CountOutstandingAgentCreated(context.Context) (int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	count := 0
	for _, r := range s.recs {
		if r.ticket.AgentCreated() && !r.ticket.Status.Terminal() {
			count++
		}
	}
	return count, nil
}

// Blockers implements tickets.TicketingSystem.
func (s *Store) Blockers(_ context.Context, id ident.TicketID) (*tickets.BlockerSet, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	n, r, err := s.lookup(id)
	if err != nil {
		return nil, err
	}
	set := &tickets.BlockerSet{BlockedBy: []tickets.BlockerEdge{}, Blocks: []tickets.BlockerEdge{}}
	for _, b := range slices.Sorted(maps.Keys(r.blockedBy)) {
		set.BlockedBy = append(set.BlockedBy, tickets.BlockerEdge{Ticket: s.ref(b), AddedBy: r.blockedBy[b]})
	}
	for _, w := range slices.Sorted(maps.Keys(r.blocks)) {
		set.Blocks = append(set.Blocks, tickets.BlockerEdge{Ticket: s.ref(w), AddedBy: s.recs[w-1].blockedBy[n]})
	}
	return set, nil
}

func newStoreID() ident.StoreID {
	b := make([]byte, 5)
	_, _ = rand.Read(b) // crypto/rand.Read never fails
	return ident.StoreID("s" + hex.EncodeToString(b))
}

// StoreOf implements tickets.Stores.
func (s *Store) StoreOf(context.Context, ident.TicketID) (ident.StoreID, error) { return s.id, nil }
