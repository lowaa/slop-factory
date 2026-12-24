package agents

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/briefing"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Errors the review workflow returns.
var (
	ErrWorkflowOff   = errors.New("agents: the team workflow is not enabled (set workflow.enabled)")
	ErrNoWorkflow    = errors.New("agents: the ticket has no workflow record")
	ErrNotYourRole   = errors.New("agents: that review action doesn't belong to your role")
	ErrUnknownAction = errors.New("agents: unknown review action")
)

// reviewCall groups what the three review actions share.
type reviewCall struct {
	ctx       context.Context
	r         *agent
	a         *state.Agent
	t         *tickets.Ticket
	wf        *state.Workflow
	principal ident.Principal
	pr        string
	note      string
}

// Review is the dev/reviewer hand-off: submit for review, approve, or
// request changes. Action is "submit", "approve" or "request-changes".
func (m *Manager) Review(ctx context.Context, p ident.Principal, action, pr, note string) error {
	if !m.cfg().Workflow.Enabled {
		return ErrWorkflowOff
	}
	r, err := m.own(p)
	if err != nil {
		return err
	}
	a, err := m.opts.State.Agents.Get(ctx, p.Agent)
	if err != nil {
		return err
	}
	t, err := m.opts.Tickets.Get(ctx, a.Ticket)
	if err != nil {
		return err
	}
	wf, err := m.opts.State.Workflow.Get(ctx, a.Ticket)
	if errors.Is(err, state.ErrNotFound) {
		return fmt.Errorf("%w: ticket %s (was it filed outside the workflow?)", ErrNoWorkflow, a.Ticket)
	}
	if err != nil {
		return err
	}
	// Submitting an epic leaves the lead in place (parked, not moved), so it
	// doesn't depend on the move checks the role hand-offs need.
	if !(action == "submit" && wf.Kind == "epic" && wf.Role == briefing.RoleLead) {
		if err := m.movable(ctx, r); err != nil {
			return err
		}
	}
	call := &reviewCall{ctx: ctx, r: r, a: a, t: t, wf: wf, principal: p, pr: pr, note: note}
	switch action {
	case "submit":
		return m.reviewSubmit(call)
	case "approve":
		return m.reviewApprove(call)
	case "request-changes":
		return m.reviewRequestChanges(call)
	default:
		return fmt.Errorf("%w: %q", ErrUnknownAction, action)
	}
}

func (m *Manager) reviewSubmit(c *reviewCall) error {
	if c.wf.Kind == "epic" {
		if c.wf.Role != briefing.RoleLead {
			return fmt.Errorf("%w: only the lead submits an epic for review (this agent is %q)", ErrNotYourRole, c.wf.Role)
		}
		c.wf.Stage, c.wf.Role = "in_review", briefing.RoleLead
		if err := m.opts.State.Workflow.Upsert(c.ctx, c.wf); err != nil {
			return err
		}
		m.reviewComment(c.ctx, ident.AgentPrincipal(c.a.ID, c.t.ID), c.a.Ticket, c.note)
		// The lead stays live and parked until a person approves or asks
		// for changes: rescinding the slot would lose its context.
		return m.verbs.declare(c.ctx, c.r, agentfsm.DeclMerge, c.note)
	}
	if c.wf.Role != briefing.RoleDev {
		return fmt.Errorf("%w: only the dev submits a ticket for review (this agent is %q)", ErrNotYourRole, c.wf.Role)
	}
	if c.pr != "" {
		c.wf.PR = c.pr
	}
	c.wf.Stage, c.wf.Role = "in_review", briefing.RoleReview
	c.wf.DevAgent, c.wf.ResumeAgent, c.wf.ReviewAgent = c.a.ID, c.a.ID, ""
	if err := m.opts.State.Workflow.Upsert(c.ctx, c.wf); err != nil {
		return err
	}
	m.reviewComment(c.ctx, ident.AgentPrincipal(c.a.ID, c.t.ID), c.a.Ticket, c.note)
	return m.handoffRole(c.ctx, c.r, c.a, briefing.RoleReview)
}

