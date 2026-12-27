package agents

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/teamflow"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

var (
	// ErrWorkflowOff is returned when the team workflow is off for a ticket
	// that has no workflow row.
	ErrWorkflowOff = errors.New("the team workflow is not enabled")
	// ErrNoWorkflow is returned when a ticket has no workflow row.
	ErrNoWorkflow = errors.New("agents: the ticket has no workflow record")
	// ErrUnknownAction is an unknown review action.
	ErrUnknownAction = errors.New("agents: unknown review action")
	// ErrNotInReview is a review action on a ticket not in review.
	ErrNotInReview = errors.New("agents: the ticket isn't in review")
	// ErrNotYourRole is a review action by an agent that doesn't hold it.
	ErrNotYourRole = errors.New("agents: your agent doesn't hold that workflow role")
)

// Review is the dev/reviewer hand-off: submit for review, approve, or
// request changes. Action is "submit", "approve" or "request-changes".
func (m *Manager) Review(ctx context.Context, p ident.Principal, action, pr, note string) error {
	// An agent's review can come while its own start is still settling: it
	// is sent its kick-off before the start's last steps. It waits for them
	// rather than be refused as still starting; one whose start fails is
	// then refused as not running.
	if !p.IsUser() && p.Valid() {
		if err := m.awaitStart(ctx, p.Ticket); err != nil {
			return err
		}
	}
	r, a, t, wf, err := m.reviewTarget(ctx, p)
	if err != nil {
		return err
	}
	if action != "submit" && action != "approve" && action != "request-changes" {
		return fmt.Errorf("%w: %q", ErrUnknownAction, action)
	}
	if !(action == "submit" && wf.Ctx.Kind == tickets.WorkflowEpic) {
		if err := m.movable(ctx, r); err != nil {
			return err
		}
	}
	if err := checkReviewRole(wf, a.ID, action); err != nil {
		return err
	}
	switch action {
	case "submit":
		return m.reviewSubmit(ctx, p, a, t, wf, pr, note)
	case "approve":
		return m.reviewApprove(ctx, p, a, t, wf, note)
	default:
		return m.reviewRequestChanges(ctx, p, a, t, wf, note)
	}
}

func (m *Manager) reviewTarget(ctx context.Context, p ident.Principal) (*agent, *state.Agent, *tickets.Ticket, *tickets.Workflow, error) {
	r, err := m.own(p)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	a, err := m.opts.State.Agents.Get(ctx, p.Agent)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	t, err := m.opts.Tickets.Get(ctx, a.Ticket)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if m.flow == nil {
		return nil, nil, nil, nil, ErrWorkflowOff
	}
	wf, err := m.flow.Of(ctx, a.Ticket)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if wf == nil {
		if !m.cfg().WorkflowDefaultsOn() {
			return nil, nil, nil, nil, ErrWorkflowOff
		}
		return nil, nil, nil, nil, fmt.Errorf("%w: ticket %s (was it filed outside the workflow?)", ErrNoWorkflow, a.Ticket)
	}
	return r, a, t, wf, nil
}

func (m *Manager) reviewApprove(ctx context.Context, p ident.Principal, a *state.Agent, t *tickets.Ticket, wf *tickets.Workflow, note string) error {
	base := tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorAgent, Agent: a.ID}}
	reviewed := reviewedHeads(wf)
	if m.opts.State != nil && m.opts.State.ReviewBases != nil {
		basis, ok, err := m.opts.State.ReviewBases.Get(ctx, a.Ticket, a.ID)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("%w: the commits the reviewer was given were not saved", tickets.ErrVersionChanged)
		}
		reviewed = basis
	}
	ev := tickets.WorkflowApprove{WorkflowEventBase: base, Reviewed: reviewed}
	var msg *tickets.NewWorkflowMessage
	if wf.Ctx.Kind == tickets.WorkflowTask && wf.Ctx.Lead != "" {
		msg = &tickets.NewWorkflowMessage{Kind: tickets.WorkflowMessageKindHandover, Body: wakeMergeBody(t, wf)}
	}
	if _, err := m.flow.Change(ctx, p, a.Ticket, &tickets.WorkflowChange{Event: ev, Message: msg}); err != nil {
		return err
	}
	if msg == nil {
		if r, ok := m.agentOf(a.ID); ok {
			m.stopKeeping(ctx, r, "the reviewer approved the ticket")
		}
	}
	m.reviewComment(ctx, p, a.Ticket, note)
	if cur, err := m.flow.Of(ctx, a.Ticket); err == nil {
		m.closeNoPRTaskIfNoLead(ctx, a.Ticket, cur)
	}
	return nil
}

