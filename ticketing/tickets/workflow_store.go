package tickets

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/lowaa/go-statechart"

	"github.com/lowaa/slop-factory/ticketing/ident"
)

// Workflow is a ticket's persisted workflow: its stage, the chart context,
// its parent/epic link and the hand-over/outbox messages written with its
// transitions. OpenChildren in Ctx is filled from the ticket's children when
// read; a persisted value is never trusted.
type Workflow struct {
	Ticket   ident.TicketID
	Stage    Stage
	Ctx      WorkflowCtx
	Parent   ident.TicketID
	Epic     ident.TicketID
	Messages []WorkflowMessage
	// DeliveredMessageID is the highest workflow message id a host has
	// delivered. AppliedEffects are the effect keys the claim holder has
	// carried out. Both belong with the ticket so a host that takes a moved
	// ticket on does not repeat them.
	DeliveredMessageID int64
	AppliedEffects     []string
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

// WorkflowProgress is an update from the host holding the ticket's claim.
// DeliveredMessageID advances the workflow's delivered marker; AppliedEffects
// are added to the set of effects already carried out.
type WorkflowProgress struct {
	DeliveredMessageID int64
	AppliedEffects     []string
}

// WorkflowMessage is one hand-over/outbox message saved with a transition.
type WorkflowMessage struct {
	ID        int64
	Ticket    ident.TicketID
	Kind      string
	Body      string
	Stage     Stage
	Event     WorkflowEventKind
	CreatedAt time.Time
}

// NewWorkflowMessage is the message a caller writes with a change. An empty
// Kind means "handover".
type NewWorkflowMessage struct {
	Kind string
	Body string
}

// WorkflowChange is one workflow event and the hand-over/outbox message to
// save with it in the same transaction.
type WorkflowChange struct {
	Event   WorkflowEvent
	Message *NewWorkflowMessage
}

// WorkflowResult is the workflow after an accepted change and the effects the
// chart asked the caller to carry out.
type WorkflowResult struct {
	Workflow *Workflow
	Effects  []Effect
}

// MergeWorkflowEffects returns the sorted union of existing and added effect
// keys, so a repeated or overlapping progress update is idempotent.
func MergeWorkflowEffects(existing, added []string) []string {
	seen := make(map[string]struct{}, len(existing)+len(added))
	out := make([]string, 0, len(existing)+len(added))
	for _, list := range [][]string{existing, added} {
		for _, key := range list {
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, key)
		}
	}
	slices.Sort(out)
	return out
}

// CheckWorkflowProgress validates a progress update from the machine holding
// the ticket's claim. An unclaimed ticket has no host that may record
// progress through a server.
func CheckWorkflowProgress(by ident.Principal, cur *Ticket, machine ident.MachineID, progress *WorkflowProgress) error {
	return checkWorkflowProgress(by, cur, machine, progress, true)
}

// CheckLocalWorkflowProgress validates a progress update made directly on a
// single host's local store: an unclaimed ticket may record progress there,
// while a ticket that someone did claim still requires that claim holder.
func CheckLocalWorkflowProgress(by ident.Principal, cur *Ticket, machine ident.MachineID, progress *WorkflowProgress) error {
	return checkWorkflowProgress(by, cur, machine, progress, false)
}

func checkWorkflowProgress(by ident.Principal, cur *Ticket, machine ident.MachineID, progress *WorkflowProgress, requireClaim bool) error {
	if err := checkWorkflowProgressFields(by, cur, progress); err != nil {
		return err
	}
	if requireClaim {
		if machine == "" {
			return fmt.Errorf("%w: recording workflow progress needs a machine", ErrInvalid)
		}
		if cur.ClaimedBy == "" || cur.ClaimedBy != machine {
			if cur.ClaimedBy == "" {
				return fmt.Errorf("%w: nothing holds ticket %s", ErrClaimed, cur.ID)
			}
			return fmt.Errorf("%w: %s holds ticket %s, not %s", ErrClaimed, cur.ClaimedBy, cur.ID, machine)
		}
		return nil
	}
	if cur.ClaimedBy != "" {
		if machine == "" {
			return fmt.Errorf("%w: recording workflow progress needs a machine", ErrInvalid)
		}
		if cur.ClaimedBy != machine {
			return fmt.Errorf("%w: %s holds ticket %s, not %s", ErrClaimed, cur.ClaimedBy, cur.ID, machine)
		}
	}
	return nil
}