func (m *Manager) reviewApprove(c *reviewCall) error {
	if c.wf.Role != briefing.RoleReview {
		// The PR may have merged while this reviewer was still running: the
		// merge escalation moves the workflow to merging and clears Role.
		// Accept the reviewer's approval, record its verdict, stop it
		// cleanly and leave the stage in merging for the lead to close.
		if c.wf.Stage == "merging" && (c.a.Pool == state.PoolReview || c.wf.ReviewAgent == c.a.ID) {
			c.wf.ReviewAgent = c.a.ID
			if err := m.opts.State.Workflow.Upsert(c.ctx, c.wf); err != nil {
				return err
			}
			m.reviewComment(c.ctx, c.principal, c.a.Ticket, c.note)
			m.stopKeeping(c.ctx, c.r, "review approved after merge")
			return nil
		}
		return fmt.Errorf("%w: only the reviewer approves (this agent is %q)", ErrNotYourRole, c.wf.Role)
	}
	c.wf.Stage, c.wf.Role, c.wf.ReviewAgent = "approved", "", c.a.ID
	if err := m.opts.State.Workflow.Upsert(c.ctx, c.wf); err != nil {
		return err
	}
	m.reviewComment(c.ctx, c.principal, c.a.Ticket, c.note)
	m.stopKeeping(c.ctx, c.r, "review approved")
	m.wakeLeadForMerge(c.ctx, c.wf, c.t)
	return nil
}

