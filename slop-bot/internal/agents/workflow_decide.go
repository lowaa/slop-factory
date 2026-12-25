package agents

import (
	"context"
	"errors"
	"fmt"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/briefing"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/teamflow"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Decide is the person's review decision on a workflow ticket: approve or
// request-changes. reviewed is the commit map the person was shown; an
// approval names exactly those heads and the chart refuses it if a PR head
// has moved since.
func (m *Manager) Decide(ctx context.Context, p ident.Principal, id ident.TicketID, action, comment string, reviewed map[string]string) error {
	if !p.IsUser() {
		return ErrUserOnly
	}
	wf, t, err := m.decideTarget(ctx, id)
	if err != nil {
		return err
	}
	if err := checkDecideAction(wf, id, action, comment); err != nil {
		return err
	}
	ev := decideEvent(action, comment, reviewed)
	msg := decideMessage(action, comment, t, wf)
	if _, err := m.flow.Change(ctx, p, id, &tickets.WorkflowChange{Event: ev, Message: msg}); err != nil {
		return err
	}
	m.afterUserDecision(ctx, id, action, wf)
	m.recordDecisionComment(ctx, p, id, comment)
	return nil
}

func (m *Manager) decideTarget(ctx context.Context, id ident.TicketID) (*tickets.Workflow, *tickets.Ticket, error) {
	if m.flow == nil {
		return nil, nil, ErrWorkflowOff
	}
	wf, err := m.flow.Of(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	if wf == nil {
		if !m.cfg().WorkflowDefaultsOn() {
			return nil, nil, ErrWorkflowOff
		}
		if _, gErr := m.opts.Tickets.Get(ctx, id); gErr != nil {
			return nil, nil, gErr
		}
		return nil, nil, fmt.Errorf("%w: ticket %s", ErrNoWorkflow, id)
	}
	t, err := m.opts.Tickets.Get(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	return wf, t, nil
}

func checkDecideAction(wf *tickets.Workflow, id ident.TicketID, action, comment string) error {
	switch action {
	case "approve":
		if !inReviewStage(wf.Stage) {
			return fmt.Errorf("%w: ticket %s is %s", ErrNotInReview, id, wf.Stage)
		}
	case "request-changes":
		if !inReviewStage(wf.Stage) && !(wf.Stage == tickets.StageApproved && comment != "") {
			return fmt.Errorf("%w: ticket %s is %s", ErrNotInReview, id, wf.Stage)
		}
	default:
		return fmt.Errorf("%w: %q", ErrUnknownAction, action)
	}
	return nil
}

func decideEvent(action, comment string, reviewed map[string]string) tickets.WorkflowEvent {
	base := tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}}
	if action == "approve" {
		if reviewed == nil {
			reviewed = map[string]string{}
		}
		return tickets.WorkflowApprove{WorkflowEventBase: base, Reviewed: reviewed}
	}
	return tickets.WorkflowRequestChanges{WorkflowEventBase: base, Reason: comment}
}

func (m *Manager) afterUserDecision(ctx context.Context, id ident.TicketID, action string, wf *tickets.Workflow) {
	if action != "approve" || wf.Ctx.Kind != tickets.WorkflowTask || wf.Ctx.Lead != "" {
		return
	}
	if err := m.stopTaskLive(ctx, id); err != nil {
		m.opts.Logger.Warn("agents: stopping the reviewer after approval", "ticket", id, "err", err)
	}
	if cur, err := m.flow.Of(ctx, id); err == nil {
		m.closeNoPRTaskIfNoLead(ctx, id, cur)
	}
}

func decideMessage(action, comment string, t *tickets.Ticket, wf *tickets.Workflow) *tickets.NewWorkflowMessage {
	if t == nil || wf == nil {
		return nil
	}
	epic := wf.Ctx.Kind == tickets.WorkflowEpic
	switch action {
	case "approve":
		if epic {
			if wf.Ctx.Lead == "" {
				return nil
			}
			return &tickets.NewWorkflowMessage{Kind: tickets.WorkflowMessageKindHandover, Body: fmt.Sprintf("The user approved epic %s (%s). Close it done when the work is delivered.", t.ID, t.Title)}
		}
		if wf.Ctx.Lead == "" {
			return nil
		}
		return &tickets.NewWorkflowMessage{Kind: tickets.WorkflowMessageKindHandover, Body: wakeMergeBody(t, wf)}
	case "request-changes":
		if epic {
			if wf.Ctx.Lead == "" {
				return nil
			}
			return &tickets.NewWorkflowMessage{Kind: tickets.WorkflowMessageKindHandover, Body: fmt.Sprintf("The user requested changes on epic %s (%s).%s\n\nAct on the feedback and resubmit the epic for human review with `slop-bot review submit \"...\"`.", t.ID, t.Title, noteSuffix(comment))}
		}
		return &tickets.NewWorkflowMessage{Kind: tickets.WorkflowMessageKindHandover, Body: fmt.Sprintf("The user requested changes on ticket %s (%s).%s\n\nAddress the feedback and resubmit with `slop-bot review submit \"...\"`.", t.ID, t.Title, noteSuffix(comment))}
	}
	return nil
}

func (m *Manager) recordDecisionComment(ctx context.Context, p ident.Principal, id ident.TicketID, comment string) {
	if comment == "" {
		return
	}
	if _, err := m.opts.Tickets.Comment(ctx, p, id, comment); err != nil {
		m.opts.Logger.Warn("agents: recording a review decision note", "ticket", id, "err", err)
	}
}

func noteSuffix(comment string) string {
	if comment == "" {
		return ""
	}
	return "\n\n" + comment
}

// closeNoPRTaskIfNoLead closes an approved task with no PR when the ticket
// has no lead to do it. The chart's system close decides whether it may.
func (m *Manager) closeNoPRTaskIfNoLead(ctx context.Context, id ident.TicketID, wf *tickets.Workflow) {
	if m.flow == nil || wf == nil || wf.Stage != tickets.StageApproved {
		return
	}
	if wf.Ctx.Kind != tickets.WorkflowTask || wf.Ctx.Lead != "" || !wf.Ctx.NoPR || len(wf.Ctx.PRs) > 0 {
		return
	}
	if _, err := m.flow.Change(ctx, ident.UserPrincipal(), id, &tickets.WorkflowChange{
		Event: tickets.WorkflowMarkDone{
			WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorSystem}},
			Reason:            "approved with no pull request",
		},
	}); err != nil {
		m.opts.Logger.Warn("agents: closing an approved no-PR task with no lead", "ticket", id, "err", err)
	}
}

