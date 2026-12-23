package daemon

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/lifecycle"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// leadSweepEvery is the periodic "is anything stuck?" nudge to the lead of
// each open epic. It only fires for epics with active tickets.
const leadSweepEvery = 10 * time.Minute

func (d *Daemon) leadSweep() lifecycle.Component {
	if d.agents.Flow() == nil {
		return &noopComponent{name: "lead sweep"}
	}
	return &lifecycle.Periodic{
		N: "lead sweep", Every: leadSweepEvery, Clock: d.opts.Clock, Logger: d.opts.Logger,
		Run: d.sweepLeads,
	}
}

func (d *Daemon) sweepLeads(ctx context.Context) error {
	if !d.live.Current().Workflow.Enabled {
		return nil
	}
	return d.askLeads(ctx)
}

func (d *Daemon) askLeads(ctx context.Context) error {
	rows := d.workflowRows(ctx)
	for _, epic := range rows {
		if err := ctx.Err(); err != nil {
			return err
		}
		if epic.Ctx.Kind != tickets.WorkflowEpic {
			continue
		}
		et, err := d.tickets.Get(ctx, epic.Ticket)
		if err != nil || et.Status.Terminal() {
			continue
		}
		active := d.activeChildren(ctx, rows, epic.Ticket)
		lead, err := d.state.Agents.LiveForTicket(ctx, epic.Ticket)
		if err != nil || lead == nil {
			continue
		}
		msg := fmt.Sprintf("Periodic sweep (every %s): epic %s is still open", leadSweepEvery, epic.Ticket)
		if len(active) > 0 {
			msg += " with active tickets: " + strings.Join(active, ", ")
		}
		msg += ". Check whether anything is unexpectedly stuck (waiting on a human, an unmerged PR, a failed step) and progress it; leave deliberate waits alone."
		if _, err := d.agents.Tell(ctx, ident.UserPrincipal(), string(lead.ID), msg, false); err != nil {
			d.opts.Logger.Warn("workflow: periodic lead sweep nudge", "epic", epic.Ticket, "lead", lead.ID, "err", err)
		}
	}
	return ctx.Err()
}

// activeChildren lists a ticket's non-terminal task children under epic.
func (d *Daemon) activeChildren(ctx context.Context, rows []*tickets.Workflow, epic ident.TicketID) []string {
	var active []string
	for _, child := range rows {
		if child.Ticket == epic || child.Ctx.Kind != tickets.WorkflowTask {
			continue
		}
		parent := tickets.WorkflowParent(child)
		if parent != epic {
			continue
		}
		ct, err := d.tickets.Get(ctx, child.Ticket)
		if err != nil || ct.Status.Terminal() {
			continue
		}
		active = append(active, fmt.Sprintf("#%s %s/%s", child.Ticket, ct.Status, child.Stage))
	}
	return active
}

// workflowRows lists every ticket that has a workflow row in ticketing.
func (d *Daemon) workflowRows(ctx context.Context) []*tickets.Workflow {
	flow := d.agents.Flow()
	if flow == nil {
		return nil
	}
	all, err := tickets.ListAll(ctx, d.tickets, &tickets.Query{})
	if err != nil {
		d.opts.Logger.Warn("workflow: listing tickets", "err", err)
		return nil
	}
	rows := make([]*tickets.Workflow, 0, len(all))
	for _, t := range all {
		wf, err := flow.Of(ctx, t.ID)
		if err != nil || wf == nil {
			continue
		}
		rows = append(rows, wf)
	}
	return rows
}
