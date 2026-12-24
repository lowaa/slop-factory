package tickets

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/lowaa/go-statechart"

	"github.com/lowaa/slop-factory/ticketing/ident"
)

// WorkflowStep is one accepted transition: the stage and context after the
// event, and the effects the chart asked for.
type WorkflowStep struct {
	Stage   Stage
	Ctx     *WorkflowCtx
	Effects []Effect
}

type workflowDropObserver struct {
	dropped bool
}

func (o *workflowDropObserver) Microstep(*statechart.Microstep[Stage, WorkflowEvent]) {}
func (o *workflowDropObserver) Dropped(*statechart.Drop[Stage, WorkflowEvent]) {
	o.dropped = true
}

// StepWorkflow runs ev through the chart for kind at stage, with c as the
// current context. An event no transition takes is a [WorkflowRefusal]
// explaining why; a guard failure never changes the state.
func StepWorkflow(kind WorkflowKind, stage Stage, c *WorkflowCtx, ev WorkflowEvent) (*WorkflowStep, error) {
	if ev == nil {
		return nil, fmt.Errorf("%w: workflow event is nil", ErrInvalid)
	}
	if c == nil {
		return nil, fmt.Errorf("%w: workflow context is nil", ErrInvalid)
	}
	def, err := WorkflowDefinition(kind)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	ctx := c.Clone()
	ctx.Kind = kind
	obs := &workflowDropObserver{}
	m, err := restoreWorkflow(def, ctx, stage, obs)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	res, err := m.Fire(context.Background(), ev)
	if err != nil || obs.dropped {
		return nil, refusal(stage, ev, fireRefusalReason(err, kind, stage, c, ev))
	}
	return &WorkflowStep{Stage: m.Configuration()[0], Ctx: m.Context(), Effects: res.Effects}, nil
}

func restoreWorkflow(def *workflowDefinition, ctx *WorkflowCtx, stage Stage, obs statechart.Observer[Stage, WorkflowEvent]) (*statechart.Machine[Stage, WorkflowEventKind, WorkflowEvent, *WorkflowCtx, Effect], error) {
	snap, err := def.Complete(&statechart.Snapshot[Stage]{Leaves: []Stage{stage}})
	if err != nil {
		return nil, err
	}
	return def.Restore(ctx, snap, &statechart.Options[Stage, WorkflowEvent]{Observer: obs})
}

func fireRefusalReason(err error, kind WorkflowKind, stage Stage, c *WorkflowCtx, ev WorkflowEvent) string {
	if err == nil || errors.Is(err, statechart.ErrUnhandled) {
		return workflowRefusalReason(kind, stage, c, ev)
	}
	return fmt.Sprintf("workflow refused: %v", err)
}

func refusal(stage Stage, ev WorkflowEvent, reason string) error {
	return &WorkflowRefusal{Stage: stage, Event: ev.Kind(), Caller: ev.Caller(), Reason: reason}
}

// ErrWorkflowRefused is wrapped by [WorkflowRefusal].
var ErrWorkflowRefused = errors.New("tickets: workflow event refused")

// WorkflowRefusal says a workflow event did not apply: the stage it was
// fired in, the event, the caller and the reason a guard dropped it.
type WorkflowRefusal struct {
	Stage  Stage
	Event  WorkflowEventKind
	Caller Actor
	Reason string
}

func (e *WorkflowRefusal) Error() string {
	return fmt.Sprintf("%s: %s in %s by %s: %s", ErrWorkflowRefused, e.Event, e.Stage, actorText(e.Caller), e.Reason)
}

func (e *WorkflowRefusal) Unwrap() error { return ErrWorkflowRefused }

func actorText(a Actor) string {
	switch a.Kind {
	case ActorUser:
		return "user"
	case ActorAgent:
		return "agent " + string(a.Agent)
	case ActorSystem:
		return "system"
	default:
		return "unknown caller"
	}
}

