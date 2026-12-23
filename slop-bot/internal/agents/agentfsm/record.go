package agentfsm

import (
	"strings"
	"time"

	"github.com/lowaa/go-statechart"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"

	"github.com/lowaa/slop-factory/ticketing/ident"
)

// The machine's types as its owner names them: the commit hook, the actor
// and their tests live outside this package.
type (
	// Ctx is the machine's context. The owner reads it, never changes it.
	Ctx     = agentCtx
	Machine = statechart.Machine[State, Kind, Event, *Ctx, Effect]
	Commit  = statechart.Commit[State, Event, *Ctx]
)

// Persisted is what state.db keeps of the machine, in one row: the Activity
// leaf, and the context that must agree with it across a restart.
type Persisted struct {
	State       state.AgentState
	Decl        Declared
	Summary     string
	HoldsSlot   bool
	LimitWait   bool
	Nudges      int
	Recoveries  int
	BlockedTold bool
	ParkedAt    time.Time
	// NetworkRetryAt is set only in a NetworkWait, which it restores.
	NetworkSince   time.Time
	NetworkTries   int
	NetworkRetryAt time.Time
}

// PersistedOf is what c persists with leaf st.
func PersistedOf(st state.AgentState, c *Ctx) Persisted {
	return Persisted{
		State: st, Decl: c.Decl, Summary: c.Summary, HoldsSlot: c.HoldsSlot,
		Nudges: c.Nudges, Recoveries: c.Recoveries, BlockedTold: c.BlockedTold, ParkedAt: c.ParkedAt,
		NetworkSince: c.NetworkSince, NetworkTries: c.NetworkTries, NetworkRetryAt: c.NetworkRetryAt,
	}
}

// Restore sets in c what p persists of it: a restored machine's context.
func (p *Persisted) Restore(c *Ctx) {
	c.Decl, c.Summary, c.HoldsSlot = p.Decl, p.Summary, p.HoldsSlot
	c.Nudges, c.Recoveries, c.BlockedTold, c.ParkedAt = p.Nudges, p.Recoveries, p.BlockedTold, p.ParkedAt
	c.BlockedTelling = p.BlockedTold
	c.NetworkSince, c.NetworkTries, c.NetworkRetryAt = p.NetworkSince, p.NetworkTries, p.NetworkRetryAt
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
// reason: the other regions' would count one move several times, and only
// notes from its region are that move's detail. ok is false for a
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
		Persisted: PersistedOf(st, a),
	}
	mv.LimitWait = leaf == LimitWait
	if was, _ := def.LeafIn(c.From, Activity); was == leaf {
		return mv, true
	}
	for _, tk := range c.Taken {
		if tk.Region == Activity {
			mv.Reason, mv.GivenUp = tk.Name, givenUp[tk.Name]
		}
	}
	var details []string
	for _, n := range c.Notes {
		if n.Region == Activity {
			details = append(details, n.Text)
		}
	}
	switch {
	case mv.Reason == "" || len(details) == 0:
	case notedOnly[mv.Reason]:
		mv.Reason = strings.Join(details, ", ")
	default:
		mv.Reason += ": " + strings.Join(details, ", ")
	}
	return mv, true
}

// notedOnly are the Activity transitions whose notes say it all: an end's
// reason ("the ticket is done") is the record's, as `slop-bot watch` shows
// it.
var notedOnly = map[string]bool{nameEnded: true}

// Status is what the owner publishes of the machine after each event, so
// the scheduler and the API read it without queuing behind the actor. It is
// one event old at most: whatever acts on it, the machine checks again.
type Status struct {
	// State is the Activity leaf as state.db records it, and Since when the
	// agent entered it.
	State state.AgentState
	Since time.Time
	// Active is an agent that holds a slot; Parkable one that may be
	// stopped to free a process (the guards of the same names).
	Active, Parkable bool
	// Pausable is one a drain of the host may stop, Cuttable one whose turn
	// its timeout may cut short; RefusedAt is when a person in its session
	// last refused a stop.
	Pausable, Cuttable bool
	RefusedAt          time.Time
	HoldsSlot          bool
	Yielding           bool
	LimitWait          bool
	// NetworkSince is when the harness lost its API, zero while it has it;
	// NetworkRetryAt is when a NetworkWait's turn is due again, zero in any
	// other state.
	NetworkSince, NetworkRetryAt time.Time
	// BlockedTold is what the agent was last told about its ticket's
	// blockers.
	BlockedTold bool
	// Turning is a turn under way; ConvUp a conversation running, or being
	// resumed (Resuming).
	Turning, ConvUp, Resuming bool
	// TurnSince is when that turn began; zero between turns.
	TurnSince time.Time
	// The Lifecycle region: an attach, a finish, a park, a daemon stop or an end
	// under way, or a park done.
	Attaching, Finishing, Parking, Parked, Stopping, Ending bool
	// Attached is the Activity leaf; Held a person having the
	// conversation, or being given it.
	Attached, Held bool
	// Ended is an agent in Released or Done: its activity moves no more.
	// Over is its end's work done as well: only its last records are left
	// to land.
	Ended, Over bool
	// Holder is who is attaching or attached.
	Holder string
}

// StatusOf is the machine's status as v and c have it.
func StatusOf(v statechart.View[State], c *Ctx) Status {
	st := Status{
		Since: c.Since, LimitWait: v.Is(LimitWait), Active: active(c, v), Parkable: parkable(c, v), HoldsSlot: c.HoldsSlot, BlockedTold: c.BlockedTold,
		NetworkSince: c.NetworkSince, NetworkRetryAt: c.NetworkRetryAt,
		Turning: v.Is(Turning), Yielding: c.Yielding, ConvUp: convUp(c), Resuming: c.Resuming,
		Attaching: v.Is(Attaching), Finishing: v.Is(Finishing), Parking: v.Is(Parking), Parked: v.Is(Parked),
		Stopping: v.Is(Stopping), Ending: v.Is(Ending),
		Attached: v.Is(Attached), Held: heldBy(c, v), Ended: v.Is(Ended), Over: v.Is(Over), Holder: c.Holder,
	}
	st.Pausable, st.Cuttable, st.RefusedAt = pausable(c, v), cuttable(c, v), c.RefusedAt
	if v.Is(Turning) {
		st.TurnSince = c.TurnSince
	}
	for _, s := range v.Configuration() {
		if a, ok := ToAgentState(s); ok {
			st.State = a
		}
	}
	return st
}