// notifyTicketOwner delivers msg to the role that owns the ticket now — the
// epic's lead, or a task's dev or reviewer while it is in their stage — waking
// or reviving it. A finished workflow ticket is
// reopened through the chart first (only a person may reopen one). A ticket
// outside the workflow falls back to its live agent.
type ticketNoticeReq struct {
	from    ident.Principal
	id      ident.TicketID
	msg     string
	reopen  bool
	answers bool
}

func (m *Manager) notifyTicketOwner(ctx context.Context, n ticketNoticeReq) error {
	if m.flow == nil {
		return m.notifyLiveTicket(ctx, n.from, n.id, n.msg, n.answers)
	}
	wf, err := m.flow.Of(ctx, n.id)
	if err != nil {
		return err
	}
	if wf == nil {
		return m.notifyLiveTicket(ctx, n.from, n.id, n.msg, n.answers)
	}
	if n.from.IsUser() && (wf.Stage == tickets.StageDone || wf.Stage == tickets.StageCancelled) {
		if !n.reopen {
			return nil
		}
		reopen := func() error {
			reopened, rErr := m.flow.Change(ctx, n.from, n.id, &tickets.WorkflowChange{
				Event: tickets.WorkflowReopen{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}}},
			})
			if rErr != nil {
				return rErr
			}
			wf = reopened.Workflow
			return nil
		}
		if latest := m.localEndedAgent(ctx, n.id); latest != nil {
			return m.reopenWithMessage(ctx, n.from, latest, n.msg, reopen)
		}
		if err := reopen(); err != nil {
			return err
		}
	}
	t, err := m.opts.Tickets.Get(ctx, n.id)
	if err != nil {
		return err
	}
	role := teamflow.RoleFor(wf)
	if role == "" {
		role = ownerRole(wf)
	}
	return m.notifyOwner(ctx, ownerNote{
		from: n.from, ticket: t, wf: wf, role: role, msg: n.msg, answers: n.answers,
	})
}