func workflowRefusalReason(kind WorkflowKind, stage Stage, c *WorkflowCtx, ev WorkflowEvent) string {
	if ev == nil {
		return "no event"
	}
	switch ev.Kind() {
	case WorkflowEventStartWork:
		return startWorkReason(kind, stage, c, ev)
	case WorkflowEventSubmit:
		return submitReason(kind, stage, c, ev)
	case WorkflowEventReviewerStart:
		return reviewerStartReason(stage, c, ev)
	case WorkflowEventApprove:
		return approveReason(kind, stage, c, ev)
	case WorkflowEventRequestChanges:
		return requestChangesReason(kind, stage, c, ev)
	case WorkflowEventMarkDone:
		return markDoneReason(kind, stage, c, ev)
	case WorkflowEventCancel:
		return cancelReason(kind, stage, c, ev)
	case WorkflowEventReopen:
		return reopenReason(stage, ev)
	case WorkflowEventPRMerged, WorkflowEventPRHeadMoved, WorkflowEventPRClosed:
		return prEventReason(ev, kind, stage, c)
	case WorkflowEventPROpened:
		return prOpenedReason(kind, stage, c, ev)
	case WorkflowEventAppoint:
		return appointReason(stage, c, ev)
	case WorkflowEventReviewPrompt:
		return reviewPromptReason(kind, stage, c, ev)
	}
	return fmt.Sprintf("event %s is not allowed in stage %s", ev.Kind(), stage)
}

func startWorkReason(kind WorkflowKind, stage Stage, c *WorkflowCtx, ev WorkflowEvent) string {
	agent, isAgent := actorAgent(ev)
	if kind == WorkflowEpic {
		if !isAgent || c.Lead == "" || agent != c.Lead {
			return "not the recorded lead"
		}
		if stage != StageLeadIntake && stage != StageChangesRequested {
			return fmt.Sprintf("start work is not allowed in stage %s", stage)
		}
		return "start work was refused"
	}
	if !isAgent || c.Dev == "" || agent != c.Dev {
		return "not the recorded dev"
	}
	if stage != StageDevReady && stage != StageChangesRequested {
		return fmt.Sprintf("start work is not allowed in stage %s", stage)
	}
	return "start work was refused"
}

func submitReason(kind WorkflowKind, stage Stage, c *WorkflowCtx, ev WorkflowEvent) string {
	agent, isAgent := actorAgent(ev)
	if kind == WorkflowEpic {
		if !isAgent || c.Lead == "" || agent != c.Lead {
			return "not the recorded lead"
		}
		if stage != StageLeadWorking {
			return fmt.Sprintf("submit is not allowed in stage %s", stage)
		}
		return "submit was refused"
	}
	if !isAgent || c.Dev == "" || agent != c.Dev {
		return "not the recorded dev"
	}
	if stage != StageDevWorking {
		return fmt.Sprintf("submit is not allowed in stage %s", stage)
	}
	if e, ok := ev.(WorkflowSubmit); ok && !validSubmit(c, e) {
		return "submit needs PRs with ids and heads (or a no-PR reason with no PR and no commits on the branch)"
	}
	return "submit was refused"
}

func reviewerStartReason(stage Stage, c *WorkflowCtx, ev WorkflowEvent) string {
	agent, isAgent := actorAgent(ev)
	if stage != StageInReview {
		return fmt.Sprintf("reviewer start is not allowed in stage %s", stage)
	}
	if !isAgent || c.Reviewer == "" || agent != c.Reviewer {
		return "not the recorded reviewer"
	}
	if c.hasWorker(agent) || c.hasWorker(c.Reviewer) {
		return fmt.Sprintf("reviewer %s is in Workers", agent)
	}
	return "reviewer start was refused"
}

