package agentfsm

import (
	"strings"

	"github.com/lowaa/go-fsm"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"

	"github.com/lowaa/slop-factory/ticketing/ident"
)

// The machine's types as its owner names them: the commit hook, the actor
// and their tests live outside this package.
type (
	// Ctx is the machine's context. The owner reads it, never changes it.
	Ctx     = agentCtx
	Machine = fsm.Machine[State, Kind, Event, *Ctx, Effect]
	Commit  = fsm.Commit[State, Event, *Ctx]
)

// Persisted is what state.db keeps of the machine, in one row: the Activity
// leaf, and the context that must agree with it across a restart.
type Persisted struct {
	State     state.AgentState
	Decl      Declared
	Summary   string
	HoldsSlot bool
}

// Move is a committed microstep as state.db records it.
type Move struct {
	Agent  ident.AgentID
	Ticket ident.TicketID
	Persisted
	// Reason is the Activity region's transition, with the detail its
	// actions noted; empty for a step that doesn't move the Activity leaf,
	// which state.db records no history for.
	Reason string
	// GivenUp is a move to released that is slop-bot giving up on the
	// agent, not a person taking its ticket over.
	GivenUp bool
}

// givenUp are the Activity transitions to Released that give the agent up.
var givenUp = map[string]bool{nameGivenUp: true, nameNotResumed: true}

// MoveOf is what c records. Only the Activity region's transition names the
// reason: the other regions' would count one move several times. Only its
// actions Note, so the notes are that move's detail. ok is false for a
// commit with no Activity leaf, which no configuration of the definition
// has; Start's has no From, and records the leaf it starts in.
func MoveOf(def *Definition, c *Commit) (mv *Move, ok bool) {
	leaf, ok := def.LeafIn(c.To, Activity)
	if !ok {
		return nil, false
	}
	st := persisted[leaf]
	a := c.After
	mv = &Move{
		Agent: a.ID, Ticket: a.Ticket,
		Persisted: Persisted{State: st, Decl: a.Decl, Summary: a.Summary, HoldsSlot: a.HoldsSlot},
	}
	if was, _ := def.LeafIn(c.From, Activity); was == leaf {
		return mv, true
	}
	for _, tk := range c.Taken {
		if tk.Region == Activity {
			mv.Reason, mv.GivenUp = tk.Name, givenUp[tk.Name]
		}
	}
	if mv.Reason != "" && len(c.Notes) > 0 {
		mv.Reason += ": " + strings.Join(c.Notes, ", ")
	}
	return mv, true
}
