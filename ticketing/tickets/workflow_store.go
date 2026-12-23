package tickets

import (
	"fmt"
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
	Ticket    ident.TicketID
	Stage     Stage
	Ctx       WorkflowCtx
	Parent    ident.TicketID
	Epic      ident.TicketID
	Messages  []WorkflowMessage
	CreatedAt time.Time
	UpdatedAt time.Time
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
	if ch.Event.Kind() < WorkflowEventStartWork || ch.Event.Kind() > WorkflowEventAppoint {
		return fmt.Errorf("%w: unknown workflow event %d", ErrInvalid, ch.Event.Kind())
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
