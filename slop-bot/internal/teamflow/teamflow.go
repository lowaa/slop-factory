// Package teamflow says which tickets are in the team workflow, for the
// rules that apply only there. A ticket is in it while workflow.enabled is
// on and it has a workflow row: rows stay behind when the workflow is
// turned off, and must not hold a ticket to its rules after that.
package teamflow

import (
	"context"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Rows is where the workflow rows are kept (state.WorkflowTickets).
type Rows interface {
	Find(ctx context.Context, id ident.TicketID) (*state.Workflow, error)
}

// Membership answers for the workflow as the config in force has it.
type Membership struct {
	rows    Rows
	enabled func() bool
}

// New is a Membership over rows; enabled reports workflow.enabled now, so
// a reload that turns the workflow off takes effect at once.
func New(rows Rows, enabled func() bool) *Membership {
	return &Membership{rows: rows, enabled: enabled}
}

// Of is ticket id's workflow row, or nil when the ticket isn't in the
// workflow.
func (m *Membership) Of(ctx context.Context, id ident.TicketID) (*state.Workflow, error) {
	if m == nil || m.rows == nil || !m.enabled() {
		return nil, nil
	}
	return m.rows.Find(ctx, id)
}

// In reports whether ticket id is in the workflow.
func (m *Membership) In(ctx context.Context, id ident.TicketID) (bool, error) {
	wf, err := m.Of(ctx, id)
	return wf != nil, err
}

// Annotate gives the ticketing rules what only the workflow knows about a
// change by `by` to ticket id: that the ticket is in it, and its parent
// when by is the parent agent closing it. Whatever the caller set there is
// replaced: only a workflow row may say either.
func (m *Membership) Annotate(ctx context.Context, by ident.Principal, id ident.TicketID, ch *tickets.TicketChange) error {
	ch.InWorkflow, ch.ParentTicket = false, ""
	wf, err := m.Of(ctx, id)
	if err != nil || wf == nil {
		return err
	}
	ch.InWorkflow = true
	if !by.IsUser() && closesOnly(ch) && Parent(wf) == by.Ticket {
		ch.ParentTicket = by.Ticket
	}
	return nil
}

// Parent is the ticket a workflow row's ticket answers to: its parent, or
// its epic.
func Parent(wf *state.Workflow) ident.TicketID {
	if wf.Parent != "" {
		return wf.Parent
	}
	return wf.EpicID
}

// closesOnly reports whether ch marks a ticket done and edits nothing else
// (a comment may go with it).
func closesOnly(ch *tickets.TicketChange) bool {
	return ch.Status != nil && *ch.Status == tickets.StatusDone &&
		ch.Title == nil && ch.Body == nil && ch.Agent == nil && ch.AutoMerge == nil &&
		ch.Urgent == nil && ch.Background == nil && ch.Repos == nil && ch.Needs == nil
}
