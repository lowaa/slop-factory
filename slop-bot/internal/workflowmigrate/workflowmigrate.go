// Package workflowmigrate moves slop-bot's old state.db workflow rows
// (workflow_tickets + workflow_sessions) into the ticketing workflow tables.
//
// It is safe to run again after a crash or a partial run: every row is
// written through TicketingSystem.EnsureWorkflow, which creates a missing
// row in one transaction and never overwrites one that already exists.
// Read the source state.db (or a copy of it), open the target ticketing
// system, and call Run. Rows whose ticket no longer exists in the ticketing
// system are reported as Missing and skipped, so they cannot block the rest.
package workflowmigrate

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sort"

	"github.com/lowaa/go-server-kit/clock"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Options says where the old workflows are and where they go.
type Options struct {
	StatePath string
	Tickets   tickets.TicketingSystem
	// By is the principal recorded on the imported workflow rows; user when
	// zero.
	By ident.Principal
	// Logger receives state.db's opening/migration progress; discarded when nil.
	Logger *slog.Logger
	// Clock stamps the state.db read; real when nil.
	Clock clock.Clock
}

// Report counts what a run did. Running Run again reports Imported 0 and the
// same Existing/Total once every row is in place.
type Report struct {
	Total    int
	Imported int
	Existing int
	Missing  []ident.TicketID
}

// Run imports every workflow_tickets row from opts.StatePath into opts.Tickets.
func Run(ctx context.Context, opts Options) (Report, error) {
	var report Report
	by, err := migrationPrincipal(opts.By)
	if err != nil {
		return report, err
	}
	src, err := openSource(ctx, opts)
	if err != nil {
		return report, err
	}
	defer func() { _ = src.Close() }()
	rows, err := src.Workflow.List(ctx)
	if err != nil {
		return report, err
	}
	report.Total = len(rows)
	leads, err := sourceLeads(ctx, src, rows)
	if err != nil {
		return report, err
	}
	m := &migrator{src: src, target: opts.Tickets, by: by, leads: leads, report: &report}
	for _, row := range rows {
		if err := m.importRow(ctx, row); err != nil {
			return report, err
		}
	}
	return report, nil
}

type migrator struct {
	src    *state.State
	target tickets.TicketingSystem
	by     ident.Principal
	leads  map[ident.TicketID]ident.AgentID
	report *Report
}

func migrationPrincipal(by ident.Principal) (ident.Principal, error) {
	if !by.Valid() {
		by = ident.UserPrincipal()
	}
	if err := tickets.CheckPrincipal(by); err != nil {
		return by, fmt.Errorf("workflowmigrate: invalid principal: %w", err)
	}
	return by, nil
}

func openSource(ctx context.Context, opts Options) (*state.State, error) {
	if opts.StatePath == "" || opts.Tickets == nil {
		return nil, fmt.Errorf("workflowmigrate: StatePath and Tickets are required")
	}
	if _, err := os.Stat(opts.StatePath); err != nil {
		return nil, fmt.Errorf("workflowmigrate: state.db %s: %w", opts.StatePath, err)
	}
	log := opts.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	clk := opts.Clock
	if clk == nil {
		clk = clock.Real{}
	}
	src, err := state.Open(ctx, &state.Options{Path: opts.StatePath, Logger: log, Clock: clk})
	if err != nil {
		return nil, fmt.Errorf("workflowmigrate: opening state.db: %w", err)
	}
	return src, nil
}

func sourceLeads(ctx context.Context, src *state.State, rows []*state.Workflow) (map[ident.TicketID]ident.AgentID, error) {
	leads := map[ident.TicketID]ident.AgentID{}
	for _, row := range rows {
		lead, err := src.WorkflowSessions.LatestForRole(ctx, row.TicketID, "lead")
		if err != nil {
			return nil, err
		}
		leads[row.TicketID] = lead
	}
	return leads, nil
}

func (m *migrator) importRow(ctx context.Context, row *state.Workflow) error {
	if _, err := m.target.GetWorkflow(ctx, row.TicketID); err == nil {
		m.report.Existing++
		return nil
	} else if !errors.Is(err, tickets.ErrNotFound) {
		return fmt.Errorf("workflowmigrate: reading workflow for ticket %s: %w", row.TicketID, err)
	}
	tk, err := m.target.Get(ctx, row.TicketID)
	if err != nil {
		if errors.Is(err, tickets.ErrNotFound) {
			m.report.Missing = append(m.report.Missing, row.TicketID)
			return nil
		}
		return fmt.Errorf("workflowmigrate: reading ticket %s: %w", row.TicketID, err)
	}
	w, err := convert(ctx, m.src, row, m.leads, tk.Status)
	if err != nil {
		return err
	}
	if _, err := m.target.EnsureWorkflow(ctx, m.by, w); err != nil {
		if errors.Is(err, tickets.ErrNotFound) {
			m.report.Missing = append(m.report.Missing, w.Ticket)
			return nil
		}
		return fmt.Errorf("workflowmigrate: importing workflow for ticket %s: %w", w.Ticket, err)
	}
	m.report.Imported++
	return nil
}