func (m *Manager) notifyLiveTicket(ctx context.Context, from ident.Principal, id ident.TicketID, msg string, answers bool) error {
	a, err := m.opts.State.Agents.LiveForTicket(ctx, id)
	if errors.Is(err, state.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return m.deliverLive(ctx, from, a.ID, msg, false, answers)
}

// NoticeComment delivers a human's ticket comment to the role that owns the
// ticket now — the epic's lead, a task's dev, or a reviewer while it is in
// review — waking it when parked and reviving it when it had ended. A ticket
// with no owner or agent keeps the comment in the ticket for the next agent.
func (m *Manager) NoticeComment(ctx context.Context, from ident.Principal, id ident.TicketID, body string) {
	if !from.IsUser() {
		return
	}
	text := body
	if m.commentAuthorisesMerge(ctx, id, body) {
		if a, err := m.opts.State.Agents.LiveForTicket(ctx, id); err == nil && a != nil {
			if prs, err := m.AuthoriseMerge(ctx, from, string(a.ID)); err != nil {
				m.opts.Logger.Warn("agents: authorising a merge from a ticket comment", "ticket", id, "err", err)
			} else {
				text = MergeGoAhead(prs)
			}
		}
	}
	msg := fmt.Sprintf("The user commented on ticket %s:\n\n%s\n\nReply on the ticket with `%s ticket comment %s \"...\"` (do not answer by telling user; that only lands in their inbox).", id, text, m.opts.CLI, id)
	if m.commentOpensAbandonedReview(ctx, from, id, msg) {
		return
	}
	if err := m.notifyTicketOwner(ctx, ticketNoticeReq{from: from, id: id, msg: msg, reopen: true, answers: true}); err != nil {
		m.opts.Logger.Warn("agents: delivering a user comment to the owner", "ticket", id, "err", err)
	}
}

// commentOpensAbandonedReview handles a person's comment on an abandoned
// review.
func (m *Manager) commentOpensAbandonedReview(ctx context.Context, from ident.Principal, id ident.TicketID, msg string) bool {
	if !m.isAbandonedReview(ctx, from, id) {
		return false
	}
	reopen := func() error { return m.reopenAbandonedReview(ctx, from, id) }
	var err error
	// The ended reviewer is local on the host that ran it; another host
	// sharing the ticket still opens the round, just with no one to arm.
	if latest := m.localEndedAgent(ctx, id); latest != nil {
		err = m.reopenWithMessage(ctx, from, latest, msg, reopen)
	} else if err = reopen(); err == nil {
		m.Kick()
	}
	if err != nil {
		m.opts.Logger.Warn("agents: opening another review round from a comment", "ticket", id, "err", err)
	}
	return true
}

// reopenWithMessage makes latest's ticket, whose last agent it was, workable
// again with reopen, for a successor that starts with msg. msg is queued
// first: the scheduler may start the successor as soon as the ticket is
// open, and takes over what is queued by then. If it can't be queued the
// ticket stays as it was, so that saying it again tries again: a successor
// started without msg might never hear of it.
func (m *Manager) reopenWithMessage(ctx context.Context, from ident.Principal, latest *state.Agent, msg string, reopen func() error) error {
	if err := m.enqueuePendingTell(ctx, from, latest.ID, msg); err != nil {
		return fmt.Errorf("agents: queueing a message before reopening ticket %s: %w", latest.Ticket, err)
	}
	if err := reopen(); err != nil {
		return err
	}
	if m.afterReopen != nil {
		m.afterReopen()
	}
	m.armLatest(ctx, latest)
	return nil
}

func (m *Manager) isAbandonedReview(ctx context.Context, from ident.Principal, id ident.TicketID) bool {
	if m.flow == nil || !from.IsUser() {
		return false
	}
	wf, err := m.flow.Of(ctx, id)
	return err == nil && wf != nil && reviewWorkflow(wf) && wf.Ctx.ReviewAbandoned
}

// localEndedAgent is the last agent this host ran on ticket id, if it has
// ended; nil otherwise.
func (m *Manager) localEndedAgent(ctx context.Context, id ident.TicketID) *state.Agent {
	latest, err := m.opts.State.Agents.LatestForTicket(ctx, id)
	if err != nil || latest == nil || latest.EndedAt == nil {
		return nil
	}
	return latest
}

// armLatest has the scheduler start the successor of latest, its ticket's
// last agent, unless a pass has already (and took over its messages).
func (m *Manager) armLatest(ctx context.Context, latest *state.Agent) {
	defer m.Kick()
	if live, err := m.opts.State.Agents.LiveForTicket(ctx, latest.Ticket); err == nil && live != nil {
		return
	}
	dest := state.MoveTarget{Harness: latest.Harness, Model: latest.Model, Effort: latest.Effort}
	if err := m.opts.State.Agents.ArmRevival(ctx, latest.ID, dest); err != nil {
		m.opts.Logger.Warn("agents: reviving a reopened ticket's last agent", "ticket", latest.Ticket, "err", err)
	}
}

// reopenAbandonedReview lets a person's comment start another review round
// after the previous one reached its replacement limit. The reset is a
// workflow event so the shared row carries it to every host; agents cannot
// trigger it.
func (m *Manager) reopenAbandonedReview(ctx context.Context, from ident.Principal, id ident.TicketID) error {
	if m.flow == nil || !from.IsUser() {
		return nil
	}
	wf, err := m.flow.Of(ctx, id)
	if err != nil || wf == nil || !reviewWorkflow(wf) || !wf.Ctx.ReviewAbandoned {
		return err
	}
	_, err = m.flow.Change(ctx, from, id, &tickets.WorkflowChange{
		Event: tickets.WorkflowReviewAgain{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}}},
	})
	return err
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
	if err := m.notifyTicketOwner(ctx, ticketNoticeReq{from: from, id: id, msg: msg}); err != nil {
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
	return m.noticeLiveAgentOnce(ctx, a, msg)
}

