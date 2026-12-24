package agentfsm

import (
	"fmt"
	"time"

	"github.com/lowaa/go-statechart/chartactor"

	"github.com/lowaa/slop-factory/harness"
)

// Kind is an event's kind, which transitions match on. It starts at 1, so a
// transition that forgets its On is rejected rather than matching the first.
type Kind int

// The event kinds, grouped by where they come from.
const (
	// The conversation's own events, stamped with its generation by the
	// goroutine that pumps them.

	KindReady Kind = iota + 1
	KindTurnStarted
	KindProgress
	KindTurnEnded
	KindLimitReport
	KindUsageReport
	KindWarning
	KindHarnessExited
	KindEventsClosed
	KindPermissionAsked
	KindPermissionClosed
	KindReconnecting

	// Timers.

	KindStallDue
	KindRedeliverDue
	KindEmptyTurnDue

	// API calls.

	KindTell
	KindDeclare
	KindAttach
	KindAttachAbandoned
	KindHandBack

	// Ticket sync and the scheduler.

	KindBlockersChanged
	KindBlockersTold
	KindReposAdded
	KindWake
	KindSlotServed
	KindYieldRequested
	KindLimitCleared
	KindNetworkRetry
	KindParkChosen
	KindPauseChosen
	KindPauseCut
	KindStopBegun
	KindEnd

	// The outcomes of effects, and the owner's recovery.

	KindSettleFacts
	KindDelivered
	KindDeliveryWaiting
	KindDeliveryHeld
	KindDeliveryUnsubmitted
	KindDeliveryFailed
	KindParkRefused
	KindHandOverReady
	KindHandOverFailed
	KindWorktreesSynced
	KindResume
	KindResumed
	KindResumeFailed
	KindGiveUp
	KindFinished
	KindFinishFailed
	KindEndWorkDone
	// KindRestored is only ever a restored machine's first event.
	KindRestored

	// Raised by the machine itself, for one region to move another.

	KindSettle
	KindFinishBegun
	KindDropTurn

	// KindSpawned is only ever a Start's event, never matched.
	KindSpawned

	kindEnd
)

var kindNames = [...]string{
	KindReady: "Ready", KindTurnStarted: "TurnStarted", KindProgress: "Progress", KindTurnEnded: "TurnEnded",
	KindLimitReport: "LimitReport", KindUsageReport: "UsageReport", KindWarning: "Warning",
	KindHarnessExited: "HarnessExited", KindEventsClosed: "EventsClosed",
	KindPermissionAsked: "PermissionAsked", KindPermissionClosed: "PermissionClosed", KindReconnecting: "Reconnecting", KindStallDue: "StallDue",
	KindRedeliverDue: "RedeliverDue", KindEmptyTurnDue: "EmptyTurnDue", KindDropTurn: "DropTurn", KindTell: "Tell", KindDeclare: "Declare", KindAttach: "Attach",
	KindAttachAbandoned: "AttachAbandoned", KindHandBack: "HandBack", KindBlockersChanged: "BlockersChanged",
	KindBlockersTold: "BlockersTold",
	KindReposAdded:   "ReposAdded", KindWake: "Wake", KindSlotServed: "SlotServed", KindYieldRequested: "YieldRequested", KindLimitCleared: "LimitCleared", KindNetworkRetry: "NetworkRetry", KindParkChosen: "ParkChosen",
	KindPauseChosen: "PauseChosen", KindPauseCut: "PauseCut",
	KindStopBegun: "StopBegun", KindEnd: "End", KindSettleFacts: "SettleFacts", KindDelivered: "Delivered",
	KindDeliveryWaiting: "DeliveryWaiting", KindDeliveryHeld: "DeliveryHeld",
	KindDeliveryUnsubmitted: "DeliveryUnsubmitted", KindDeliveryFailed: "DeliveryFailed", KindParkRefused: "ParkRefused",
	KindHandOverReady: "HandOverReady", KindHandOverFailed: "HandOverFailed",
	KindWorktreesSynced: "WorktreesSynced", KindResume: "Resume", KindResumed: "Resumed",
	KindResumeFailed: "ResumeFailed", KindGiveUp: "GiveUp", KindFinished: "Finished",
	KindFinishFailed: "FinishFailed", KindEndWorkDone: "EndWorkDone", KindRestored: "Restored", KindSettle: "Settle", KindFinishBegun: "FinishBegun", KindSpawned: "Spawned",
}

func (k Kind) String() string {
	if k > 0 && k < kindEnd {
		return kindNames[k]
	}
	return fmt.Sprintf("Kind(%d)", int(k))
}

