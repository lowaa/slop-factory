package memory

import (
	"context"
	"fmt"
	"slices"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Every write below judges, then applies, under the store's lock, and
// judges everything before it changes anything: a refused write leaves no
// trace, and no rollback is needed.

// Create implements tickets.TicketingSystem.
func (s *Store) Create(_ context.Context, by ident.Principal, nt *tickets.NewTicket) (*tickets.Ticket, error) {
	if err := tickets.CheckNew(by, &s.cfg, nt); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.unlock()
	a, err := s.actorFor(by)
	if err != nil {
		return nil, err
	}
	blockers, err := s.newBlockers(nt)
	if err != nil {
		return nil, err
	}
	var parent *tickets.Ticket
	if a.ticket != 0 {
		parent = s.view(a.ticket, false)
	}
	now := s.now()
	t := tickets.Ticket{
		ID: ticketID(len(s.recs) + 1), Title: nt.Title, Body: nt.Body, Status: tickets.InitialStatus(nt),
		AssigneeID: nt.Assignee, Agent: nt.Agent, CreatedBy: by,
		AutoMerge: tickets.InheritedAutoMerge(by, nt, parent),
		Urgent:    nt.Urgent, UrgentReason: tickets.UrgentReason(nt.Urgent, nt.UrgentReason),
		Background: nt.Background, Needs: tickets.NormalLabels(nt.Needs),
		Repos:     slices.Clone(tickets.InheritedRepos(by, nt, parent)),
		CreatedAt: now, UpdatedAt: now,
	}
	if !by.IsUser() {
		t.Parent = by.Ticket
	}
	s.recs = append(s.recs, &record{
		ticket: t, version: 1, blockedBy: map[int]ident.Principal{}, blocks: map[int]bool{},
	})
	n := len(s.recs)
	// Before the blockers' events: a consumer must hear of the ticket first.
	s.emit(a, tickets.EventCreated, n)
	if t.UrgentReason != "" {
		s.addComment(a, n, tickets.UrgentComment(t.UrgentReason))
	}
	for _, b := range blockers {
		if _, err := s.addEdge(a, n, b); err != nil {
			// A new ticket has no edges to close a cycle with, and
			// newBlockers has seen that each blocker exists.
			return nil, err
		}
	}
	if nt.Workflow != nil {
		clean := *nt.Workflow
		clean.Ticket = ticketID(n)
		s.insertWorkflow(n, &clean)
		s.emit(a, tickets.EventWorkflow, n)
	}
	return s.view(n, true), nil
}

// newBlockers is the tickets nt is filed waiting on, each once, in the
// order named; one that doesn't exist refuses the filing.
func (s *Store) newBlockers(nt *tickets.NewTicket) ([]int, error) {
	var out []int
	for _, id := range nt.BlockedOn {
		n, _, err := s.lookup(id)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out, nil
}

// Update implements tickets.TicketingSystem.
func (s *Store) Update(_ context.Context, by ident.Principal, id ident.TicketID, change *tickets.TicketChange) (*tickets.Ticket, error) {
	s.mu.Lock()
	defer s.unlock()
	n, r, err := s.lookup(id)
	if err != nil {
		return nil, err
	}
	a, err := s.actorFor(by)
	if err != nil {
		return nil, err
	}
	cur := s.view(n, false)
	if _, ok := s.workflows[n]; ok {
		if err := tickets.CheckWorkflowUpdate(cur, change); err != nil {
			return nil, err
		}
	}
	if err := tickets.CheckChange(by, &s.cfg, cur, change); err != nil {
		return nil, err
	}
	next := tickets.ApplyChange(cur, change)
	if err := s.checkIssueFree(r, next.Share); err != nil {
		return nil, err
	}
	settled := &settlement{}
	if next.Status == tickets.StatusCancelled {
		of := &cancelled{ns: []int{n}, decision: change.Dependents, decided: cur.Status == tickets.StatusCancelled}
		if settled, err = s.judgeDependents(by, of); err != nil {
			return nil, err
		}
	}
	changed := !tickets.SameEditable(cur, next)
	if changed {
		s.writeEditable(r, next)
		if tickets.UrgentNews(cur, next) {
			s.addComment(a, n, tickets.UrgentComment(next.UrgentReason))
		}
	}
	if change.Comment != nil {
		s.addComment(a, n, *change.Comment)
	}
	if kind, ok := tickets.UpdateEvent(changed, change.Comment != nil); ok {
		s.emit(a, kind, n)
	}
	if changed && tickets.BlockerOpenChanged(cur, next) {
		s.blockerOpenChanged(a, r)
	}
	s.settle(a, settled)
	return s.view(n, true), nil
}

// checkIssueFree refuses share's issue when a ticket other than r has it.
func (s *Store) checkIssueFree(r *record, share tickets.Share) error {
	for _, other := range s.recs {
		has := other.ticket.Share
		if share.Issue != 0 && other != r && has.Project == share.Project && has.Issue == share.Issue {
			return fmt.Errorf("%w: %s", tickets.ErrIssueShared, other.ticket.ID)
		}
	}
	return nil
}

// writeEditable stores the fields Update writes.
func (s *Store) writeEditable(r *record, next *tickets.Ticket) {
	t := &r.ticket
	t.Title, t.Body, t.Status, t.Agent = next.Title, next.Body, next.Status, next.Agent
	t.AutoMerge, t.Urgent, t.UrgentReason, t.Repos = next.AutoMerge, next.Urgent, next.UrgentReason, next.Repos
	t.Background, t.Needs, t.Share = next.Background, next.Needs, next.Share
	t.PutOff, t.PutOffReason = next.PutOff, next.PutOffReason
	r.version++
	t.UpdatedAt = s.now()
}

// blockerOpenChanged tells each ticket waiting on r that its open blockers
// changed, and those it was the last open one of that they are unblocked.
func (s *Store) blockerOpenChanged(a *actor, r *record) {
	for _, w := range sortedKeys(r.blocks) {
		s.emit(a, tickets.EventBlockersChanged, w)
		if tickets.Unblocked(s.view(w, false)) {
			s.emit(a, tickets.EventUnblocked, w)
		}
	}
}

// Assign implements tickets.TicketingSystem.
func (s *Store) Assign(_ context.Context, by ident.Principal, id ident.TicketID, assignee tickets.UserID) (*tickets.Ticket, error) {
	if err := tickets.CheckAssign(by); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.unlock()
	n, r, err := s.lookup(id)
	if err != nil {
		return nil, err
	}
	a, err := s.actorFor(by)
	if err != nil {
		return nil, err
	}
	if r.ticket.AssigneeID != assignee {
		r.ticket.AssigneeID = assignee
		tickets.DropPutOff(&r.ticket)
		r.version++
		r.ticket.UpdatedAt = s.now()
		s.emit(a, tickets.EventAssigned, n)
	}
	return s.view(n, true), nil
}

// stagedComment is a comment write that has done all it can before it
// commits: validated, and not yet visible, with no place in the log. It
// exists for tests that need a write held open.
type stagedComment struct {
	s      *Store
	a      *actor
	ticket int
	body   string
}

// stageComment is Comment up to its commit.
func (s *Store) stageComment(by ident.Principal, id ident.TicketID, body string) (*stagedComment, error) {
	if err := tickets.CheckComment(by, body); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	n, _, err := s.lookup(id)
	if err != nil {
		return nil, err
	}
	a, err := s.actorFor(by)
	if err != nil {
		return nil, err
	}
	return &stagedComment{s: s, a: a, ticket: n, body: body}, nil
}

// commit makes the comment visible, and takes the next place in the log. A
// ticket is never removed, so a staged write can't have lost its ticket.
func (c *stagedComment) commit() *tickets.Comment {
	c.s.mu.Lock()
	defer c.s.unlock()
	comment := c.s.addComment(c.a, c.ticket, c.body)
	c.s.emit(c.a, tickets.EventCommented, c.ticket)
	return &comment
}

// Comment implements tickets.TicketingSystem.
func (s *Store) Comment(_ context.Context, by ident.Principal, id ident.TicketID, body string) (*tickets.Comment, error) {
	staged, err := s.stageComment(by, id, body)
	if err != nil {
		return nil, err
	}
	return staged.commit(), nil
}

// Claim implements tickets.TicketingSystem.
func (s *Store) Claim(_ context.Context, by ident.Principal, id ident.TicketID, machine *tickets.Machine) (*tickets.Ticket, error) {
	return s.claim(by, id, machine, func(cur *tickets.Ticket) (bool, error) { return tickets.CheckClaim(by, cur, machine) })
}

// Release implements tickets.TicketingSystem.
func (s *Store) Release(_ context.Context, by ident.Principal, id ident.TicketID, machine ident.MachineID) (*tickets.Ticket, error) {
	return s.claim(by, id, &tickets.Machine{}, func(cur *tickets.Ticket) (bool, error) { return tickets.CheckRelease(by, cur, machine) })
}

// claim is the frame Claim and Release share: judge, and when the rule says
// there is something to change, set the claim to holder's. Neither changes
// the version; a release that let a claim go is on the feed.
func (s *Store) claim(by ident.Principal, id ident.TicketID, holder *tickets.Machine, check func(cur *tickets.Ticket) (bool, error)) (*tickets.Ticket, error) {
	s.mu.Lock()
	defer s.unlock()
	n, r, err := s.lookup(id)
	if err != nil {
		return nil, err
	}
	a, err := s.actorFor(by)
	if err != nil {
		return nil, err
	}
	change, err := check(s.view(n, false))
	if err != nil {
		return nil, err
	}
	if change || holder.ID != "" {
		r.ticket.ClaimedBy, r.ticket.ClaimedHost = holder.ID, holder.Host()
	}
	if change && holder.ID == "" {
		s.emit(a, tickets.EventReleased, n)
	}
	return s.view(n, true), nil
}