// CheckWorkflowProgressFromParent validates a delivery-only progress update
// made by the host holding the ticket's parent epic claim.
func CheckWorkflowProgressFromParent(by ident.Principal, cur *Ticket, progress *WorkflowProgress) error {
	return checkWorkflowProgressFields(by, cur, progress)
}

func checkWorkflowProgressFields(by ident.Principal, cur *Ticket, progress *WorkflowProgress) error {
	if !by.Valid() {
		return fmt.Errorf("%w: %s", ErrInvalidPrincipal, by)
	}
	if progress == nil {
		return fmt.Errorf("%w: a workflow progress update is required", ErrInvalid)
	}
	if progress.DeliveredMessageID < 0 {
		return fmt.Errorf("%w: delivered message id %d is negative", ErrInvalid, progress.DeliveredMessageID)
	}
	for _, key := range progress.AppliedEffects {
		if strings.TrimSpace(key) == "" {
			return fmt.Errorf("%w: an applied effect needs a key", ErrInvalid)
		}
	}
	return nil
}

// WorkflowMessageKindHandover is the default kind for a hand-over message.
const WorkflowMessageKindHandover = "handover"

// CheckWorkflow validates a workflow row for creation or import.
func CheckWorkflow(w *Workflow) error {
	if w == nil || w.Ticket == "" {
		return fmt.Errorf("%w: a workflow needs a ticket id", ErrInvalid)
	}
	if _, err := checkWorkflowStage(w.Ctx.Kind, w.Stage); err != nil {
		return err
	}
	return nil
}

// CheckWorkflowChange validates a change before it reaches the chart.
func CheckWorkflowChange(ch *WorkflowChange) error {
	if ch == nil || ch.Event == nil {
		return fmt.Errorf("%w: a workflow change needs an event", ErrInvalid)
	}
	if ch.Event.Kind() < WorkflowEventStartWork || ch.Event.Kind() > WorkflowEventReviewPrompt {
		return fmt.Errorf("%w: unknown workflow event %d", ErrInvalid, ch.Event.Kind())
	}
	if e, ok := ch.Event.(WorkflowCancel); ok {
		if err := CheckDecision(e.Dependents, true); err != nil {
			return err
		}
	}
	if m := ch.Message; m != nil {
		if strings.TrimSpace(m.Body) == "" {
			return fmt.Errorf("%w: a workflow message needs a body", ErrInvalid)
		}
		if m.Kind == "" {
			m.Kind = WorkflowMessageKindHandover
		}
	}
	return nil
}

func checkWorkflowStage(kind WorkflowKind, stage Stage) (WorkflowKind, error) {
	def, err := WorkflowDefinition(kind)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if _, err := def.Complete(&statechart.Snapshot[Stage]{Leaves: []Stage{stage}}); err != nil {
		return "", fmt.Errorf("%w: stage %q is not on the %s chart: %w", ErrInvalid, stage, kind, err)
	}
	return kind, nil
}