func convert(ctx context.Context, src *state.State, row *state.Workflow, leads map[ident.TicketID]ident.AgentID, status tickets.Status) (*tickets.Workflow, error) {
	kind := tickets.WorkflowKind(row.Kind)
	if kind != tickets.WorkflowTask && kind != tickets.WorkflowEpic {
		return nil, fmt.Errorf("workflowmigrate: ticket %s has unknown kind %q", row.TicketID, row.Kind)
	}
	stage := tickets.Stage(row.Stage)
	if stage == tickets.StageDone && status == tickets.StatusCancelled {
		stage = tickets.StageCancelled
	}
	sessions, err := src.WorkflowSessions.ForTicket(ctx, row.TicketID)
	if err != nil {
		return nil, err
	}
	lead, err := resolveLead(ctx, src, row, leads)
	if err != nil {
		return nil, err
	}
	dev, err := latestRole(ctx, src, row.TicketID, "dev")
	if err != nil {
		return nil, err
	}
	if dev == "" {
		dev = firstNonEmpty(row.ResumeAgent, row.DevAgent)
	}
	reviewer := row.ReviewAgent
	if reviewer == "" {
		reviewer, err = latestRole(ctx, src, row.TicketID, "review")
		if err != nil {
			return nil, err
		}
	}
	c := tickets.WorkflowCtx{
		Kind: kind, Lead: lead, Dev: dev, Reviewer: reviewer,
		Workers: convertWorkers(row, kind, sessions, lead), EverStarted: everStarted(row, kind, sessions),
	}
	applyPRFacts(row, kind, stage, &c)
	return &tickets.Workflow{
		Ticket: row.TicketID, Stage: stage, Ctx: c,
		Parent: row.Parent, Epic: row.EpicID,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}, nil
}

func resolveLead(ctx context.Context, src *state.State, row *state.Workflow, leads map[ident.TicketID]ident.AgentID) (ident.AgentID, error) {
	if lead := leads[row.TicketID]; lead != "" {
		return lead, nil
	}
	for _, candidate := range []ident.TicketID{row.Parent, row.EpicID} {
		if candidate == "" {
			continue
		}
		if lead := leads[candidate]; lead != "" {
			return lead, nil
		}
		lead, err := latestRole(ctx, src, candidate, "lead")
		if err != nil {
			return "", err
		}
		if lead != "" {
			return lead, nil
		}
	}
	return "", nil
}

func latestRole(ctx context.Context, src *state.State, ticket ident.TicketID, role string) (ident.AgentID, error) {
	id, err := src.WorkflowSessions.LatestForRole(ctx, ticket, role)
	if err != nil {
		return "", fmt.Errorf("workflowmigrate: reading latest %s session for ticket %s: %w", role, ticket, err)
	}
	return id, nil
}

func firstNonEmpty(values ...ident.AgentID) ident.AgentID {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func firstNonEmptyID(values ...ident.TicketID) ident.TicketID {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func convertWorkers(row *state.Workflow, kind tickets.WorkflowKind, sessions map[ident.AgentID]string, lead ident.AgentID) []ident.AgentID {
	workers := map[ident.AgentID]bool{}
	for _, old := range []ident.AgentID{row.DevAgent, row.ResumeAgent} {
		if old != "" {
			workers[old] = true
		}
	}
	for agent, role := range sessions {
		if role == "dev" || (role == "lead" && kind == tickets.WorkflowTask) {
			workers[agent] = true
		}
	}
	if kind == tickets.WorkflowTask && row.Role == "lead" && lead != "" {
		workers[lead] = true
	}
	if len(workers) == 0 {
		return nil
	}
	out := make([]ident.AgentID, 0, len(workers))
	for id := range workers {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func applyPRFacts(row *state.Workflow, kind tickets.WorkflowKind, stage tickets.Stage, c *tickets.WorkflowCtx) {
	if row.PR == "" {
		if kind != tickets.WorkflowTask {
			return
		}
		switch stage {
		case tickets.StageInReview, tickets.StageReviewing, tickets.StageChangesRequested, tickets.StageApproved:
			c.NoPR, c.NoPRReason = true, "migrated without a PR"
		case tickets.StageDone, tickets.StageCancelled:
			if c.EverStarted {
				c.NoPR, c.NoPRReason = true, "migrated without a PR"
			}
		}
		return
	}
	merged := stage == tickets.StageMerging || stage == tickets.StageDone
	c.PRs = []tickets.PullRequest{{ID: row.PR, Merged: merged}}
	approved := stage == tickets.StageApproved || (merged && row.ReviewAgent != "")
	if approved {
		c.Approved = map[string]string{row.PR: tickets.LegacyApproval}
	}
	if merged && !approved {
		c.MergedWithoutReview = true
	}
}

func everStarted(row *state.Workflow, kind tickets.WorkflowKind, sessions map[ident.AgentID]string) bool {
	if len(sessions) > 0 || row.DevAgent != "" || row.ResumeAgent != "" {
		return true
	}
	stage := tickets.Stage(row.Stage)
	if kind == tickets.WorkflowEpic {
		return stage != tickets.StageLeadIntake && stage != tickets.StageCancelled
	}
	return stage != tickets.StageDevReady && stage != tickets.StageCancelled
}
