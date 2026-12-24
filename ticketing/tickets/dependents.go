package tickets

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/lowaa/slop-factory/ticketing/ident"
)

// A cancelled blocker still blocks (OpenBlocker), so cancelling a ticket that
// unfinished ones wait on would stall them with nothing to say so. The rules
// here have whoever cancels it decide what becomes of them, in the same write.

// ErrNeedsDependentsDecision is wrapped by [DependentsError].
var ErrNeedsDependentsDecision = errors.New("tickets: unfinished tickets wait on this one: decide what they do")

// DependentsChoice is what a cancellation does about the unfinished tickets
// that wait on the cancelled one.
type DependentsChoice string

const (
	// DependentsKeepBlocked leaves them waiting on the cancelled ticket.
	DependentsKeepBlocked DependentsChoice = "keep_blocked"
	// DependentsUnblock lifts that blocker, and no other they have.
	DependentsUnblock DependentsChoice = "unblock"
	// DependentsReplace has them wait on another ticket instead.
	DependentsReplace DependentsChoice = "replace"
)

// DependentsDecision is the explicit choice a cancellation carries. Given for
// a ticket that is cancelled already, it is applied to those still waiting.
type DependentsDecision struct {
	Choice DependentsChoice `json:"choice"`
	// ReplaceWith is the ticket to wait on instead, for DependentsReplace.
	ReplaceWith ident.TicketID `json:"replace_with,omitempty"`
	// Expect is the dependents the choice was made for, when whoever made it
	// was shown them: one that has started waiting since is refused rather
	// than decided for unseen. Empty decides for whichever there are.
	Expect []ident.TicketID `json:"expect,omitempty"`
}

// NewDependentsDecision is a decision as an API's request spells it.
func NewDependentsDecision(choice, replaceWith string, expect []string) *DependentsDecision {
	d := &DependentsDecision{Choice: DependentsChoice(choice), ReplaceWith: ident.TicketID(replaceWith)}
	for _, id := range expect {
		d.Expect = append(d.Expect, ident.TicketID(id))
	}
	return d
}

// Dependent is an unfinished ticket held up by a cancellation.
type Dependent struct {
	Ticket TicketRef
	// WaitsOn is what it waits on: the ticket being cancelled or, when an
	// epic is cancelled with its children, perhaps one of those.
	WaitsOn ident.TicketID
}

// DependentsError refuses a cancellation that needs a decision, with what
// the caller needs to make one.
type DependentsError struct {
	Ticket     ident.TicketID
	Dependents []Dependent
	Choices    []DependentsChoice
}

func (e *DependentsError) Error() string {
	waits := make([]string, len(e.Dependents))
	for i, d := range e.Dependents {
		waits[i] = fmt.Sprintf("%s waits on %s", d.Ticket.ID, d.WaitsOn)
	}
	choices := make([]string, len(e.Choices))
	for i, c := range e.Choices {
		choices[i] = string(c)
	}
	return fmt.Sprintf("%s (cancelling %s: %s; choices: %s)", ErrNeedsDependentsDecision, e.Ticket, strings.Join(waits, ", "), strings.Join(choices, ", "))
}

func (e *DependentsError) Unwrap() error { return ErrNeedsDependentsDecision }

// WaitingEdge is an edge from an unfinished ticket to one being cancelled.
type WaitingEdge struct {
	Ticket  *Ticket
	WaitsOn ident.TicketID
	AddedBy ident.Principal
}

// Cancellation is what the rules judge: the ticket, and every edge to it (or
// to a child cancelled with it) from an unfinished ticket that isn't itself
// being cancelled.
type Cancellation struct {
	By       ident.Principal
	Ticket   ident.TicketID
	Waiting  []WaitingEdge
	Decision *DependentsDecision
}

// CheckDecision refuses a malformed decision, and one given with anything but
// a cancellation. No decision is fine.
func CheckDecision(d *DependentsDecision, cancelling bool) error {
	if d == nil {
		return nil
	}
	if !cancelling {
		return fmt.Errorf("%w: a decision about waiting tickets goes only with cancelling", ErrInvalid)
	}
	switch d.Choice {
	case DependentsKeepBlocked, DependentsUnblock:
		if d.ReplaceWith != "" {
			return fmt.Errorf("%w: a replacement goes only with the choice %q", ErrInvalid, DependentsReplace)
		}
	case DependentsReplace:
		if d.ReplaceWith == "" {
			return fmt.Errorf("%w: the choice %q needs the ticket to wait on instead", ErrInvalid, DependentsReplace)
		}
	default:
		return fmt.Errorf("%w: unknown choice %q about waiting tickets", ErrInvalid, d.Choice)
	}
	return nil
}

// CheckDependents judges a cancellation: refused with a DependentsError when
// it needs a decision it lacks, and as an edit of each waiting ticket's
// blockers when its decision is one. One edge the caller may not lift refuses
// them all, so that no cancellation is half decided.
func CheckDependents(c *Cancellation) error {
	if len(c.Waiting) == 0 {
		return nil
	}
	if d := c.Decision; d == nil || c.unseen() {
		return c.refusal()
	} else if d.Choice == DependentsKeepBlocked {
		return nil
	}
	return c.mayLift()
}

// Lifts reports whether the decision takes the waiting tickets off the
// cancelled one.
func (c *Cancellation) Lifts() bool {
	return len(c.Waiting) > 0 && c.Decision != nil && c.Decision.Choice != DependentsKeepBlocked
}

// CheckReplacement judges the ticket to wait on instead. cancelled is every
// ticket the cancellation takes. A done one is fine: what superseded the
// cancelled ticket may have landed already. The implementation refuses one
// that waits on a dependent (ErrCycle), judged without the lifted edges.
func CheckReplacement(replacement *Ticket, cancelled []ident.TicketID) error {
	if replacement.Status == StatusCancelled || slices.Contains(cancelled, replacement.ID) {
		return fmt.Errorf("%w: %s is cancelled too, so nothing can wait on it instead", ErrInvalid, replacement.ID)
	}
	return nil
}

func (c *Cancellation) unseen() bool {
	if len(c.Decision.Expect) == 0 {
		return false
	}
	return slices.ContainsFunc(c.Waiting, func(e WaitingEdge) bool { return !slices.Contains(c.Decision.Expect, e.Ticket.ID) })
}

func (c *Cancellation) mayLift() error {
	for _, e := range c.Waiting {
		if err := CheckBlockerEdit(c.By, e.Ticket); err != nil {
			return err
		}
		if err := CheckBlockerRemoval(c.By, e.AddedBy); err != nil {
			return fmt.Errorf("%s waits on %s: %w", e.Ticket.ID, e.WaitsOn, err)
		}
	}
	return nil
}

func (c *Cancellation) refusal() error {
	out := &DependentsError{Ticket: c.Ticket, Choices: []DependentsChoice{DependentsKeepBlocked}}
	for _, e := range c.Waiting {
		ref := TicketRef{ID: e.Ticket.ID, Title: e.Ticket.Title, Status: e.Ticket.Status}
		out.Dependents = append(out.Dependents, Dependent{Ticket: ref, WaitsOn: e.WaitsOn})
	}
	if c.mayLift() == nil {
		out.Choices = append(out.Choices, DependentsUnblock, DependentsReplace)
	}
	return out
}
