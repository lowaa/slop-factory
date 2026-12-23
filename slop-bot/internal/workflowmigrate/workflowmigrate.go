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

	"github.com/lowaa/slop-factory/slop-bot/internal/githubhook"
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
	Stage       string `bun:"stage"`
	Kind        string `bun:"kind"`
	Role        string `bun:"role"`
	CreatedAt   int64  `bun:"created_at"`
	UpdatedAt   int64  `bun:"updated_at"`
	EpicID      string `bun:"epic_id"`
	Parent      string `bun:"parent"`
	PR          string `bun:"pr"`
	DevAgent    string `bun:"dev_agent"`
	ResumeAgent string `bun:"resume_agent"`
	ReviewAgent string `bun:"review_agent"`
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
// Every row is converted and checked before the first write, so a bad row
// fails the run with all bad rows reported and nothing changed.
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
	pending, bad := m.prepareAll(ctx, src.rows)
	if len(bad) > 0 {
		return report, fmt.Errorf("workflowmigrate: %w", errors.Join(bad...))
	}
	if err := m.writeAll(ctx, pending); err != nil {
		return report, err
	}
	return report, nil
}

type pendingImport struct {
	w          *tickets.Workflow
	correction *Correction
}

func (m *migrator) prepareAll(ctx context.Context, rows []legacyWorkflow) ([]pendingImport, []error) {
	var pending []pendingImport
	var bad []error
	for i := range rows {
		p, err := m.prepareRow(ctx, &rows[i])
		if err != nil {
			bad = append(bad, fmt.Errorf("ticket %s: %w", rows[i].TicketID, err))
			continue
		}
		if p != nil {
			pending = append(pending, *p)
		}
	}
	return pending, bad
}

func (m *migrator) prepareRow(ctx context.Context, row *legacyWorkflow) (*pendingImport, error) {
	ticket := ident.TicketID(row.TicketID)
	if _, err := m.target.GetWorkflow(ctx, ticket); err == nil {
		m.report.Existing++
		return nil, nil
	} else if !errors.Is(err, tickets.ErrNotFound) {
		return nil, fmt.Errorf("reading workflow: %w", err)
	}
	tk, err := m.target.Get(ctx, ticket)
	if err != nil {
		if errors.Is(err, tickets.ErrNotFound) {
			m.report.Missing = append(m.report.Missing, ticket)
			return nil, nil
		}
		return nil, fmt.Errorf("reading ticket: %w", err)
	}
	w, correction, err := m.convert(row, tk.Status)
	if err != nil {
		return nil, err
	}
	if err := tickets.CheckWorkflow(w); err != nil {
		return nil, err
	}
	return &pendingImport{w: w, correction: correction}, nil
}

func (m *migrator) writeAll(ctx context.Context, pending []pendingImport) error {
	for _, p := range pending {
		if _, err := m.target.ImportWorkflow(ctx, m.by, p.w); err != nil {
			if errors.Is(err, tickets.ErrNotFound) {
				m.report.Missing = append(m.report.Missing, p.w.Ticket)
				continue
			}
			return fmt.Errorf("workflowmigrate: importing workflow for ticket %s: %w", p.w.Ticket, err)
		}
		m.report.Imported++
		if p.correction != nil {
			m.report.Corrections = append(m.report.Corrections, *p.correction)
		}
	}
	return nil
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
		applyPRFacts(row, kind, oldStage, m.src.reviews[ticket], &c)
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
		if kind == tickets.WorkflowEpic && oldStage == tickets.StageMerging {
			return tickets.StageInReview, "epic merging returns to in_review"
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
// missing PR is left unknown rather than treated as "no PR". A stored review's
// own state decides merged/closed; the old stage is only evidence where there
// is no review, so a ticket that is done via its status does not make an open
// PR look merged.
func applyPRFacts(row *legacyWorkflow, kind tickets.WorkflowKind, oldStage tickets.Stage, reviews []legacyReview, c *tickets.WorkflowCtx) {
	if kind != tickets.WorkflowTask {
		return
	}
	c.PRs = buildPullRequests(row.PR, oldStage, reviews)
	c.Approved = nil
	c.MergedWithoutReview = false
}

type pullCandidate struct {
	id     string
	review *legacyReview
}

func buildPullRequests(pr string, oldStage tickets.Stage, reviews []legacyReview) []tickets.PullRequest {
	candidates := buildCandidates(pr, reviews)
	out := make([]tickets.PullRequest, 0, len(candidates))
	for _, cand := range candidates {
		out = append(out, pullRequestFact(cand, oldStage))
	}
	return out
}

func buildCandidates(pr string, reviews []legacyReview) []pullCandidate {
	var out []pullCandidate
	index := map[string]int{}
	add := func(raw string, rev *legacyReview) {
		if raw == "" {
			return
		}
		key, ok := githubhook.PullKey(raw)
		if !ok {
			key = "raw:" + raw
		}
		if i, found := index[key]; found {
			if rev != nil {
				out[i].review = rev
				out[i].id = rev.URL
			}
			return
		}
		id := raw
		if rev != nil {
			id = rev.URL
		}
		index[key] = len(out)
		out = append(out, pullCandidate{id: id, review: rev})
	}
	add(pr, nil)
	for i := range reviews {
		r := &reviews[i]
		add(r.URL, r)
	}
	return out
}

func pullRequestFact(cand pullCandidate, oldStage tickets.Stage) tickets.PullRequest {
	p := tickets.PullRequest{ID: cand.id}
	if cand.review != nil {
		switch cand.review.State {
		case "merged":
			p.Merged = true
		case "closed":
			p.Closed = true
		}
		return p
	}
	if oldStage == tickets.StageMerging || oldStage == tickets.StageDone {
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
