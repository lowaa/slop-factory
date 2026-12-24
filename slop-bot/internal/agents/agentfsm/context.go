package agentfsm

import (
	"slices"
	"time"

	"github.com/lowaa/go-statechart"

	"github.com/lowaa/slop-factory/harness"

	"github.com/lowaa/slop-factory/ticketing/ident"
)

// Declared is what the agent said, during a turn, it is doing at the turn's
// end.
type Declared string

// The declarations, as state.db stores them.
const (
	DeclNone  Declared = ""
	DeclAsk   Declared = "ask"
	DeclMerge Declared = "ready_to_merge"
	DeclDone  Declared = "done"
)

// GenName names a generation the context hands out, so an event or outcome
// from something since replaced is stale.
type GenName string

// The generations. The stall timer has none here: the owner re-arms it on
// every conversation event, which the machine doesn't see as a move.
const (
	// GenConv is the running conversation: armed when one starts, disarmed
	// when it exits.
	GenConv GenName = "conv"
	// GenSettle is a turn end's fetch of the facts it settles on.
	GenSettle GenName = "settle"
	// GenRedeliver is the retry of a delivery a person in the session held.
	GenRedeliver GenName = "redeliver"
	// GenAttach is an attach's hand-over.
	GenAttach GenName = "attach"
	// GenRepos is the worktrees made for added repos.
	GenRepos GenName = "repos"
	// GenEmptyTurn is a turn's EmptyTurnAfter timer.
	GenEmptyTurn GenName = "empty turn"
)

// Policy is the configuration guards and actions read. Guards see only the
// context, so it lives here.
type Policy struct {
	// Nudges is how many times an agent that stops without saying why is
	// nudged before it is stalled.
	Nudges int
	// Recoveries is how many times in a row an agent whose harness died is
	// resumed before slop-bot gives up on it.
	Recoveries int
	// HeldRetry is how long a delivery a person in the session held waits
	// before it is tried again.
	HeldRetry time.Duration
	// NetworkFirst is about how long a turn the harness's API couldn't be
	// reached for waits before it is tried again. Each failure in a row
	// doubles it, up to NetworkMax.
	NetworkFirst, NetworkMax time.Duration
	// ParkGrace is how long a parked agent's harness gets to stop cleanly.
	ParkGrace time.Duration
	// EmptyTurnAfter is how long a turn nothing was sent into gets to show
	// anything (text, a tool, thinking, a permission request) before it is
	// taken for none and dropped. Zero turns it off.
	EmptyTurnAfter time.Duration
}

// Calls are the API calls waiting for an answer from a later event.
type Calls struct {
	Attach   CallID
	HandBack CallID
}