// CheckWorkflowCaller keeps the event's actor tied to the authenticated
// principal and the ticket this workflow concerns: an agent may only report
// events as itself and only on its own ticket or its child's as lead; a user
// may report a person's or the system's event.
func CheckWorkflowCaller(by ident.Principal, ticket, parent ident.TicketID, lead ident.AgentID, ev WorkflowEvent) error {
	if !by.Valid() {
		return fmt.Errorf("%w: %s", ErrInvalidPrincipal, by)
	}
	if ev == nil {
		return fmt.Errorf("%w: workflow event is required", ErrInvalid)
	}
	caller := ev.Caller()
	switch by.Kind {
	case ident.User:
		if caller.Kind != ActorUser && caller.Kind != ActorSystem {
			return fmt.Errorf("%w: %s may not report a workflow event as an agent", ErrInvalidPrincipal, by)
		}
	case ident.Agent:
		if caller.Kind != ActorAgent || caller.Agent != by.Agent {
			return fmt.Errorf("%w: %s may not report a workflow event as %s", ErrInvalidPrincipal, by, callerString(caller))
		}
		own := by.Ticket == ticket
		childLead := parent != "" && by.Ticket == parent && (lead == "" || caller.Agent == lead)
		if !own && !childLead {
			return fmt.Errorf("%w: %s is not on ticket %s or its child's parent", ErrInvalidPrincipal, by, ticket)
		}
	}
	return nil
}

// TicketStatusForStage maps a workflow stage to the ticket status it stands
// for. Active waiting stages are open, active work/review stages in progress,
// and the terminal stages are done and cancelled.
func TicketStatusForStage(stage Stage) (Status, error) {
	switch stage {
	case StageDevReady, StageLeadIntake:
		return StatusOpen, nil
	case StageDevWorking, StageLeadWorking, StageInReview, StageReviewing,
		StageChangesRequested, StageApproved, StageMerging:
		return StatusInProgress, nil
	case StageDone:
		return StatusDone, nil
	case StageCancelled:
		return StatusCancelled, nil
	default:
		return "", fmt.Errorf("%w: unknown workflow stage %q", ErrInvalid, stage)
	}
}

// CheckWorkflowUpdate refuses a ticket Update that would move a workflow
// ticket's status to done or cancelled, or reopen a finished one: the chart
// owns those moves, so ChangeWorkflow must make them with the stage. Deciding
// what waits on a cancelled ticket moves nothing, so an Update may do it.
func CheckWorkflowUpdate(cur *Ticket, change *TicketChange) error {
	if change == nil || change.Status == nil {
		return nil
	}
	to := *change.Status
	if to == cur.Status && change.Dependents != nil {
		return nil
	}
	toTerminal := to == StatusDone || to == StatusCancelled
	fromTerminal := cur.Status.Terminal() && to != cur.Status
	if !toTerminal && !fromTerminal {
		return nil
	}
	return fmt.Errorf("%w: ticket %s is in the team workflow; use ChangeWorkflow (mark_done, cancel or reopen) instead of Update for status %s",
		ErrNotPermitted, cur.ID, to)
}

func callerString(a Actor) string {
	switch a.Kind {
	case ActorUser:
		return "user"
	case ActorSystem:
		return "system"
	case ActorAgent:
		return "agent " + string(a.Agent)
	default:
		return "unknown"
	}
}

// PrepareNewWorkflow validates an ordinary EnsureWorkflow input: it always
// starts a task at dev_ready or an epic at lead_intake and records only the
// lead and links, dropping any other context.
func PrepareNewWorkflow(w *Workflow) (*Workflow, error) {
	if w == nil {
		return nil, fmt.Errorf("%w: workflow is required", ErrInvalid)
	}
	var initial Stage
	switch w.Ctx.Kind {
	case WorkflowTask:
		initial = StageDevReady
	case WorkflowEpic:
		initial = StageLeadIntake
	default:
		return nil, fmt.Errorf("%w: unknown workflow kind %q", ErrInvalid, w.Ctx.Kind)
	}
	if w.Stage != initial {
		return nil, fmt.Errorf("%w: a %s workflow starts at %s, not %s; use ImportWorkflow for a later stage",
			ErrInvalid, w.Ctx.Kind, initial, w.Stage)
	}
	clean := *w
	clean.Ctx = WorkflowCtx{Kind: w.Ctx.Kind, Lead: w.Ctx.Lead}
	return &clean, nil
}

