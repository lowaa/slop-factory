package tickets

import "github.com/lowaa/slop-factory/ticketing/ident"

// WorkflowEventKind is the kind of a workflow event. It starts at 1 because
// go-statechart treats the zero value as a forgotten transition.
type WorkflowEventKind uint8

const (
	WorkflowEventStartWork WorkflowEventKind = iota + 1
	WorkflowEventSubmit
	WorkflowEventReviewerStart
	WorkflowEventApprove
	WorkflowEventRequestChanges
	WorkflowEventMarkDone
	WorkflowEventCancel
	WorkflowEventReopen
	WorkflowEventPRMerged
	WorkflowEventPRHeadMoved
	WorkflowEventPRClosed
	WorkflowEventAppoint
	WorkflowEventPROpened
	WorkflowEventReviewPrompt
	WorkflowEventReviewAbandon
	WorkflowEventReviewAgain
)

func (k WorkflowEventKind) String() string {
	names := [...]string{"", "start_work", "submit", "reviewer_start", "approve", "request_changes",
		"mark_done", "cancel", "reopen", "pr_merged", "pr_head_moved", "pr_closed", "appoint", "pr_opened", "review_prompt", "review_abandon", "review_again"}
	if int(k) < len(names) {
		return names[k]
	}
	return "unknown"
}

// ParseWorkflowEventKind is the inverse of [WorkflowEventKind.String].
func ParseWorkflowEventKind(s string) (WorkflowEventKind, bool) {
	for k := WorkflowEventStartWork; k <= WorkflowEventReviewAgain; k++ {
		if k.String() == s {
			return k, true
		}
	}
	return 0, false
}

// WorkflowEvent is what a transition fires. Caller is the actor the ticketing
// system has already authenticated.
type WorkflowEvent interface {
	Kind() WorkflowEventKind
	Caller() Actor
}

// WorkflowEventBase is embedded by every event so Caller is declared once.
type WorkflowEventBase struct{ Who Actor }

func (b WorkflowEventBase) Caller() Actor { return b.Who }

type WorkflowStartWork struct{ WorkflowEventBase }

func (WorkflowStartWork) Kind() WorkflowEventKind { return WorkflowEventStartWork }

// WorkflowSubmit is a dev submitting for review or a lead submitting an epic.
// PRs records every PR for the ticket; no PR means NoPRReason is set and
// ReportedPR and CommitsOnBranch must both be false.
type WorkflowSubmit struct {
	WorkflowEventBase
	PRs             []PullRequest
	NoPRReason      string
	ReportedPR      bool
	CommitsOnBranch bool
}

func (WorkflowSubmit) Kind() WorkflowEventKind { return WorkflowEventSubmit }

type WorkflowReviewerStart struct{ WorkflowEventBase }

func (WorkflowReviewerStart) Kind() WorkflowEventKind { return WorkflowEventReviewerStart }

// WorkflowApprove is a human or reviewer approval. A reviewer names the commit
// it reviewed for every PR in Reviewed; a human's approval records the current heads.
type WorkflowApprove struct {
	WorkflowEventBase
	Reviewed map[string]string
}

func (WorkflowApprove) Kind() WorkflowEventKind { return WorkflowEventApprove }

type WorkflowRequestChanges struct {
	WorkflowEventBase
	Reason string
}

func (WorkflowRequestChanges) Kind() WorkflowEventKind { return WorkflowEventRequestChanges }

type WorkflowMarkDone struct {
	WorkflowEventBase
	Reason string
}

func (WorkflowMarkDone) Kind() WorkflowEventKind { return WorkflowEventMarkDone }

type WorkflowCancel struct {
	WorkflowEventBase
	WithChildren bool
	// Dependents is as in TicketChange.
	Dependents *DependentsDecision `json:",omitempty"`
}

func (WorkflowCancel) Kind() WorkflowEventKind { return WorkflowEventCancel }

type WorkflowReopen struct{ WorkflowEventBase }

func (WorkflowReopen) Kind() WorkflowEventKind { return WorkflowEventReopen }

type WorkflowPRMerged struct {
	WorkflowEventBase
	PR, Head string
}

func (WorkflowPRMerged) Kind() WorkflowEventKind { return WorkflowEventPRMerged }

type WorkflowPRHeadMoved struct {
	WorkflowEventBase
	PR, Head string
}

func (WorkflowPRHeadMoved) Kind() WorkflowEventKind { return WorkflowEventPRHeadMoved }

type WorkflowPRClosed struct {
	WorkflowEventBase
	PR string
}

func (WorkflowPRClosed) Kind() WorkflowEventKind { return WorkflowEventPRClosed }

// WorkflowAppoint is the scheduler recording a successor for a role after the
// old owner is gone. The old dev stays in the worker set.
type WorkflowAppoint struct {
	WorkflowEventBase
	Role  Role
	Agent ident.AgentID
}

func (WorkflowAppoint) Kind() WorkflowEventKind { return WorkflowEventAppoint }

// WorkflowPROpened reports a pull request the chart doesn't know yet, opened
// after the submit: it goes back into the row and sends the task to review,
// clearing any approval it had.
type WorkflowPROpened struct {
	WorkflowEventBase
	PR, Head string
}

func (WorkflowPROpened) Kind() WorkflowEventKind { return WorkflowEventPROpened }

// WorkflowReviewPrompt records that slop-bot prompted the recorded reviewer to
// record a verdict after its turn ended without one. Count is the prompt's
// ordinal for Agent; records for a different reviewer start their own count.
type WorkflowReviewPrompt struct {
	WorkflowEventBase
	Agent ident.AgentID
	Count int
}

func (WorkflowReviewPrompt) Kind() WorkflowEventKind { return WorkflowEventReviewPrompt }

// WorkflowReviewAbandon records that a review round used up its reviewer
// attempts without a verdict, so slop-bot stops relaunching reviewers and
// tells the user.
type WorkflowReviewAbandon struct {
	WorkflowEventBase
}

func (WorkflowReviewAbandon) Kind() WorkflowEventKind { return WorkflowEventReviewAbandon }

// WorkflowReviewAgain records a person asking for another review round after
// an abandoned review. Only a person may open the new round.
type WorkflowReviewAgain struct {
	WorkflowEventBase
}

func (WorkflowReviewAgain) Kind() WorkflowEventKind { return WorkflowEventReviewAgain }