func (m *Manager) reviewRequestChanges(ctx context.Context, p ident.Principal, a *state.Agent, t *tickets.Ticket, wf *tickets.Workflow, note string) error {
	base := tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorAgent, Agent: a.ID}}
	ev := tickets.WorkflowRequestChanges{WorkflowEventBase: base, Reason: note}
	msg := &tickets.NewWorkflowMessage{
		Kind: tickets.WorkflowMessageKindHandover,
		Body: fmt.Sprintf("The reviewer requested changes on ticket %s (%s).%s\n\nAddress the feedback and resubmit with `slop-bot review submit \"...\"`.", t.ID, t.Title, noteSuffix(note)),
	}
	if _, err := m.flow.Change(ctx, p, a.Ticket, &tickets.WorkflowChange{Event: ev, Message: msg}); err != nil {
		return err
	}
	m.reviewComment(ctx, p, a.Ticket, note)
	return nil
}

func reviewedHeads(wf *tickets.Workflow) map[string]string {
	out := map[string]string{}
	for _, pr := range wf.Ctx.PRs {
		if pr.Closed {
			continue
		}
		head := pr.Head
		if pr.Merged && pr.MergedHead != "" {
			head = pr.MergedHead
		}
		if head != "" {
			out[pr.ID] = head
		}
	}
	return out
}

// checkReviewRole gives the caller a clear refusal before the chart's own
// (authoritative) check. The chart still decides the transition.
func checkReviewRole(wf *tickets.Workflow, agent ident.AgentID, action string) error {
	switch action {
	case "submit":
		return checkSubmitRole(wf, agent)
	case "approve":
		if !inReviewStage(wf.Stage) {
			return ErrNotInReview
		}
		if wf.Ctx.Reviewer == "" || wf.Ctx.Reviewer != agent {
			return ErrNotYourRole
		}
	case "request-changes":
		return checkChangesRole(wf, agent)
	}
	return nil
}

func inReviewStage(stage tickets.Stage) bool {
	return stage == tickets.StageInReview || stage == tickets.StageReviewing
}

func checkSubmitRole(wf *tickets.Workflow, agent ident.AgentID) error {
	owner := teamflow.Owner(wf, teamflow.RoleDev)
	if wf.Ctx.Kind == tickets.WorkflowEpic {
		owner = teamflow.Owner(wf, teamflow.RoleLead)
	}
	if owner != "" && owner != agent {
		return ErrNotYourRole
	}
	switch wf.Stage {
	case tickets.StageChangesRequested, tickets.StageDevReady, tickets.StageDevWorking,
		tickets.StageLeadIntake, tickets.StageLeadWorking, tickets.StageInReview, tickets.StageReviewing:
		return nil
	default:
		return ErrNotInReview
	}
}

func checkChangesRole(wf *tickets.Workflow, agent ident.AgentID) error {
	if inReviewStage(wf.Stage) {
		if wf.Ctx.Reviewer == "" || wf.Ctx.Reviewer != agent {
			return ErrNotYourRole
		}
		return nil
	}
	if wf.Stage == tickets.StageApproved && wf.Ctx.Lead == agent {
		return nil
	}
	return ErrNotInReview
}