// Event is anything the machine reacts to. Every event carries the time it
// happened (go-statechart's time recipe: actions have no clock).
type Event interface {
	Kind() Kind
	at() time.Time
}

// When is the time every event carries.
type When struct{ At time.Time }

func (w When) at() time.Time { return w.At }

// Conv is what every conversation event carries: its time, and the
// generation of the conversation it came from, so an event from a
// conversation since replaced is stale.
type Conv struct {
	When
	Gen int
}

func (c Conv) convGen() int { return c.Gen }

// convEvent is an event from a conversation.
type convEvent interface {
	Event
	convGen() int
}

// ticketFacts is an event that carries the ticket's status, read before it
// was posted, for the choice between refining and working.
type ticketFacts interface{ refining() bool }

// Ready is the conversation up and waiting.
type Ready struct{ Conv }

// TurnStarted is the conversation starting a turn. Refining says the ticket
// is preparing or in discussion.
type TurnStarted struct {
	Conv
	Refining bool
}

// Progress is a tool starting or ending, or text: the conversation shows
// life.
type Progress struct {
	Conv
	Refining bool
	// Answered says the harness's API must have answered: a tool started.
	// Text doesn't show it, as a harness can word its own failure as text.
	Answered bool
}

// TurnEnded is the conversation's turn ending.
type TurnEnded struct {
	Conv
	Cause   harness.FailureCause
	Outcome harness.TurnOutcome
	Text    string
	// Jitter, from 0 to 1, spreads the retries of agents whose turns failed
	// together. The owner draws it: the machine has no randomness.
	Jitter float64
}

// Reconnecting is the harness unable to reach its API mid-turn, and trying
// again itself: the turn is still under way.
type Reconnecting struct{ Conv }

// LimitReport, UsageReport and Warning are recorded by the owner; they
// change nothing in the machine.
type (
	LimitReport struct{ Conv }
	UsageReport struct{ Conv }
	Warning     struct{ Conv }
)

// HarnessExited is the conversation's process exiting.
type HarnessExited struct {
	Conv
	Code int
	Err  string
}

// EventsClosed is the conversation's event stream ending, after its exit.
type EventsClosed struct{ Conv }

// PermissionAsked is the conversation's harness asking, mid-turn, whether
// a tool call may run. The owner has put it to the user as an ask by the
// time the machine sees it.
type PermissionAsked struct{ Conv }

// PermissionClosed is one of the conversation's requests no longer
// pending: answered, withdrawn, or denied as the turn or session ended.
// Pending is how many are still open; Refining is as TurnStarted's, for
// the turn going on.
type PermissionClosed struct {
	Conv
	Pending  int
	Refining bool
}

// StallDue is stall_after gone by with no event from the conversation. The
// owner re-arms that timer on every conversation event, and drops a stale
// one itself: re-arming it in the machine would take a transition every
// state shares, which an inner state's own would shadow.
type StallDue struct {
	When
	After time.Duration
	// Tool is the tool that started and never ended, when one is running.
	Tool string
}

// RedeliverDue is a held delivery due to be tried again.
type RedeliverDue struct {
	When
	Gen int
}

// EmptyTurnDue is the time a turn gets to show it is one (EmptyTurnAfter):
// one nothing was sent into and that has shown nothing by then is dropped.
type EmptyTurnDue struct {
	When
	Gen int
}

// Tell is a message queued for the agent. Interrupt stops its turn first.
type Tell struct {
	When
	Interrupt bool
}

// Declare is the agent saying, from a verb, what it is doing at its turn's
// end.
type Declare struct {
	When
	Decl    Declared
	Summary string
}

// Plan is how a conversation is handed to a person, read from the
// conversation before an Attach is posted.
type Plan int

// The plans.
const (
	// PlanNone is a harness with no TUI to hand over to.
	PlanNone Plan = iota
	// PlanHandOver stops the conversation and resumes it in the person's
	// TUI.
	PlanHandOver
	// PlanJoin lets the person join the running session.
	PlanJoin
)

// CallID names an API call waiting for its answer: the actor's.
type CallID = chartactor.CallID

// Attach is a person asking for the agent's conversation. For a join the
// owner takes Holder's lease before it posts the Attach (LeaseTaken), as
// nothing stops first: a join the machine refuses lets it go. A hand-over's
// lease is taken by its HandOver, once the conversation has stopped.
type Attach struct {
	WaitForTurn bool
	Gen         int
	When
	Call       CallID
	Holder     string
	Now        bool
	NoResume   bool
	Plan       Plan
	LeaseTaken bool
}