// WorkflowParent is the parent ticket a task's workflow belongs to: Parent,
// or its epic when Parent is empty.
func WorkflowParent(w *Workflow) ident.TicketID {
	if w.Parent != "" {
		return w.Parent
	}
	return w.Epic
}

// CheckWorkflowUser allows only the authenticated user to create or import a
// workflow row.
func CheckWorkflowUser(by ident.Principal, verb string) error {
	if !by.Valid() {
		return fmt.Errorf("%w: %s", ErrInvalidPrincipal, by)
	}
	if !by.IsUser() {
		return fmt.Errorf("%w: only the user may %s a workflow", ErrUserOnly, verb)
	}
	return nil
}

// NextWorkflowTicketStatus says whether moving from oldStage to newStage
// should move the ticket's status. An event that stays in the same stage
// never touches the status; preparing and open both fit the waiting stages,
// so either is left alone; discussion stays until the user marks the ticket
// done or cancels it, even while the workflow stage moves.
func NextWorkflowTicketStatus(cur Status, oldStage, newStage Stage, ev WorkflowEvent) (Status, error) {
	if newStage == oldStage {
		return cur, nil
	}
	if cur == StatusDiscussion {
		if ev != nil && ev.Caller().Kind == ActorUser &&
			(ev.Kind() == WorkflowEventMarkDone || ev.Kind() == WorkflowEventCancel) {
			return TicketStatusForStage(newStage)
		}
		return cur, nil
	}
	target, err := TicketStatusForStage(newStage)
	if err != nil {
		return "", err
	}
	if (newStage == StageDevReady || newStage == StageLeadIntake) &&
		(cur == StatusPreparing || cur == StatusOpen) {
		return cur, nil
	}
	return target, nil
}

// CheckWorkflowStatusBlockers keeps the ticket's blocker gate for a status
// move the chart has already accepted. The chart owns the authority and the
// transition, so ordinary edit rules are not applied again here.
func CheckWorkflowStatusBlockers(cur *Ticket, to Status) error {
	if to == StatusInProgress && cur.Status != StatusInProgress && len(cur.BlockedBy) > 0 {
		return fmt.Errorf("%w: %s waits on %d open blocker(s)", ErrBlocked, cur.ID, len(cur.BlockedBy))
	}
	if to == StatusDone && cur.Status != StatusDone && len(cur.BlockedBy) > 0 {
		return fmt.Errorf("%w: %s waits on %d open blocker(s)", ErrBlocked, cur.ID, len(cur.BlockedBy))
	}
	return nil
}

// PlanWorkflowStatus returns the ticket with the status its stage change
// needs, or changed=false when the status must stay. Blockers still gate a
// move to in_progress or done; the chart has already owned the authority and
// transition, so ordinary edit rules are not applied again here.
func PlanWorkflowStatus(cur *Ticket, oldStage, newStage Stage, ev WorkflowEvent) (*Ticket, bool, error) {
	if cur.Status == StatusDiscussion && oldStage != newStage &&
		(newStage == StageDone || newStage == StageCancelled) &&
		(ev != nil && ev.Caller().Kind != ActorUser) {
		return nil, false, &WorkflowRefusal{
			Stage: oldStage, Event: ev.Kind(), Caller: ev.Caller(),
			Reason: "waiting for the user's decision",
		}
	}
	target, err := NextWorkflowTicketStatus(cur.Status, oldStage, newStage, ev)
	if err != nil {
		return nil, false, err
	}
	if cur.Status == target {
		return nil, false, nil
	}
	if err := CheckWorkflowStatusBlockers(cur, target); err != nil {
		return nil, false, err
	}
	ch := &TicketChange{Status: &target, InWorkflow: true}
	return ApplyChange(cur, ch), true, nil
}