// reviewSubmit carries the review command's already-assembled context.
//
//revive:disable-next-line:argument-limit review commands bind the ticket, agent and principal together.
func (m *Manager) reviewSubmit(ctx context.Context, p ident.Principal, a *state.Agent, t *tickets.Ticket, wf *tickets.Workflow, pr, note string) error {
	if wf.Stage == tickets.StageChangesRequested {
		base := tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorAgent, Agent: a.ID}}
		if _, err := m.flow.Change(ctx, p, t.ID, &tickets.WorkflowChange{
			Event: tickets.WorkflowStartWork{WorkflowEventBase: base},
		}); err != nil {
			return err
		}
		if cur, err := m.flow.Of(ctx, t.ID); err == nil && cur != nil {
			wf = cur
		}
	}
	base := tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorAgent, Agent: a.ID}}
	if wf.Ctx.Kind == tickets.WorkflowEpic {
		return m.reviewSubmitEpic(ctx, p, t, note, base)
	}
	prs, reported, commits, err := m.submitPRs(ctx, a, wf, pr)
	if err != nil {
		return err
	}
	if err := m.verifyParentIssue(ctx, t, wf, prs); err != nil {
		return err
	}
	noPR := ""
	if len(prs) == 0 {
		noPR = note
	}
	ev := tickets.WorkflowSubmit{WorkflowEventBase: base, PRs: prs, NoPRReason: noPR, ReportedPR: reported, CommitsOnBranch: commits}
	msg := &tickets.NewWorkflowMessage{Kind: tickets.WorkflowMessageKindHandover, Body: fmt.Sprintf("Review ticket %s: %q.%s", t.ID, t.Title, noteSuffix(note))}
	if _, err := m.flow.Change(ctx, p, t.ID, &tickets.WorkflowChange{Event: ev, Message: msg}); err != nil {
		return err
	}
	m.reviewComment(ctx, p, t.ID, note)
	return nil
}

func (m *Manager) reviewSubmitEpic(ctx context.Context, p ident.Principal, t *tickets.Ticket, note string, base tickets.WorkflowEventBase) error {
	ev := tickets.WorkflowSubmit{WorkflowEventBase: base}
	if _, err := m.flow.Change(ctx, p, t.ID, &tickets.WorkflowChange{Event: ev}); err != nil {
		return err
	}
	m.reviewComment(ctx, p, t.ID, note)
	if r, ok := m.agentOf(base.Who.Agent); ok {
		return m.declare(ctx, r, agentfsm.DeclMerge, note)
	}
	return nil
}

// submitPRs gathers the PRs (with their heads) the dev is submitting, and
// whether a PR was reported for the ticket and the branch has commits. The
// chart refuses a no-PR submit when either is true, so slop-bot must not
// pretend "no PR" to get past it.
func (m *Manager) submitPRs(ctx context.Context, a *state.Agent, wf *tickets.Workflow, pr string) ([]tickets.PullRequest, bool, bool, error) {
	// Only links shown to be the ticket's: one from before there was
	// evidence may be another slop-bot's ticket's PR.
	heads := slices.DeleteFunc(m.refreshReviews(ctx, a.Ticket), func(r state.Review) bool { return !r.Verified })
	reported := pr != "" || len(heads) > 0
	open := openReviewHeads(heads)
	repos := reviewRepos(heads)
	if pr != "" {
		url, head, repo, err := m.resolvePR(ctx, a, pr, heads)
		if err != nil {
			return nil, reported, false, err
		}
		open[url] = head
		if repo != "" {
			repos[url] = repo
		}
	}
	unproven, err := m.opts.State.Reviews.Unproven(ctx, a.Ticket)
	if err != nil {
		return nil, reported, false, err
	}
	addWorkflowPRs(open, wf, unproven)
	ids := sortedPRIDs(open)
	prs := make([]tickets.PullRequest, 0, len(ids))
	for _, id := range ids {
		head, err := m.headForPR(ctx, a, repos[id], id, open[id])
		if err != nil {
			return nil, reported, false, err
		}
		prs = append(prs, tickets.PullRequest{ID: id, Head: head})
	}
	commits, err := m.commitsOnBranch(ctx, a, len(prs) == 0)
	if err != nil {
		return nil, reported, false, err
	}
	return prs, reported, commits, nil
}

