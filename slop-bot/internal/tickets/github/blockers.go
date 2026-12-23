package github

import (
	"context"
	"fmt"
	"strconv"

	"github.com/lowaa/slop-factory/slop-bot/internal/githubapi"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

const blockedBy = "/dependencies/blocked_by"

// GitHub addresses the subject by its project and number but the blocker
// by its database ID, even when the two issues belong to different repos.
func (s *System) dependency(ctx context.Context, path string, id ident.TicketID, add bool) error {
	link, ok := s.Link(id)
	if !ok {
		return tickets.ErrNotFound
	}
	n, err := strconv.ParseInt(link.RemoteKey, 10, 64)
	if err != nil {
		return err
	}
	if add {
		return s.api.Call(ctx, "POST", path+blockedBy, map[string]int64{"issue_id": n}, nil)
	}
	return s.api.Call(ctx, "DELETE", path+blockedBy+"/"+link.RemoteKey, nil, nil)
}

// The summary lets a poll observe a removal without another API request
// for every issue in the project. Work admission always reads the edges.
func (s *System) syncDependencies(ctx context.Context, c *current) error {
	if c.issue.Dependencies == nil {
		return nil
	}
	if c.issue.Dependencies.TotalBlockedBy == 0 {
		// Ticket.BlockedBy omits done blockers. A forgotten edge would
		// start blocking again if that issue reopened.
		s.graphMu.Lock()
		defer s.graphMu.Unlock()
		return s.reconcileEdges(ctx, c, nil, false)
	}
	return s.dependencies(ctx, c)
}

func (s *System) dependencies(ctx context.Context, c *current) error {
	s.graphMu.Lock()
	defer s.graphMu.Unlock()
	return s.readEdges(ctx, c, false)
}

func (s *System) readEdges(ctx context.Context, c *current, reverse bool) error {
	path := c.path + blockedBy
	if reverse {
		path = c.path + "/dependencies/blocking"
	}
	rows, err := githubapi.Pages[issue](ctx, s.api, path)
	if err != nil {
		return err
	}
	wanted := map[ident.TicketID]bool{}
	for i := range rows {
		other := &rows[i]
		r := s.projects[other.project()]
		if r == nil {
			return fmt.Errorf("%w: %s has a dependency outside the configured projects", tickets.ErrBlocked, c.ticket.ID)
		}
		if err := s.record(ctx, r, other, r == c.repo); err != nil {
			return err
		}
		if !reverse && other.closed() != tickets.StatusDone {
			c.remoteBlocked = true
		}
		wanted[r.id(other.Number)] = true
	}
	return s.reconcileEdges(ctx, c, wanted, reverse)
}

func (s *System) reconcileEdges(ctx context.Context, c *current, wanted map[ident.TicketID]bool, reverse bool) error {
	id := c.ticket.ID
	old, err := s.Projection.Blockers(ctx, id)
	if err != nil {
		return err
	}
	edges := old.BlockedBy
	if reverse {
		edges = old.Blocks
	}
	for _, edge := range edges {
		if !wanted[edge.Ticket.ID] {
			if err := s.syncEdge(ctx, id, edge.Ticket.ID, reverse, false); err != nil {
				return err
			}
		}
		delete(wanted, edge.Ticket.ID)
	}
	for other := range wanted {
		if err := s.syncEdge(ctx, id, other, reverse, true); err != nil {
			return err
		}
	}
	c.ticket, err = s.Projection.Get(ctx, id)
	return err
}

func (s *System) syncEdge(ctx context.Context, id, other ident.TicketID, reverse, add bool) error {
	if reverse {
		id, other = other, id
	}
	edit := s.Projection.RemoveBlocker
	if add {
		edit = s.Projection.AddBlocker
	}
	_, err := edit(ctx, ident.UserPrincipal(), id, other)
	return err
}

func (s *System) Blockers(ctx context.Context, id ident.TicketID) (*tickets.BlockerSet, error) {
	c, err := s.lock(ctx, id)
	if err != nil {
		return nil, err
	}
	defer c.unlock()
	s.graphMu.Lock()
	defer s.graphMu.Unlock()
	if err := s.readEdges(ctx, c, false); err != nil {
		return nil, err
	}
	if summary := c.issue.Dependencies; summary != nil {
		if summary.TotalBlocking > 0 {
			err = s.readEdges(ctx, c, true)
		} else {
			err = s.reconcileEdges(ctx, c, nil, true)
		}
		if err != nil {
			return nil, err
		}
	}
	return s.Projection.Blockers(ctx, id)
}

func (s *System) AddBlocker(ctx context.Context, by ident.Principal, id, other ident.TicketID) (*tickets.BlockerChange, error) {
	return s.edit(ctx, by, id, other, true)
}
func (s *System) RemoveBlocker(ctx context.Context, by ident.Principal, id, other ident.TicketID) (*tickets.BlockerChange, error) {
	return s.edit(ctx, by, id, other, false)
}

func (s *System) edit(ctx context.Context, by ident.Principal, id, other ident.TicketID, add bool) (*tickets.BlockerChange, error) {
	if id == other {
		return nil, tickets.ErrCycle
	}
	if _, err := s.Get(ctx, other); err != nil {
		return nil, err
	}
	c, err := s.lockWrite(ctx, by, id)
	if err != nil {
		return nil, err
	}
	defer c.unlock()
	if err := tickets.CheckBlockerEdit(by, c.ticket); err != nil {
		return nil, err
	}
	s.graphMu.Lock()
	defer s.graphMu.Unlock()
	if err := s.readEdges(ctx, c, false); err != nil {
		return nil, err
	}
	return s.changeEdge(ctx, c, by, other, add)
}

// Hold graphMu from the dependency read through the POST and local commit.
// Concurrent edits in different projects can otherwise form a cycle.
func (s *System) changeEdge(ctx context.Context, c *current, by ident.Principal, other ident.TicketID, add bool) (*tickets.BlockerChange, error) {
	id := c.ticket.ID
	edges, err := s.Projection.Blockers(ctx, id)
	if err != nil {
		return nil, err
	}
	found := false
	for _, e := range edges.BlockedBy {
		if e.Ticket.ID == other {
			found = true
			if !add {
				if err := tickets.CheckBlockerRemoval(by, e.AddedBy); err != nil {
					return nil, err
				}
			}
		}
	}
	if found == add {
		return &tickets.BlockerChange{Ticket: c.ticket}, nil
	}
	if add {
		if err := s.CheckCycle(ctx, id, other); err != nil {
			return nil, err
		}
	}
	if err := s.dependency(ctx, c.path, other, add); err != nil {
		return nil, err
	}
	if add {
		return s.Projection.AddBlocker(ctx, by, id, other)
	}
	return s.Projection.RemoveBlocker(ctx, by, id, other)
}