func approveReason(kind WorkflowKind, stage Stage, c *WorkflowCtx, ev WorkflowEvent) string {
	if actorUser(ev) {
		return userApproveReason(kind, stage, c, ev)
	}
	if kind == WorkflowEpic {
		return "only the user may approve an epic"
	}
	return agentApproveReason(stage, c, ev)
}

func userApproveReason(kind WorkflowKind, stage Stage, c *WorkflowCtx, ev WorkflowEvent) string {
	if kind == WorkflowEpic && stage != StageInReview {
		return fmt.Sprintf("approve is not allowed in stage %s", stage)
	}
	if kind == WorkflowTask && stage != StageInReview && stage != StageReviewing {
		return fmt.Sprintf("approve is not allowed in stage %s", stage)
	}
	if e, ok := ev.(WorkflowApprove); ok && len(e.Reviewed) > 0 && !reviewedMatches(c, ev) {
		return "approved commits do not match the current PR heads (the PR moved or was not approved)"
	}
	if e, ok := ev.(WorkflowApprove); ok && len(e.Reviewed) == 0 && !openHeadsKnown(c.PRs) {
		return "a PR head is unknown; name the commits reviewed or have slop-bot report the head first"
	}
	return "approve was refused"
}

func agentApproveReason(stage Stage, c *WorkflowCtx, ev WorkflowEvent) string {
	agent, isAgent := actorAgent(ev)
	if !isAgent || stage != StageReviewing || c.Reviewer == "" || agent != c.Reviewer {
		return "not the recorded reviewer"
	}
	if c.hasWorker(agent) || c.hasWorker(c.Reviewer) {
		return fmt.Sprintf("reviewer %s is in Workers", agent)
	}
	if !reviewedMatches(c, ev) {
		return "approved commits do not match the current PR heads (the PR moved or was not approved)"
	}
	return "approve was refused"
}

func requestChangesReason(kind WorkflowKind, stage Stage, c *WorkflowCtx, ev WorkflowEvent) string {
	if actorUser(ev) {
		return userRequestChangesReason(kind, stage, ev)
	}
	if kind == WorkflowEpic {
		return "only the user may request changes on an epic"
	}
	return agentRequestChangesReason(stage, c, ev)
}

func userRequestChangesReason(kind WorkflowKind, stage Stage, ev WorkflowEvent) string {
	if kind == WorkflowEpic && stage != StageInReview {
		return fmt.Sprintf("request changes is not allowed in stage %s", stage)
	}
	if kind == WorkflowTask && stage != StageInReview && stage != StageReviewing && stage != StageApproved {
		return fmt.Sprintf("request changes is not allowed in stage %s", stage)
	}
	if e, ok := ev.(WorkflowRequestChanges); ok && stage == StageApproved && e.Reason == "" {
		return "request changes from approved needs a reason"
	}
	return "request changes was refused"
}

func agentRequestChangesReason(stage Stage, c *WorkflowCtx, ev WorkflowEvent) string {
	agent, isAgent := actorAgent(ev)
	switch stage {
	case StageReviewing:
		if !isAgent || c.Reviewer == "" || agent != c.Reviewer {
			return "not the recorded reviewer"
		}
		if c.hasWorker(agent) || c.hasWorker(c.Reviewer) {
			return fmt.Sprintf("reviewer %s is in Workers", agent)
		}
		return "request changes was refused"
	case StageApproved:
		if !isAgent || c.Lead == "" || agent != c.Lead {
			return "not the recorded lead"
		}
		if e, ok := ev.(WorkflowRequestChanges); ok && e.Reason == "" {
			return "request changes from approved needs a reason"
		}
		return "request changes was refused"
	}
	return fmt.Sprintf("request changes is not allowed in stage %s", stage)
}