func (m *Manager) reviewRequestChanges(c *reviewCall) error {
	if c.wf.Role != briefing.RoleReview {
		return fmt.Errorf("%w: only the reviewer requests changes (this agent is %q)", ErrNotYourRole, c.wf.Role)
	}
	c.wf.Stage, c.wf.Role, c.wf.ReviewAgent = "changes_requested", briefing.RoleDev, c.a.ID
	if c.wf.ResumeAgent == "" {
		c.wf.ResumeAgent = c.wf.DevAgent
	}
	if err := m.opts.State.Workflow.Upsert(c.ctx, c.wf); err != nil {
		return err
	}
	m.reviewComment(c.ctx, c.principal, c.a.Ticket, c.note)
	return m.handoffRole(c.ctx, c.r, c.a, briefing.RoleDev)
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

func (m *Manager) wakeLeadForMerge(ctx context.Context, wf *state.Workflow, t *tickets.Ticket) {
	epic := wf.EpicID
	if epic == "" {
		epic = t.Parent
	}
	if epic == "" {
		return
	}
	pr := wf.PR
	if pr == "" {
		pr = "(PR url not recorded)"
	}
	msg := fmt.Sprintf("Ticket %s (%s) is approved and ready to merge: %s\n\nAssess the change, merge the PR with `gh pr merge` (or the repo's documented method), then mark ticket %s done.", t.ID, t.Title, pr, t.ID)
	et, err := m.opts.Tickets.Get(ctx, epic)
	if err != nil {
		m.opts.Logger.Info("agents: no epic ticket to wake for merge", "ticket", t.ID, "epic", epic, "err", err)
		return
	}
	ewf, err := m.opts.State.Workflow.Find(ctx, epic)
	if err != nil || ewf == nil {
		m.opts.Logger.Info("agents: no epic workflow to wake for merge", "ticket", t.ID, "epic", epic, "err", err)
		return
	}
	if err := m.notifyOwner(ctx, ident.UserPrincipal(), et, ewf, briefing.RoleLead, msg); err != nil {
		m.opts.Logger.Warn("agents: waking the lead for a merge", "ticket", t.ID, "epic", epic, "err", err)
	}
}

// WorkflowStage returns a ticket's workflow row, or nil when it has none:
// used by the API views.
func (m *Manager) WorkflowStage(ctx context.Context, id ident.TicketID) (*state.Workflow, error) {
	return m.opts.State.Workflow.Find(ctx, id)
}

// NoticeComment delivers a human's ticket comment to its owner — the
// epic's lead or the task's dev, never the reviewer — waking it when parked
// and reviving it when it had ended. A ticket with no owner or agent keeps
// the comment in the ticket for the next agent.
func (m *Manager) NoticeComment(ctx context.Context, from ident.Principal, id ident.TicketID, body string) {
	if !from.IsUser() {
		return
	}
	text := body
	if m.commentAuthorisesMerge(ctx, id, body) {
		if a, err := m.opts.State.Agents.LiveForTicket(ctx, id); err == nil && a != nil {
			if err := m.AuthoriseMerge(ctx, from, string(a.ID)); err != nil {
				m.opts.Logger.Warn("agents: authorising a merge from a ticket comment", "ticket", id, "err", err)
			} else {
				text = MergeGoAhead
			}
		}
	}
	msg := fmt.Sprintf("The user commented on ticket %s:\n\n%s\n\nReply on the ticket with `%s ticket comment %s \"...\"` (do not answer by telling user; that only lands in their inbox).", id, text, m.opts.CLI, id)
	if err := m.notifyTicketOwner(ctx, from, id, msg); err != nil {
		m.opts.Logger.Warn("agents: delivering a user comment to the owner", "ticket", id, "err", err)
	}
}

// commentAuthorisesMerge reports whether the user's comment body on ticket
// id is a merge go-ahead. In the team workflow a bare "merge" is one, as
// the lead's briefing has it. Outside it, it counts only as a tell would
// (IsMergeGoAhead): to an agent waiting on one, so "merge" answering a
// question ("rebase or merge main in?") authorises nothing.
func (m *Manager) commentAuthorisesMerge(ctx context.Context, id ident.TicketID, body string) bool {
	if !SaysMerge(body) {
		return false
	}
	if in, err := m.flow.In(ctx, id); err != nil || in {
		return err == nil
	}
	a, err := m.opts.State.Agents.LiveForTicket(ctx, id)
	return err == nil && a != nil && m.IsMergeGoAhead(ctx, string(a.ID), body)
}

// NoticeChange delivers a human's ticket edit (title/body/status) to its
// owner, waking or reviving it as a comment does.
func (m *Manager) NoticeChange(ctx context.Context, from ident.Principal, id ident.TicketID, what string) {
	if !from.IsUser() || what == "" {
		return
	}
	msg := fmt.Sprintf("The user changed ticket %s: %s", id, what)
	if err := m.notifyTicketOwner(ctx, from, id, msg); err != nil {
		m.opts.Logger.Warn("agents: delivering a user ticket change to the owner", "ticket", id, "err", err)
	}
}

// NoticeExternal tells the ticket's live agent of something that happened
// outside slop-bot (a forge event), waking it if parked. It goes as
// slop-bot's own notice, never as the user's message: so it answers none of
// the agent's questions and authorises nothing, whoever caused it.
// ErrNoLiveAgent when the ticket has no agent to tell.
func (m *Manager) NoticeExternal(ctx context.Context, id ident.TicketID, msg string) error {
	a, err := m.opts.State.Agents.LiveForTicket(ctx, id)
	switch {
	case errors.Is(err, state.ErrNotFound):
		return ErrNoLiveAgent
	case err != nil:
		return err
	}
	// The same thing said twice before the agent reads it is said once: a
	// busy thread mustn't fill its context with repeats.
	pending, err := m.opts.State.Messages.Pending(ctx, state.AgentParty(a.ID))
	if err != nil {
		return err
	}
	for i := range pending {
		if pending[i].Kind == state.KindSystem && pending[i].Body == msg {
			return nil
		}
	}
	if err := m.deliver.notice(ctx, a.ID, msg); err != nil {
		return err
	}
	m.notifyMessage(ctx, a.ID, a.Ticket, "slop-bot", false)
	return nil
}

// sharedIssue is the GitHub issue t is shared as, as a pull request names it;
// "" for none, or one that isn't made yet.
func sharedIssue(t *tickets.Ticket) string {
	if t.Share.Issue == 0 {
		return ""
	}
	return fmt.Sprintf("%s#%d", t.Share.Project, t.Share.Issue)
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

// NoticeShared tells t's live agent of the issue the user shares t as. It is
// slop-bot's own notice: it speaks with nobody's authority and answers no
// ask. An agent started or resumed later hears it from its briefing.
func (m *Manager) NoticeShared(ctx context.Context, t *tickets.Ticket) {
	issue := sharedIssue(t)
	if issue == "" || t.Status.Terminal() {
		return
	}
	a, err := m.opts.State.Agents.LiveForTicket(ctx, t.ID)
	if err != nil || a == nil {
		return
	}
	// One at work hears it now, before it writes its pull request. Any other
	// hears it with its next message: there's nothing to wake it for.
	if !m.enqueueNotice(ctx, a.ID, briefing.IssueLine(issue)) {
		return
	}
	switch a.State {
	case state.StateStarting, state.StateRefining, state.StateWorking:
		m.notifyMessage(ctx, a.ID, t.ID, "slop-bot", false)
	}
}

// Wait is `slop-bot wait`: park the agent between turns waiting for the
// workflow (a lead waiting for child PRs, say) without finishing or asking a
// question. It uses the waiting merge activity state, which is wakeable by a
// message and parkable while a slot is needed.
func (m *Manager) Wait(ctx context.Context, p ident.Principal, note string) error {
	r, err := m.own(p)
	if err != nil {
		return err
	}
	if note != "" {
		if err := m.opts.State.Agents.SetProgressNote(ctx, r.id, note); err != nil {
			return err
		}
	}
	return m.verbs.declare(ctx, r, agentfsm.DeclMerge, note)
}