func openReviewHeads(heads []state.Review) map[string]string {
	open := map[string]string{}
	for _, rv := range heads {
		if rv.State == "open" && rv.URL != "" {
			open[rv.URL] = rv.Head
		}
	}
	return open
}

func reviewRepos(heads []state.Review) map[string]string {
	repos := map[string]string{}
	for _, rv := range heads {
		if rv.URL != "" && rv.Repo != "" {
			repos[rv.URL] = rv.Repo
		}
	}
	return repos
}

// addWorkflowPRs adds the PRs wf names, but for the ticket's unproven links
// (state.Reviews.Unproven), which a slop-bot from before reported to it.
func addWorkflowPRs(open map[string]string, wf *tickets.Workflow, unproven map[string]bool) {
	for _, p := range wf.Ctx.PRs {
		if p.ID == "" || unproven[p.ID] {
			continue
		}
		if _, ok := open[p.ID]; !ok {
			open[p.ID] = p.Head
		}
	}
}

func sortedPRIDs(open map[string]string) []string {
	ids := make([]string, 0, len(open))
	for id := range open {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func (m *Manager) refreshReviews(ctx context.Context, id ident.TicketID) []state.Review {
	if m.opts.Reviews == nil {
		return nil
	}
	return m.opts.Reviews.Refresh(ctx, id)
}

func (m *Manager) resolvePR(ctx context.Context, a *state.Agent, pr string, heads []state.Review) (string, string, string, error) {
	url, head, repo := pr, "", ""
	if m.opts.Reviews != nil {
		rv, err := m.opts.Reviews.Check(ctx, a.Ticket, pr)
		if err != nil {
			return "", "", "", err
		}
		if rv != nil {
			if rv.URL != "" {
				url = rv.URL
			}
			head, repo = rv.Head, rv.Repo
		}
	}
	for _, rv := range heads {
		if rv.URL == url || rv.URL == pr {
			if rv.Head != "" {
				head = rv.Head
			}
			url = rv.URL
			if rv.Repo != "" {
				repo = rv.Repo
			}
		}
	}
	return url, head, repo, nil
}

func (m *Manager) headForPR(ctx context.Context, a *state.Agent, repo, url, head string) (string, error) {
	if head != "" {
		return head, nil
	}
	if m.opts.Worktrees != nil && repo != "" {
		for _, wt := range m.worktreesOf(a) {
			if wt.Repo != repo {
				continue
			}
			desc, err := m.opts.Worktrees.Describe(ctx, wt)
			if err != nil {
				return "", err
			}
			if desc != nil && desc.Head != "" {
				return desc.Head, nil
			}
		}
	}
	// No forge or worktree head to read, or no worktree for the PR's repo:
	// the URL itself is the identifier the person is shown and approves.
	return url, nil
}

// commitsOnBranch reports whether a's worktrees have commits their default
// branch lacks. With mustKnow, one whose default branch can't be read is an
// error: only a submit with no PR rests on there being no commits.
func (m *Manager) commitsOnBranch(ctx context.Context, a *state.Agent, mustKnow bool) (bool, error) {
	if m.opts.Worktrees == nil {
		return false, nil
	}
	for _, wt := range m.worktreesOf(a) {
		desc, err := m.opts.Worktrees.Describe(ctx, wt)
		if err != nil {
			return false, err
		}
		if desc != nil && (desc.AheadCount > 0 || len(desc.Ahead) > 0) {
			return true, nil
		}
		if desc != nil && desc.BaseErr != nil && mustKnow {
			return false, fmt.Errorf("can't tell whether the branch in %s has commits, so whether it needs a pull request: %w", wt.Repo, desc.BaseErr)
		}
	}
	return false, nil
}

func (m *Manager) reviewComment(ctx context.Context, p ident.Principal, id ident.TicketID, note string) {
	if note == "" {
		return
	}
	if _, err := m.opts.Tickets.Comment(ctx, p, id, note); err != nil {
		m.opts.Logger.Warn("agents: recording a review note on the ticket", "ticket", id, "err", err)
	}
}

// handoffRole stops the current agent keeping its worktrees and marks it
// moved so the scheduler starts the next role on the same ticket. The
// workflow row already names the next role.
func (m *Manager) handoffRole(ctx context.Context, r *agent, a *state.Agent, role string) error {
	if a.MovedTo.Harness != "" {
		return fmt.Errorf("%w: ticket %s is already moving", ErrNotMovable, a.Ticket)
	}
	dest := state.MoveTarget{Harness: a.Harness, Model: a.Model, Effort: a.Effort, Turning: r.status.Load().Turning}
	if err := m.opts.State.Agents.SetMovedTo(ctx, a.ID, dest); err != nil {
		return notMovableIfEnded(a.ID, err)
	}
	m.stopKeeping(ctx, r, "handing ticket to "+role)
	return nil
}

// stopKeeping ends r with its worktrees kept. With a move target set the
// scheduler starts a successor; without one it simply stops (approval).
func (m *Manager) stopKeeping(ctx context.Context, r *agent, reason string) {
	r.post(agentfsm.End{When: r.now(), Reason: reason, Keep: true, Grace: m.cfg().Agents.MoveGrace.D()})
	go func() {
		select {
		case <-r.actor.Done():
			m.Kick()
		case <-m.base.Done():
		}
	}()
}

// parentForBriefing is parentIssue for workspace: a failed read logs and
// comes back as unreadable, so the briefing keeps what the agent was told.
func (m *Manager) parentForBriefing(ctx context.Context, t *tickets.Ticket) (string, bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	issue, err := m.parentIssue(ctx, t)
	if err != nil {
		m.opts.Logger.Warn("agents: reading a ticket's parent for its briefing", "ticket", t.ID, "parent", t.Parent, "err", err)
		return "", true
	}
	return issue, false
}

// parentIssue is the GitHub issue t's parent is shared as, as a child's pull
// request names it; "" when t has no parent, its parent isn't shared as an
// issue, or the parent's project isn't one of t's own repos. An error means
// that couldn't be read, which is not the same as there being none.
func (m *Manager) parentIssue(ctx context.Context, t *tickets.Ticket) (string, error) {
	if t.Parent == "" || m.opts.Tickets == nil {
		return "", nil
	}
	parent, err := m.opts.Tickets.Get(ctx, t.Parent)
	if err != nil {
		if errors.Is(err, tickets.ErrNotFound) {
			return "", nil
		}
		return "", fmt.Errorf("reading parent %s: %w", t.Parent, err)
	}
	if parent == nil || parent.Share.Issue == 0 {
		return "", nil
	}
	match, err := m.parentInChildRepos(ctx, t, parent.Share.Project)
	if err != nil {
		return "", err
	}
	if !match {
		return "", nil
	}
	return sharedIssue(parent), nil
}

// parentInChildRepos reports whether project is one of t's own repos, so a
// private parent repo's name never leaks into a child ticket's pull request.
func (m *Manager) parentInChildRepos(ctx context.Context, t *tickets.Ticket, project string) (bool, error) {
	cfg := m.cfg()
	var errs []error
	for i := range cfg.Repos {
		r := &cfg.Repos[i]
		if len(t.Repos) > 0 && !slices.Contains(t.Repos, r.Name) {
			continue
		}
		p, err := m.repoProject(ctx, r)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if strings.EqualFold(p, project) {
			return true, nil
		}
	}
	return false, errors.Join(errs...)
}

// repoProject is r's project, as owner/repo in lowercase.
func (m *Manager) repoProject(ctx context.Context, r *config.Repo) (string, error) {
	if m.opts.Projects != nil {
		p, err := m.opts.Projects.Of(ctx, r)
		if err != nil {
			return "", err
		}
		return strings.ToLower(p), nil
	}
	if r.Project == "" {
		return "", fmt.Errorf("%s has no project", r.Name)
	}
	return strings.ToLower(r.Project), nil
}