// AttachAbandoned is an attach's caller giving up before the hand-over.
type AttachAbandoned struct {
	When
	Call CallID
}

// HandBack ends an attach. The machine lets the lease go (ReleaseLease) when
// it resumes or rejoins the agent, when a declared done it hands back to
// goes through, or when it answers OutcomeEnded because the agent has died
// or ended. It keeps the lease when it refuses one for a stop (for
// the next daemon), and refuses with ErrNotAttached, letting nothing go, one
// to a live agent nobody attached, one from another holder, a second while
// the first resumes, or one during the hand-over (being taken). Its facts are read before it is posted:
// SessionGone is a joined session that says it has gone, and Refining the
// ticket's status. An ask still open from before the attach needs nothing
// here: the resumed turn's settle reads the open asks.
type HandBack struct {
	When
	Call CallID
	// Holder is whose lease the hand-back lets go.
	Holder string
	// Raised is a hand-back the machine raised for itself, for an attach
	// given up or failed: no lease is left to let go, and it needs no
	// holder's say. A hand-back whose finish failed is raised again as its
	// holder's, keeping the lease until it resumes.
	Raised      bool
	Why         string
	SessionGone bool
	Refining    bool
}

// BlockersChanged is the ticket's blockers going from none to some, or back.
// Notice is what the agent is told, written by the owner, which read the
// ticket.
type BlockersChanged struct {
	When
	Any    bool
	Notice string
}

// BlockersTold is a blockers notice the machine asked for (Notify) queued
// for the agent: only now is it recorded as told, so one a restart lost
// before it was queued is told again.
type BlockersTold struct {
	When
	Any bool
}

// ReposAdded is repos added to the ticket.
type ReposAdded struct{ When }

// Wake is a parked agent's ticket changing in a way it must hear of.
type Wake struct{ When }

// LimitCleared is a plan wait the scheduler can serve on a free slot.
type LimitCleared struct{ When }

func (LimitCleared) Kind() Kind { return KindLimitCleared }

// NetworkRetry is a network wait whose retry is due, and that the scheduler
// can serve on a free slot.
type NetworkRetry struct{ When }

// Kind implements Event.
func (NetworkRetry) Kind() Kind { return KindNetworkRetry }

// Kind implements Event.
func (Reconnecting) Kind() Kind { return KindReconnecting }

// YieldRequested asks the running turn to stop at a safe point.
type YieldRequested struct{ When }

// SlotServed is the agent at the head of its pool's slot queue.
type SlotServed struct{ When }

// ParkChosen is the scheduler picking the agent to stop, to free a process.
type ParkChosen struct{ When }

// PauseChosen is the scheduler stopping the agent because its host is being
// drained: as a park, but whatever the agent waits on.
type PauseChosen struct{ When }

// PauseCut is a drain's timeout: the turn under way is interrupted, and the
// agent paused.
type PauseCut struct{ When }

// StopBegun is a daemon stop.
type StopBegun struct{ When }

// End is the agent ending for good because its ticket ended (done, by the
// agent or a person, or cancelled), or moved to another harness: it ends
// Done, as its work is over either way, and Reason says why (it goes with
// the record). Forced cuts its turn off. An agent slop-bot gives up on ends
// Released, by GiveUp or a failed resume, not by an End.
type End struct {
	When
	Forced bool
	Reason string
	// Keep leaves the agent's worktrees as they are: a move's, whose
	// successor works on in them.
	Keep bool
	// Grace bounds an unforced stop: the turn under way gets that long to
	// end before it is cut off. Zero waits for it.
	Grace time.Duration
}

// EndWorkDone is the owner's end work (RunEnd) done: the agent's
// worktrees cleaned up and its records written.
type EndWorkDone struct{ When }

// The reasons an End gives.
const (
	EndFinished   = "the ticket is done"
	EndMarkedDone = "the ticket was marked done"
	EndCancelled  = "the ticket was cancelled"
)

// SettleFacts is what LoadSettleFacts read, for the turn's end to settle on.
type SettleFacts struct {
	When
	Gen        int
	OpenAsks   bool
	Discussion bool
	Blockers   bool
	Pending    bool
	Cause      harness.FailureCause
	Outcome    harness.TurnOutcome
	Text       string
	Jitter     float64
	// ReviewPrompt is set when this is the recorded reviewer of a task whose
	// review is still open; ReviewPrompts is what shared workflow state has
	// already recorded for this reviewer, and ReviewText is the prompt to
	// deliver.
	ReviewPrompt  bool
	ReviewPrompts int
	ReviewText    string
}