func markDoneReason(kind WorkflowKind, stage Stage, c *WorkflowCtx, ev WorkflowEvent) string {
	agent, isAgent := actorAgent(ev)
	children := openChildrenText(c.OpenChildren)
	if kind == WorkflowEpic {
		if children != "" {
			return children
		}
		if actorUser(ev) {
			return "mark done was refused"
		}
		if !isAgent || c.Lead == "" || agent != c.Lead {
			return "not the recorded lead"
		}
		return fmt.Sprintf("mark done is not allowed in stage %s until the user approves", stage)
	}
	if actorUser(ev) {
		return fmt.Sprintf("mark done is not allowed in stage %s", stage)
	}
	if isAgent && c.Lead != "" && agent == c.Lead {
		return taskLeadDoneReason(c, stage, ev)
	}
	if actorSystem(ev) && c.Lead == "" {
		return taskSystemDoneReason(c, stage)
	}
	return "not the recorded lead"
}

func cancelReason(kind WorkflowKind, stage Stage, c *WorkflowCtx, ev WorkflowEvent) string {
	agent, isAgent := actorAgent(ev)
	children := openChildrenText(c.OpenChildren)
	if kind == WorkflowEpic {
		if children != "" && !withChildren(ev) {
			return children + " (set WithChildren to cancel them)"
		}
		if !actorUser(ev) {
			return "only the user may cancel an epic"
		}
		return "cancel was refused"
	}
	if actorUser(ev) {
		return "cancel was refused"
	}
	if !isAgent || (c.Dev == "" && c.Lead == "") || (agent != c.Dev && agent != c.Lead) {
		return "not the recorded dev or lead"
	}
	return fmt.Sprintf("cancel is not allowed for %s in stage %s", agent, stage)
}

func reopenReason(stage Stage, ev WorkflowEvent) string {
	if !actorUser(ev) {
		return "only the user may reopen a done or cancelled ticket"
	}
	return fmt.Sprintf("reopen is not allowed in stage %s", stage)
}

func reviewPromptReason(kind WorkflowKind, stage Stage, c *WorkflowCtx, ev WorkflowEvent) string {
	if kind != WorkflowTask {
		return "review prompts are only for tasks"
	}
	if !actorSystem(ev) {
		return "only the system may record a review prompt"
	}
	e, ok := ev.(WorkflowReviewPrompt)
	if !ok || e.Agent == "" || e.Count <= 0 {
		return "a review prompt needs an agent and a positive count"
	}
	if stage != StageInReview && stage != StageReviewing {
		return fmt.Sprintf("review prompt is not allowed in stage %s", stage)
	}
	if c.Reviewer == "" || c.Reviewer != e.Agent {
		return "not the recorded reviewer"
	}
	if c.ReviewPromptAgent == e.Agent && e.Count <= c.ReviewPrompts {
		return fmt.Sprintf("review prompt %d is not past the recorded %d", e.Count, c.ReviewPrompts)
	}
	return "review prompt was refused"
}

func appointReason(stage Stage, c *WorkflowCtx, ev WorkflowEvent) string {
	if !actorSystem(ev) {
		return "only the system may appoint a successor"
	}
	e, _ := ev.(WorkflowAppoint)
	if e.Agent == "" {
		return "appoint needs an agent"
	}
	if e.Role == RoleReviewer && c.hasWorker(e.Agent) {
		return fmt.Sprintf("reviewer %s is in Workers", e.Agent)
	}
	if e.Role != RoleLead && e.Role != RoleDev && e.Role != RoleReviewer {
		return fmt.Sprintf("cannot appoint unknown role %q", e.Role)
	}
	if e.Role == RoleDev && c.Kind != WorkflowTask {
		return "cannot appoint a dev on an epic"
	}
	return fmt.Sprintf("appoint is not allowed in stage %s", stage)
}

func openChildrenText(ids []ident.TicketID) string {
	if len(ids) == 0 {
		return ""
	}
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = string(id)
	}
	return "open children: " + strings.Join(parts, ", ")
}

func withChildren(ev WorkflowEvent) bool {
	e, ok := ev.(WorkflowCancel)
	return ok && e.WithChildren
}

