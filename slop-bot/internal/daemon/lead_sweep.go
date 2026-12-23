package daemon

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/lifecycle"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// leadSweepEvery is the periodic "is anything stuck?" nudge to the lead of
// each open epic. It only fires for epics with active tickets.
const leadSweepEvery = 10 * time.Minute

func (d *Daemon) leadSweep() lifecycle.Component {
	if !d.opts.Config.Workflow.Enabled {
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

// askLeads asks the lead of each open epic whether anything is stuck.
func (d *Daemon) askLeads(ctx context.Context) error {
	rows, err := d.state.Workflow.List(ctx)
	if err != nil {
		return err
	}
	for _, epic := range rows {
		if epic.Kind != "epic" {
			continue
		}
		et, err := d.tickets.Get(ctx, epic.TicketID)
		if err != nil || et.Status.Terminal() {
			continue
		}
		active := d.activeChildren(ctx, rows, epic.TicketID)
		lead, err := d.state.Agents.LiveForTicket(ctx, epic.TicketID)
		if err != nil || lead == nil {
			continue
		}
		msg := fmt.Sprintf("Periodic sweep (every %s): epic %s is still open", leadSweepEvery, epic.TicketID)
		if len(active) > 0 {
			msg += " with active tickets: " + strings.Join(active, ", ")
		}
		msg += ". Check whether anything is unexpectedly stuck (waiting on a human, an unmerged PR, a failed step) and progress it; leave deliberate waits alone."
		if _, err := d.agents.Tell(ctx, ident.UserPrincipal(), string(lead.ID), msg, false); err != nil {
			d.opts.Logger.Warn("workflow: periodic lead sweep nudge", "epic", epic.TicketID, "lead", lead.ID, "err", err)
		}
	}
	return nil
}

// activeChildren lists a ticket's non-terminal task children under epic.
func (d *Daemon) activeChildren(ctx context.Context, rows []*state.Workflow, epic ident.TicketID) []string {
	var active []string
	for _, child := range rows {
		if child.TicketID == epic || child.Kind == "epic" {
			continue
		}
		parent := child.Parent
		if parent == "" {
			parent = child.EpicID
		}
		if ident.TicketID(strings.TrimPrefix(string(parent), "#")) != epic {
			continue
		}
		ct, err := d.tickets.Get(ctx, child.TicketID)
		if err != nil || ct.Status.Terminal() {
			continue
		}
		active = append(active, fmt.Sprintf("#%s %s/%s", child.TicketID, ct.Status, child.Stage))
	}
	return active
}