// The delivery outcomes carry the generation of the conversation the
// delivery was for (Deliver's), so one that lands after it exited is stale.

// SlotClaim is what an outcome says of its delivery's slot: Claimed is one
// taken for it from the pool, which the outcome answers. A delivery that
// steered, or failed before it took one, has none to answer, and can be
// heard of after a later delivery has claimed its own. The machine doesn't
// read it: the pool keeps the claims.
type SlotClaim struct{ Claimed bool }

// AnswersClaim reports whether the outcome is of a delivery that claimed a
// slot.
func (s SlotClaim) AnswersClaim() bool { return s.Claimed }

// Delivered is a delivery sent. Turn says it took a slot for a new turn,
// rather than steering the running one.
type Delivered struct {
	Conv
	SlotClaim
	Turn bool
	// Nudges is a delivery of nudges alone: it doesn't end their run.
	Nudges bool
	// KickOff is a new agent's first message. It is sent off the agent's
	// actor, so its turn's events can come before this one.
	KickOff bool
}

// DeliveryWaiting is a delivery that found no free slot: the agent is
// queued for one.
type DeliveryWaiting struct{ Conv }

// DeliveryHeld is a delivery a person in the TUI session refused.
// Unsubmitted is a pointer typed under them that they can see, so it isn't
// tried again.
type DeliveryHeld struct {
	Conv
	SlotClaim
	Unsubmitted bool
}

// DeliveryUnsubmitted is a pointer the harness never took, with nobody in
// the session. Err is the harness's.
type DeliveryUnsubmitted struct {
	Conv
	SlotClaim
	Err string
}

// DeliveryFailed is a delivery that sent nothing: the inbox, or the
// harness, failed it, and its messages wait for the owner's retry; or
// Empty, there was nothing to send.
type DeliveryFailed struct {
	Conv
	SlotClaim
	Empty bool
}

// ParkRefused is a park's stop refused: a person is in the TUI session.
type ParkRefused struct{ When }

// HandOverReady is the attach's lease taken and its token rotated.
type HandOverReady struct {
	When
	Gen int
	// Holder is whose lease the hand-over took.
	Holder string
	// Token is the agent's rotated token, for the TUI's launch command;
	// empty when the hand-over didn't rotate it (a release to the person).
	Token string
}

// HandOverFailed is the attach's lease or token failing.
type HandOverFailed struct {
	When
	Gen int
	Err string
}

// WorktreesSynced is the worktrees for added repos made. Notice is what the
// agent is told of them.
type WorktreesSynced struct {
	When
	Gen    int
	Notice string
}

// Resume is the owner resuming the agent's conversation: a recovery after
// its harness died, or a restart.
type Resume struct {
	When
	Note string
	// Recovery is a resume after the harness died: it is counted, and past
	// Policy.Recoveries in a row slop-bot gives up on the agent instead.
	Recovery bool
	// AdoptOnly is a resume while the host drains (ResumeConv.AdoptOnly).
	AdoptOnly bool
}

// Resumed is a conversation started by ResumeConv. Adopted is a session
// that outlived the daemon, taken back as it ran: a person may be in it.
type Resumed struct {
	When
	Gen     int
	Adopted bool
	// InTurn is an adopted session whose turn runs on. Refining is as
	// TurnStarted's, for that turn.
	InTurn, Refining bool
	// ConversationWas is the id the agent had, when the harness resumed it
	// under another (some report their own).
	ConversationWas string
}

// ResumeFailed is a ResumeConv that couldn't start the conversation.
type ResumeFailed struct {
	When
	Gen int
	Err string
	// NoSession is an AdoptOnly resume that found no session to take back:
	// the agent is paused, not given up on.
	NoSession bool
	// Keep leaves the agent's worktrees if it is given up on: only they have
	// the work of one whose ticket went to another host.
	Keep bool
}

// GiveUp is the owner giving up on the agent: its recovery, or a start
// that never got a conversation going.
type GiveUp struct {
	When
	Keep bool // A failed successor leaves the worktrees for the next attempt.
	Why  string
	// LeaveTicket doesn't park the ticket, as a recovery's give-up does: its
	// owner decides what next (a failed start parks it itself; one cut
	// short, or never begun, leaves it for a new agent).
	LeaveTicket bool
}

// Restored is a restored machine's first event, never a later one: it
// reconciles the recorded Activity leaf with the attach lease the record
// holds, where the daemon stopped between writing one and the other.
type Restored struct {
	When
	// Lease is a lease held, by Holder.
	Lease  bool
	Holder string
}

