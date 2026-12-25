package daemon

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/lifecycle"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	ticketapi "github.com/lowaa/slop-factory/ticketing/api"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// leadSweepEvery is the periodic "is anything stuck?" nudge to the lead of
// each open epic. It only fires for epics with active tickets.
const leadSweepEvery = 10 * time.Minute

// compactLeadSweeps clears sweep notices piled up before sweeps coalesced. It
// runs once as the daemon opens, before any component starts, and is idempotent.
func (d *Daemon) compactLeadSweeps(ctx context.Context) error {
	compactions, err := d.state.Messages.CompactLeadSweeps(ctx)
	if err != nil {
		return fmt.Errorf("daemon: compacting piled lead sweeps at startup: %w", err)
	}
	for _, c := range compactions {
		d.opts.Logger.Info("daemon: compacted piled lead sweep notices",
			"lead", c.Lead, "kept_id", c.KeptID, "removed", c.Removed, "updated", c.Updated)
	}
	return nil
}

func (d *Daemon) leadSweep() lifecycle.Component {
	if d.agents.Flow() == nil {
		return &noopComponent{name: "lead sweep"}
	}
	d.leadSweeper = &lifecycle.Periodic{
		N: "lead sweep", Every: leadSweepEvery, Clock: d.opts.Clock, Logger: d.opts.Logger,
		Run: d.sweepLeads,
	}
	return d.leadSweeper
}

func (d *Daemon) sweepLeads(ctx context.Context) error { return d.askLeads(ctx) }

func (d *Daemon) askLeads(ctx context.Context) error {
	d.leadSweeps.Lock()
	defer d.leadSweeps.Unlock()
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
		active, waiting := d.childWork(ctx, rows, epic.Ticket)
		if len(active) == 0 && waiting {
			// Lead-filed tickets waiting for the user to accept them are a
			// deliberate wait: the lead already asked, so don't nudge it.
			continue
		}
		lead, err := d.state.Agents.LiveForTicket(ctx, epic.Ticket)
		if err != nil || lead == nil {
			continue
		}
		msg := fmt.Sprintf("%s (every %s): epic %s is still open", state.LeadSweepPrefix, leadSweepEvery, epic.Ticket)
		if len(active) > 0 {
			msg += " with active tickets: " + strings.Join(active, ", ")
		}
		msg += ". Check whether anything is unexpectedly stuck (waiting on a human, an unmerged PR, a failed step) and progress it; leave deliberate waits alone."
		if _, err := d.agents.SweepNotice(ctx, string(lead.ID), msg); err != nil {
			d.opts.Logger.Warn("workflow: periodic lead sweep nudge", "epic", epic.Ticket, "lead", lead.ID, "err", err)
		}
	}
	return ctx.Err()
}

// childWork lists a ticket's non-terminal task children under epic that are
// active, and reports whether any are lead-filed tickets waiting for the user
// to accept them (agent-filed and unassigned). Those wait deliberately.
func (d *Daemon) childWork(ctx context.Context, rows []*tickets.Workflow, epic ident.TicketID) (active []string, waiting bool) {
	for _, child := range rows {
		if child.Ticket == epic || child.Ctx.Kind != tickets.WorkflowTask {
			continue
		}
		parent := tickets.WorkflowParent(child)
		if parent != epic {
			continue
		}
		ct, err := d.tickets.Get(ctx, child.Ticket)
		if err != nil {
			d.opts.Logger.Warn("workflow: periodic lead sweep reading a child", "epic", epic, "ticket", child.Ticket, "err", err)
			continue
		}
		if ct.Status.Terminal() {
			continue
		}
		if ct.AgentCreated() && ct.AssigneeID == "" {
			waiting = true
			continue
		}
		active = append(active, fmt.Sprintf("#%s %s/%s", child.Ticket, ct.Status, child.Stage))
	}
	return active, waiting
}

// activeChildren lists a ticket's non-terminal task children under epic that
// are active (not waiting for the user to accept them).
func (d *Daemon) activeChildren(ctx context.Context, rows []*tickets.Workflow, epic ident.TicketID) []string {
	active, _ := d.childWork(ctx, rows, epic)
	return active
}

// workflowRows lists every ticket that has a workflow row in ticketing.
func (d *Daemon) workflowRows(ctx context.Context) []*tickets.Workflow {
	flow := d.agents.Flow()
	if flow == nil {
		return nil
	}
	rows, err := flow.ReadRows(ctx, false)
	if err != nil {
		if !errors.Is(err, ticketapi.ErrUnsupported) {
			d.opts.Logger.Warn("workflow: listing workflow rows", "err", err)
		}
		return nil
	}
	return rows.All()
}