func taskLeadDoneReason(c *WorkflowCtx, stage Stage, ev WorkflowEvent) string {
	e, _ := ev.(WorkflowMarkDone)
	switch stage {
	case StageDevReady:
		if c.EverStarted {
			return "dev work has already started"
		}
	case StageApproved:
		if !c.NoPR || len(c.PRs) > 0 {
			return "a task with PRs is not done until they are merged"
		}
	case StageMerging:
		if !allPRsMerged(c.PRs) {
			return "not all PRs are merged"
		}
		if c.MergedWithoutReview && e.Reason == "" {
			return "merging without review needs a reason"
		}
	default:
		return fmt.Sprintf("mark done is not allowed in stage %s", stage)
	}
	return "mark done was refused"
}

func taskSystemDoneReason(c *WorkflowCtx, stage Stage) string {
	switch stage {
	case StageApproved:
		if !c.NoPR || len(c.PRs) > 0 {
			return "a task with PRs is not done until they are merged"
		}
	case StageMerging:
		if !allPRsMerged(c.PRs) {
			return "not all PRs are merged"
		}
		if c.MergedWithoutReview {
			return "a task merged without review needs the recorded lead and a reason"
		}
	default:
		return fmt.Sprintf("mark done is not allowed in stage %s", stage)
	}
	return "mark done was refused"
}

func prOpenedReason(kind WorkflowKind, stage Stage, c *WorkflowCtx, ev WorkflowEvent) string {
	if kind != WorkflowTask {
		return "an epic has no pull request to open"
	}
	if !actorSystem(ev) {
		return "only the system may report an opened pull request"
	}
	e := ev.(WorkflowPROpened)
	if e.PR == "" || e.Head == "" {
		return "an opened pull request needs an id and head"
	}
	if _, found := c.findPR(e.PR); found {
		return fmt.Sprintf("pull request %s is already recorded on this ticket", e.PR)
	}
	return fmt.Sprintf("pr_opened is not allowed in stage %s", stage)
}

func prEventReason(ev WorkflowEvent, kind WorkflowKind, stage Stage, c *WorkflowCtx) string {
	if kind != WorkflowTask {
		return "PR events apply to tasks only"
	}
	if !actorSystem(ev) {
		return "only the system may report a PR event"
	}
	pr, head := prEventFields(ev)
	if pr == "" || ((ev.Kind() == WorkflowEventPRMerged || ev.Kind() == WorkflowEventPRHeadMoved) && head == "") {
		return "a PR event needs a pr and head"
	}
	i, found := c.findPR(pr)
	if !found {
		return fmt.Sprintf("PR %s is not recorded on this ticket", pr)
	}
	p := c.PRs[i]
	if p.Merged || p.Closed {
		return fmt.Sprintf("PR %s is already merged or closed", pr)
	}
	return prChangeReason(ev.Kind(), stage, c, p, head)
}

func prEventFields(ev WorkflowEvent) (pr, head string) {
	switch e := ev.(type) {
	case WorkflowPRMerged:
		return e.PR, e.Head
	case WorkflowPRHeadMoved:
		return e.PR, e.Head
	case WorkflowPRClosed:
		return e.PR, ""
	}
	return "", ""
}

func prChangeReason(kind WorkflowEventKind, stage Stage, c *WorkflowCtx, p PullRequest, head string) string {
	switch kind {
	case WorkflowEventPRHeadMoved:
		if p.Head == head {
			return fmt.Sprintf("PR %s already has head %s", p.ID, head)
		}
		return fmt.Sprintf("PR %s head move is not allowed in stage %s", p.ID, stage)
	case WorkflowEventPRMerged:
		return fmt.Sprintf("PR %s merge is not allowed in stage %s", p.ID, stage)
	default:
		return fmt.Sprintf("PR %s close was refused", p.ID)
	}
}