// Finished is the ticket moved to done by the agent's own done.
type Finished struct{ When }

// FinishFailed is the ticket's move to done failing.
type FinishFailed struct {
	When
	Err string
}

// Settle is raised by the Turn region once the facts are in, for the
// Activity region to settle on.
type Settle struct {
	SettleFacts
}

// FinishBegun is raised by the Activity region for the Lifecycle region.
type FinishBegun struct{ When }

// DropTurn is the turn under way found to be none: nothing was sent into it
// and it showed nothing. The Activity region goes back to what the agent
// was doing before it, the Turn region to no turn.
type DropTurn struct {
	When
	Why string
	// Interrupt is a drop a tell's interrupt made.
	Interrupt bool
}

func (e TurnStarted) refining() bool { return e.Refining }
func (e Progress) refining() bool    { return e.Refining }
func (e HandBack) refining() bool    { return e.Refining }

func (e PermissionClosed) refining() bool { return e.Refining }

// Kind implements Event.
func (Ready) Kind() Kind               { return KindReady }
func (TurnStarted) Kind() Kind         { return KindTurnStarted }
func (Progress) Kind() Kind            { return KindProgress }
func (TurnEnded) Kind() Kind           { return KindTurnEnded }
func (LimitReport) Kind() Kind         { return KindLimitReport }
func (UsageReport) Kind() Kind         { return KindUsageReport }
func (Warning) Kind() Kind             { return KindWarning }
func (HarnessExited) Kind() Kind       { return KindHarnessExited }
func (EventsClosed) Kind() Kind        { return KindEventsClosed }
func (PermissionAsked) Kind() Kind     { return KindPermissionAsked }
func (PermissionClosed) Kind() Kind    { return KindPermissionClosed }
func (StallDue) Kind() Kind            { return KindStallDue }
func (RedeliverDue) Kind() Kind        { return KindRedeliverDue }
func (EmptyTurnDue) Kind() Kind        { return KindEmptyTurnDue }
func (DropTurn) Kind() Kind            { return KindDropTurn }
func (Tell) Kind() Kind                { return KindTell }
func (Declare) Kind() Kind             { return KindDeclare }
func (Attach) Kind() Kind              { return KindAttach }
func (AttachAbandoned) Kind() Kind     { return KindAttachAbandoned }
func (HandBack) Kind() Kind            { return KindHandBack }
func (BlockersChanged) Kind() Kind     { return KindBlockersChanged }
func (BlockersTold) Kind() Kind        { return KindBlockersTold }
func (ReposAdded) Kind() Kind          { return KindReposAdded }
func (Wake) Kind() Kind                { return KindWake }
func (YieldRequested) Kind() Kind      { return KindYieldRequested }
func (SlotServed) Kind() Kind          { return KindSlotServed }
func (ParkChosen) Kind() Kind          { return KindParkChosen }
func (PauseChosen) Kind() Kind         { return KindPauseChosen }
func (PauseCut) Kind() Kind            { return KindPauseCut }
func (StopBegun) Kind() Kind           { return KindStopBegun }
func (End) Kind() Kind                 { return KindEnd }
func (EndWorkDone) Kind() Kind         { return KindEndWorkDone }
func (Restored) Kind() Kind            { return KindRestored }
func (SettleFacts) Kind() Kind         { return KindSettleFacts }
func (Delivered) Kind() Kind           { return KindDelivered }
func (DeliveryWaiting) Kind() Kind     { return KindDeliveryWaiting }
func (DeliveryHeld) Kind() Kind        { return KindDeliveryHeld }
func (DeliveryUnsubmitted) Kind() Kind { return KindDeliveryUnsubmitted }
func (DeliveryFailed) Kind() Kind      { return KindDeliveryFailed }
func (ParkRefused) Kind() Kind         { return KindParkRefused }
func (HandOverReady) Kind() Kind       { return KindHandOverReady }
func (HandOverFailed) Kind() Kind      { return KindHandOverFailed }
func (WorktreesSynced) Kind() Kind     { return KindWorktreesSynced }
func (Resume) Kind() Kind              { return KindResume }
func (Resumed) Kind() Kind             { return KindResumed }
func (ResumeFailed) Kind() Kind        { return KindResumeFailed }
func (GiveUp) Kind() Kind              { return KindGiveUp }
func (Finished) Kind() Kind            { return KindFinished }
func (FinishFailed) Kind() Kind        { return KindFinishFailed }
func (Settle) Kind() Kind              { return KindSettle }
func (FinishBegun) Kind() Kind         { return KindFinishBegun }
