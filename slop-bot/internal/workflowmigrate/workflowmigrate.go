// Package workflowmigrate moves slop-bot's old state.db workflow rows
// (workflow_tickets, workflow_sessions and the stored reviews) into the
// ticketing workflow tables.
//
// Read the source state.db read-only: nothing in the source file is created,
// migrated or written. Before running it, stop slop-bot and back up both
// state.db (with any -wal/-shm alongside it) and the tickets database; the
// target rows are written through TicketingSystem.ImportWorkflow, one row per
// transaction, and an existing workflow row is never overwritten, so the run
// is safe to repeat after a crash or partial run. Rows whose ticket no longer
// exists in the ticketing system are reported as Missing and skipped.
package workflowmigrate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"

	"github.com/uptrace/bun"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Options says where the old workflows are and where they go.
type Options struct {
	StatePath string
	Tickets   tickets.TicketingSystem
	// By is the principal recorded on the imported workflow rows; user when
	// zero.
	By ident.Principal
}

// Correction records a workflow stage that changed while importing because
// the ticket's own status won, or an approved task returned for review.
type Correction struct {
	Ticket       ident.TicketID
	OldStage     tickets.Stage
	NewStage     tickets.Stage
	TicketStatus tickets.Status
	Reason       string
}

// Report counts what a run did. Running Run again reports Imported 0 and the
// same Existing/Total once every row is in place.
type Report struct {
	Total       int
	Imported    int
	Existing    int
	Missing     []ident.TicketID
	Corrections []Correction
}

type legacyWorkflow struct {
	bun.BaseModel `bun:"table:workflow_tickets"`

	TicketID    string `bun:"ticket_id,pk"`
	Kind        string `bun:"kind"`
	Role        string `bun:"role"`
	Stage       string `bun:"stage"`
	EpicID      string `bun:"epic_id"`
	Parent      string `bun:"parent"`
	PR          string `bun:"pr"`
	DevAgent    string `bun:"dev_agent"`
	ReviewAgent string `bun:"review_agent"`
	ResumeAgent string `bun:"resume_agent"`
	CreatedAt   int64  `bun:"created_at"`
	UpdatedAt   int64  `bun:"updated_at"`
}

type legacySession struct {
	bun.BaseModel `bun:"table:workflow_sessions"`

	AgentID   string `bun:"agent_id,pk"`
	TicketID  string `bun:"ticket_id"`
	Role      string `bun:"role"`
	CreatedAt int64  `bun:"created_at"`
}

type legacyReview struct {
	bun.BaseModel `bun:"table:reviews"`

	TicketID string `bun:"ticket_id"`
	Repo     string `bun:"repo"`
	URL      string `bun:"url"`
	State    string `bun:"state"`
}

type sourceData struct {
	rows     []legacyWorkflow
	sessions map[ident.TicketID]map[ident.AgentID]string
	latest   map[roleKey]ident.AgentID
	reviews  map[ident.TicketID][]legacyReview
}

type roleKey struct {
	ticket ident.TicketID
	role   string
}