// NoticeCheckFailure delivers a failed-check notice for ticket id to its
// live agent; when there is none, to the epic's live lead for a task; and
// when there is no live lead either, to the user's inbox. It never drops
// the notice, logs the path it took when it falls back, and returns where
// it went: "agent", "lead" or "user". Like NoticeExternal it is slop-bot's
// own notice: it answers no open question and authorises nothing.
func (m *Manager) NoticeCheckFailure(ctx context.Context, id ident.TicketID, msg string) (string, error) {
	a, err := m.opts.State.Agents.LiveForTicket(ctx, id)
	switch {
	case err == nil && a != nil:
		if err := m.noticeLiveAgentOnce(ctx, a, msg); err != nil {
			return "", err
		}
		return "agent", nil
	case err == nil, errors.Is(err, state.ErrNotFound):
		// No live agent on the ticket: try the epic lead below.
	default:
		return "", err
	}
	leadID, err := m.epicLead(ctx, id)
	if err != nil {
		return "", err
	}
	if leadID != "" {
		lead, gErr := m.opts.State.Agents.Get(ctx, leadID)
		switch {
		case gErr == nil && lead.EndedAt == nil:
			if err := m.noticeLiveAgentOnce(ctx, lead, msg); err != nil {
				return "", err
			}
			m.opts.Logger.Warn("agents: failed-check notice fell back to the epic lead", "ticket", id, "lead", leadID)
			return "lead", nil
		case gErr == nil, errors.Is(gErr, state.ErrNotFound):
			// The lead has ended too; fall back to the user.
		default:
			return "", gErr
		}
	}
	if err := m.queueUserNote(ctx, "", msg); err != nil {
		return "", err
	}
	m.opts.Logger.Warn("agents: failed-check notice fell back to the user", "ticket", id)
	return "user", nil
}

// epicLead is the lead of id's parent epic, or "" when id is not a task
// under an epic or the epic has no recorded lead.
func (m *Manager) epicLead(ctx context.Context, id ident.TicketID) (ident.AgentID, error) {
	t, err := m.opts.Tickets.Get(ctx, id)
	if err != nil {
		if errors.Is(err, tickets.ErrNotFound) {
			return "", nil
		}
		return "", err
	}
	if m.flow == nil {
		return "", nil
	}
	parent := t.Parent
	if parent == "" {
		twf, err := m.flow.Of(ctx, id)
		if err != nil || twf == nil {
			return "", nil
		}
		parent = twf.Parent
		if parent == "" {
			parent = twf.Epic
		}
	}
	if parent == "" {
		return "", nil
	}
	ewf, err := m.flow.Of(ctx, parent)
	if err != nil || ewf == nil || ewf.Ctx.Kind != tickets.WorkflowEpic {
		return "", nil
	}
	return m.ownerSession(ctx, ewf, briefing.RoleLead)
}

// noticeLiveAgentOnce queues msg as slop-bot's own notice for live agent a,
// skipping an identical notice already waiting for it.
func (m *Manager) noticeLiveAgentOnce(ctx context.Context, a *state.Agent, msg string) error {
	pending, err := m.opts.State.Messages.Pending(ctx, state.AgentParty(a.ID))
	if err != nil {
		return err
	}
	for i := range pending {
		if pending[i].Kind == state.KindSystem && pending[i].Body == msg {
			return nil
		}
	}
	if err := m.deliver.ticketNotice(ctx, a.ID, msg); err != nil {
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
	if !m.enqueueTicketNotice(ctx, a.ID, briefing.IssueLine(issue)) {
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
	return m.declare(ctx, r, agentfsm.DeclMerge, note)
}

var _ = briefing.RoleLead