// agentCtx is the data the machine's guards read and its actions change.
type agentCtx struct {
	ID     ident.AgentID
	Ticket ident.TicketID
	Policy Policy
	// Caps is what the conversation's harness can do: steer a turn, have a
	// session that outlives the daemon, be joined by a person.
	Caps harness.Capabilities

	// Decl and Summary are what the agent declared, acted on at its turn's
	// end or its hand-back. They are persisted with the state.
	Decl    Declared
	Summary string
	// HoldsSlot carries a slot from a hand-back, or from a turn a restart
	// came in, into the next delivery, so new work can't take it in between.
	// Persisted.
	HoldsSlot bool
	// Yielding prevents repeated requests in one turn. A cooperative
	// stop needs a continuation when capacity returns, even with no nudges.
	Yielding bool
	// Begun is a turn begun since this daemon took the agent on: a kick-off
	// heard of after that is of a turn already counted. Not persisted: only
	// the daemon that started an agent kicks it off.
	Begun bool
	// Nudges counts the nudges in a row: the agent stopped without saying
	// why. A delivery of anything but nudges ends the run. Persisted.
	Nudges int
	// Recoveries counts the resumes after the harness died since the agent
	// last completed a turn. Persisted, so a crash loop is bounded across
	// daemon restarts too.
	Recoveries int
	// NetworkSince is when the harness first couldn't reach its API, zero
	// once it has: a tool ran, or a turn ended any other way. NetworkTries
	// counts the turns that failed for it since. Persisted.
	NetworkSince time.Time
	NetworkTries int
	// NetworkRetryAt is when a NetworkWait's turn is due again, and zero in
	// every other state. Persisted, so a restart keeps the wait.
	NetworkRetryAt time.Time
	// BlockedTold is what the agent was last told about its ticket's
	// blockers, recorded once the notice is queued (BlockersTold).
	// Persisted.
	BlockedTold bool
	// BlockedTelling is what its last blockers notice says, which may not
	// be queued yet: a change offered again meanwhile (the feed's
	// redelivery, a reconcile) is told once. Not persisted: a notice a
	// restart lost before it was queued leaves BlockedTold as it was, so
	// the next offer tells it again.
	BlockedTelling bool
	// ParkedAt is when a park chose to stop the agent, zero while it isn't
	// parked. Persisted, so a restart leaves it stopped.
	ParkedAt time.Time
	// PersonIn is a person found in the TUI session by a park: it isn't
	// parked again until its next turn.
	PersonIn bool
	// Since is when the agent entered its Activity leaf, for the
	// scheduler's park order.
	Since time.Time
	// Holder is who is attaching or attached.
	Holder string
	// HandBackWhy is why an attach is being handed back, kept until the
	// hand-back's record goes out.
	HandBackWhy string
	// NoResume is an attach releasing the agent to the person.
	NoResume bool
	// AttachNow is an attach that interrupted the turn, for its record.
	AttachNow bool
	// AttachAbandoned is an attach whose caller gave up while the
	// conversation was still stopping.
	AttachAbandoned bool
	// HandingOver is an attach's HandOver gone out: the owner is taking
	// the lease, so it must be let go if the attach doesn't finish.
	HandingOver bool
	// Joined is a person who attached by joining the session as it ran: it
	// runs on through the attach.
	Joined bool
	// SessionGone is a joined session the person quit: the hand-back
	// resumes the conversation instead of rejoining it.
	SessionGone bool
	// JoinedGen is the joined conversation a hand-back's resume replaces
	// before its exit was seen: that exit, when it comes, is still the
	// joined session's.
	JoinedGen int
	// Adopted is a session taken back after a daemon restart: a person may
	// be in a joinable one, which is never parked.
	Adopted bool
	// ReposAgain is repos added during a worktree sync: its end starts the
	// next, which makes theirs.
	ReposAgain bool
	// Waiting is a message that arrived while a turn's end was settling,
	// after its facts may have been read.
	Waiting bool
	// Resuming is a ResumeConv whose outcome hasn't come: only then is a
	// Resumed or ResumeFailed for the conversation's generation its own.
	Resuming bool
	// FinishOwed is a Finish gone out whose outcome hasn't come. The Finish
	// took the declaration, so no settle or hand-back issues a second.
	FinishOwed bool
	// ParkStopping is a park's stop under way, which a daemon stop may overtake:
	// its exit still records the park.
	ParkStopping bool
	// AdoptOnly is a resume under way that starts nothing (Resume.AdoptOnly).
	AdoptOnly bool
	// TurnSince is when the turn under way began.
	TurnSince time.Time
	// TurnShown is a turn under way that a message went into, or that has
	// shown progress: it is a turn, not one to drop (DropTurn). Not
	// persisted: a restart resumes the conversation.
	TurnShown bool
	// Before is the Between leaf the agent left as its turn started, which
	// a dropped turn goes back to. Not persisted, as TurnShown.
	Before State
	// RefusedAt is when a person in the TUI session last refused a park,
	// since the last turn began.
	RefusedAt time.Time
	// EndReason is why an end under way ends the agent, for its record.
	EndReason string
	// EndKeeps is an end under way that keeps the worktrees (End.Keep).
	EndKeeps bool
	// HandBack is a hand-back waiting on its finish: if the finish fails
	// it carries on as a hand-back.
	HandBack *HandBack
	Pending  Calls
	// Deferred are the calls owed an answer, those Pending holds: every
	// deferred call is answered once, or handed on with its slot.
	Deferred []CallID
	// Lease is the attach's lease, taken by a HandOver, until it is let go
	// or the agent is handed back.
	Lease bool
	// Recovering is a Recover gone out: the owner's recovery owes a Resume
	// or a GiveUp, unless the conversation comes up first.
	Recovering bool
	Gens       statechart.Generations[GenName]
	// left is the Activity leaf a microstep is leaving, so the leaf it
	// enters can tell a move from a return to the same leaf.
	left State
}

// Clone implements statechart.Cloner, deeply.
func (c *agentCtx) Clone() *agentCtx {
	d := *c
	d.Gens = c.Gens.Clone()
	d.Deferred = slices.Clone(c.Deferred)
	if c.HandBack != nil {
		hb := *c.HandBack
		d.HandBack = &hb
	}
	return &d
}

// armed reports whether name has a current generation.
func (c *agentCtx) armed(name GenName) bool {
	_, ok := c.Gens.Gen(name)
	return ok
}