// Run imports every workflow_tickets row from opts.StatePath into opts.Tickets.
func Run(ctx context.Context, opts Options) (Report, error) {
	var report Report
	if opts.StatePath == "" || opts.Tickets == nil {
		return report, fmt.Errorf("workflowmigrate: StatePath and Tickets are required")
	}
	if _, err := os.Stat(opts.StatePath); err != nil {
		return report, fmt.Errorf("workflowmigrate: state.db %s: %w", opts.StatePath, err)
	}
	by, err := migrationPrincipal(opts.By)
	if err != nil {
		return report, err
	}
	src, err := readSource(ctx, opts.StatePath)
	if err != nil {
		return report, err
	}
	report.Total = len(src.rows)
	m := &migrator{src: src, target: opts.Tickets, by: by, report: &report}
	for i := range src.rows {
		if err := m.importRow(ctx, &src.rows[i]); err != nil {
			return report, err
		}
	}
	return report, nil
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

func readSource(ctx context.Context, path string) (*sourceData, error) {
	out := &sourceData{
		sessions: map[ident.TicketID]map[ident.AgentID]string{},
		latest:   map[roleKey]ident.AgentID{},
		reviews:  map[ident.TicketID][]legacyReview{},
	}
	err := sqlitex.ReadFile(ctx, path, func(ctx context.Context, q sqlitex.Q) error {
		ok, err := tableExists(ctx, q, "workflow_tickets")
		if err != nil || !ok {
			return err
		}
		if err := readWorkflowRows(ctx, q, out); err != nil {
			return err
		}
		if err := readSessions(ctx, q, out); err != nil {
			return err
		}
		return readReviews(ctx, q, out)
	})
	if err != nil {
		return nil, fmt.Errorf("workflowmigrate: reading state.db %s: %w", path, err)
	}
	return out, nil
}

func readWorkflowRows(ctx context.Context, q sqlitex.Q, out *sourceData) error {
	if err := q.NewSelect().Model(&out.rows).Order("created_at", "ticket_id").Scan(ctx); err != nil {
		return fmt.Errorf("workflowmigrate: reading workflow_tickets: %w", err)
	}
	return nil
}

func readSessions(ctx context.Context, q sqlitex.Q, out *sourceData) error {
	ok, err := tableExists(ctx, q, "workflow_sessions")
	if err != nil || !ok {
		return err
	}
	var sessions []legacySession
	if err := q.NewSelect().Model(&sessions).Order("created_at", "rowid").Scan(ctx); err != nil {
		return fmt.Errorf("workflowmigrate: reading workflow_sessions: %w", err)
	}
	for _, s := range sessions {
		ticket := ident.TicketID(s.TicketID)
		if out.sessions[ticket] == nil {
			out.sessions[ticket] = map[ident.AgentID]string{}
		}
		out.sessions[ticket][ident.AgentID(s.AgentID)] = s.Role
		out.latest[roleKey{ticket: ticket, role: s.Role}] = ident.AgentID(s.AgentID)
	}
	return nil
}

func readReviews(ctx context.Context, q sqlitex.Q, out *sourceData) error {
	ok, err := tableExists(ctx, q, "reviews")
	if err != nil || !ok {
		return err
	}
	var reviews []legacyReview
	if err := q.NewSelect().Model(&reviews).Order("ticket_id", "repo").Scan(ctx); err != nil {
		return fmt.Errorf("workflowmigrate: reading reviews: %w", err)
	}
	for _, r := range reviews {
		ticket := ident.TicketID(r.TicketID)
		out.reviews[ticket] = append(out.reviews[ticket], r)
	}
	return nil
}

func tableExists(ctx context.Context, q sqlitex.Q, name string) (bool, error) {
	var n int
	if err := q.NewRaw("SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?", name).Scan(ctx, &n); err != nil {
		return false, fmt.Errorf("workflowmigrate: checking table %s: %w", name, err)
	}
	return n > 0, nil
}

type migrator struct {
	src    *sourceData
	target tickets.TicketingSystem
	by     ident.Principal
	report *Report
}

func (m *migrator) importRow(ctx context.Context, row *legacyWorkflow) error {
	ticket := ident.TicketID(row.TicketID)
	if _, err := m.target.GetWorkflow(ctx, ticket); err == nil {
		m.report.Existing++
		return nil
	} else if !errors.Is(err, tickets.ErrNotFound) {
		return fmt.Errorf("workflowmigrate: reading workflow for ticket %s: %w", ticket, err)
	}
	tk, err := m.target.Get(ctx, ticket)
	if err != nil {
		if errors.Is(err, tickets.ErrNotFound) {
			m.report.Missing = append(m.report.Missing, ticket)
			return nil
		}
		return fmt.Errorf("workflowmigrate: reading ticket %s: %w", ticket, err)
	}
	w, correction, err := m.convert(row, tk.Status)
	if err != nil {
		return err
	}
	if _, err := m.target.ImportWorkflow(ctx, m.by, w); err != nil {
		if errors.Is(err, tickets.ErrNotFound) {
			m.report.Missing = append(m.report.Missing, ticket)
			return nil
		}
		return fmt.Errorf("workflowmigrate: importing workflow for ticket %s: %w", ticket, err)
	}
	m.report.Imported++
	if correction != nil {
		m.report.Corrections = append(m.report.Corrections, *correction)
	}
	return nil
}

func (m *migrator) convert(row *legacyWorkflow, status tickets.Status) (*tickets.Workflow, *Correction, error) {
	ticket := ident.TicketID(row.TicketID)
	kind := tickets.WorkflowKind(row.Kind)
	if kind != tickets.WorkflowTask && kind != tickets.WorkflowEpic {
		return nil, nil, fmt.Errorf("workflowmigrate: ticket %s has unknown kind %q", ticket, row.Kind)
	}
	sessions := m.src.sessions[ticket]
	started := everStarted(row, kind, sessions)
	oldStage := tickets.Stage(row.Stage)
	stage, reason := resolveStage(kind, oldStage, status, started)
	var correction *Correction
	if reason != "" {
		correction = &Correction{Ticket: ticket, OldStage: oldStage, NewStage: stage, TicketStatus: status, Reason: reason}
	}
	lead := m.resolveLead(row)
	dev := m.latestRole(ticket, "dev")
	if dev == "" {
		dev = firstNonEmpty(ident.AgentID(row.ResumeAgent), ident.AgentID(row.DevAgent))
	}
	reviewer := ident.AgentID(row.ReviewAgent)
	if reviewer == "" {
		reviewer = m.latestRole(ticket, "review")
	}
	c := tickets.WorkflowCtx{
		Kind: kind, Lead: lead, Dev: dev, Reviewer: reviewer,
		Workers: convertWorkers(row, kind, sessions, lead), EverStarted: started,
	}
	if oldStage != stage && (oldStage == tickets.StageDone || oldStage == tickets.StageCancelled) &&
		status != tickets.StatusDone && status != tickets.StatusCancelled {
		c.Reviewer = ""
	} else {
		applyPRFacts(row, kind, stage, status, m.src.reviews[ticket], &c)
	}
	return &tickets.Workflow{
		Ticket: ticket, Stage: stage, Ctx: c,
		Parent: ident.TicketID(row.Parent), Epic: ident.TicketID(row.EpicID),
		CreatedAt: sqlitex.Millis.Decode(row.CreatedAt), UpdatedAt: sqlitex.Millis.Decode(row.UpdatedAt),
	}, correction, nil
}

func resolveStage(kind tickets.WorkflowKind, oldStage tickets.Stage, status tickets.Status, started bool) (tickets.Stage, string) {
	switch status {
	case tickets.StatusCancelled:
		if oldStage != tickets.StageCancelled {
			return tickets.StageCancelled, "ticket status cancelled"
		}
	case tickets.StatusDone:
		if oldStage != tickets.StageDone {
			return tickets.StageDone, "ticket status done"
		}
	default:
		if oldStage == tickets.StageDone || oldStage == tickets.StageCancelled {
			initial := tickets.StageDevReady
			if kind == tickets.WorkflowEpic {
				initial = tickets.StageLeadIntake
			}
			return initial, "ticket reopened after workflow finished"
		}
		if kind == tickets.WorkflowTask && oldStage == tickets.StageApproved {
			return tickets.StageInReview, "approved task returns to in_review"
		}
	}
	return oldStage, ""
}

func (m *migrator) resolveLead(row *legacyWorkflow) ident.AgentID {
	ticket := ident.TicketID(row.TicketID)
	if lead := m.latestRole(ticket, "lead"); lead != "" {
		return lead
	}
	for _, candidate := range []ident.TicketID{ident.TicketID(row.Parent), ident.TicketID(row.EpicID)} {
		if candidate == "" {
			continue
		}
		if lead := m.latestRole(candidate, "lead"); lead != "" {
			return lead
		}
	}
	return ""
}

func (m *migrator) latestRole(ticket ident.TicketID, role string) ident.AgentID {
	return m.src.latest[roleKey{ticket: ticket, role: role}]
}

func firstNonEmpty(values ...ident.AgentID) ident.AgentID {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func convertWorkers(row *legacyWorkflow, kind tickets.WorkflowKind, sessions map[ident.AgentID]string, lead ident.AgentID) []ident.AgentID {
	workers := map[ident.AgentID]bool{}
	for _, old := range []ident.AgentID{ident.AgentID(row.DevAgent), ident.AgentID(row.ResumeAgent)} {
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

// applyPRFacts preserves the PR and merge facts without inventing a commit:
// heads stay empty (a head move fills them), no approval is recorded, and a
// missing PR is left unknown rather than treated as "no PR".
func applyPRFacts(row *legacyWorkflow, kind tickets.WorkflowKind, stage tickets.Stage, status tickets.Status, reviews []legacyReview, c *tickets.WorkflowCtx) {
	if kind != tickets.WorkflowTask {
		return
	}
	c.PRs = buildPullRequests(row.PR, stage, status, reviews)
	c.Approved = nil
	c.MergedWithoutReview = false
}

func buildPullRequests(pr string, stage tickets.Stage, status tickets.Status, reviews []legacyReview) []tickets.PullRequest {
	var ids []string
	if pr != "" {
		ids = []string{pr}
	} else {
		for _, r := range reviews {
			if r.URL != "" {
				ids = append(ids, r.URL)
			}
		}
	}
	var out []tickets.PullRequest
	for _, id := range ids {
		out = append(out, pullRequestFact(id, stage, status, reviews))
	}
	return out
}

func pullRequestFact(id string, stage tickets.Stage, status tickets.Status, reviews []legacyReview) tickets.PullRequest {
	p := tickets.PullRequest{ID: id}
	for _, r := range reviews {
		if r.URL != id {
			continue
		}
		if r.State == "merged" && status != tickets.StatusCancelled {
			p.Merged = true
		}
		if r.State == "closed" {
			p.Closed = true
		}
	}
	if (stage == tickets.StageMerging || stage == tickets.StageDone) && status != tickets.StatusCancelled {
		p.Merged = true
	}
	return p
}

func everStarted(row *legacyWorkflow, kind tickets.WorkflowKind, sessions map[ident.AgentID]string) bool {
	if len(sessions) > 0 || row.DevAgent != "" || row.ResumeAgent != "" {
		return true
	}
	stage := tickets.Stage(row.Stage)
	if kind == tickets.WorkflowEpic {
		return stage != tickets.StageLeadIntake && stage != tickets.StageCancelled
	}
	return stage != tickets.StageDevReady && stage != tickets.StageCancelled
}
