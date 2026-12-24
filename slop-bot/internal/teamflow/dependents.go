package teamflow

import (
	"context"
	"errors"
	"slices"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// checkDependents refuses a cancellation the store would, before the caller
// writes the rest of its edit and before the journal takes it on: a refusal
// is an answer to whoever asked, not a change to tell the user has failed.
// The store judges it again as it writes, so what can't be read here is left
// to it.
func (m *Membership) checkDependents(ctx context.Context, by ident.Principal, cur *tickets.Ticket, wf *tickets.Workflow, ev *tickets.WorkflowCancel) error {
	if err := tickets.CheckDecision(ev.Dependents, true); err != nil {
		return err
	}
	cancelled := []ident.TicketID{cur.ID}
	if ev.WithChildren {
		var err error
		if cancelled, err = m.withChildren(ctx, wf); err != nil {
			return unread(err)
		}
	}
	waiting, err := m.waitingOn(ctx, cancelled)
	if err != nil {
		return unread(err)
	}
	c := &tickets.Cancellation{By: by, Ticket: cur.ID, Waiting: waiting, Decision: ev.Dependents}
	if err := tickets.CheckDependents(c); err != nil || !c.Lifts() || ev.Dependents.Choice != tickets.DependentsReplace {
		return err
	}
	replacement, err := m.tickets.Get(ctx, ev.Dependents.ReplaceWith)
	if errors.Is(err, tickets.ErrNotFound) {
		return err
	}
	if err != nil {
		return unread(err)
	}
	return tickets.CheckReplacement(replacement, cancelled)
}

// unread leaves a failed read for the store to run into, or not.
func unread(error) error { return nil }

// withChildren is wf's ticket and the open children that go with it.
func (m *Membership) withChildren(ctx context.Context, wf *tickets.Workflow) ([]ident.TicketID, error) {
	all, rows := []ident.TicketID{wf.Ticket}, []*tickets.Workflow{wf}
	for len(rows) > 0 {
		epic := rows[0]
		rows = rows[1:]
		if epic == nil || epic.Ctx.Kind != tickets.WorkflowEpic {
			continue
		}
		for _, child := range epic.Ctx.OpenChildren {
			if slices.Contains(all, child) {
				continue
			}
			all = append(all, child)
			row, err := m.Of(ctx, child)
			if err != nil {
				return nil, err
			}
			rows = append(rows, row)
		}
	}
	return all, nil
}

func (m *Membership) waitingOn(ctx context.Context, cancelled []ident.TicketID) ([]tickets.WaitingEdge, error) {
	var out []tickets.WaitingEdge
	for _, id := range cancelled {
		set, err := m.tickets.Blockers(ctx, id)
		if err != nil {
			return nil, err
		}
		for _, e := range set.Blocks {
			if e.Ticket.Status.Terminal() || slices.Contains(cancelled, e.Ticket.ID) {
				continue
			}
			t, err := m.tickets.Get(ctx, e.Ticket.ID)
			if err != nil {
				return nil, err
			}
			out = append(out, tickets.WaitingEdge{Ticket: t, WaitsOn: id, AddedBy: e.AddedBy})
		}
	}
	return out, nil
}
