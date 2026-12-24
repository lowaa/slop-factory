package agentfsm

import (
	"errors"
	"time"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

// Effect is work the machine asks its owner to do. Anything with I/O, or
// that can be slow or fail, is one; its outcome, if it has one, comes back
// as an event.
type Effect interface{ effect() }

// TimerName names one of the machine's timers.
type TimerName string

// The timers.
const (
	// TimerRedeliver is the held-delivery retry: RedeliverDue.
	TimerRedeliver TimerName = "redeliver"
	// TimerEmptyTurn is a turn's time to show it is one: EmptyTurnDue.
	TimerEmptyTurn TimerName = "empty turn"
)

// StartTimer asks for the named timer's event, stamped Gen, at At. It is a time, not a wait,
// so a clock that moves before the owner arms the timer moves it too: a
// timer armed after its time is due at once.
type StartTimer struct {
	Name TimerName
	At   time.Time
	Gen  int
}

// StopTimer asks for the named timer to be stopped.
type StopTimer struct{ Name TimerName }

// ForgetTurn asks the conversation Gen to forget the turn it reports, as
// none is running (harness.TurnForgetter). One that can't, or that finds
// the turn is one after all (a message went into it), is left be, and the
// turn end it reports later is settled as any; for an interrupt, it is
// interrupted as well, so a turn that was one still stops.
type ForgetTurn struct {
	Gen       int
	Interrupt bool
}

// PumpConv asks for the conversation the agent was started with to be read,
// its events stamped with Gen.
type PumpConv struct{ Gen int }

// LoadSettleFacts asks for what a turn's end settles on (the open asks, the
// ticket, its blockers, the pending messages and the nudge count), as a
// SettleFacts{Gen} carrying Outcome and Text back.
type LoadSettleFacts struct {
	Gen     int
	Outcome harness.TurnOutcome
	Text    string
}

// Deliver asks for the pending messages to be sent as a new turn, taking a
// slot, to conversation Gen: Delivered, DeliveryWaiting, DeliveryHeld,
// DeliveryUnsubmitted or DeliveryFailed, stamped with Gen. A TUI driver's pointer to the inbox
// isn't an effect: the driver asks for it synchronously, as it sends.
type Deliver struct{ Gen int }

// Steer asks for the pending messages to be sent into the running turn of
// conversation Gen. Its outcomes are a delivery's, stamped with Gen.
type Steer struct {
	Gen   int
	Yield bool
}

// Interrupt asks for the running turn to be interrupted. The conversation
// then ends the turn.
type Interrupt struct{}

// Nudge asks for the agent to be nudged: counted, and a nudge queued and
// delivered as Deliver{Gen} is.
type Nudge struct {
	Gen int
	// Count is the nudges in a row, this one included.
	Count int
	// Text overrides the default nudge text when set.
	Text string
	// ReviewCount, when positive, records this prompt as that count in the
	// shared workflow state before queueing it; nothing is queued if the
	// review has moved on from this reviewer.
	ReviewCount int
}

// StopConv asks for the conversation to be stopped: gracefully within Grace
// (none for no bound), or killed when Force. Its exit arrives as a
// HarnessExited, or a park's refusal as ParkRefused.
type StopConv struct {
	WaitForTurn bool
	Grace       time.Duration
	Force       bool
	// Interrupt interrupts the turn under way first, where a park waits for
	// one to end. A person in the TUI session refuses that too.
	Interrupt bool
	// Ending is an end's stop, which nothing refuses: a person in a TUI
	// session doesn't keep it running, as it would a park.
	Ending bool
}

// Shutdown asks for the conversation to be let go of for a daemon stop: a
// session that outlives the daemon is closed as it runs, and what it held
// queued again (no exit comes to requeue it), any other stopped.
type Shutdown struct{}

// Requeue asks for the messages the exited, or replaced, conversation held to
// be queued again.
type Requeue struct{}

// SyncWorktrees asks for worktrees for repos added to the ticket:
// WorktreesSynced{Gen}.
type SyncWorktrees struct{ Gen int }

// Cleanup removes the harness's workspace settings. A move keeps the worktrees.
type Cleanup struct{ KeepWorktrees bool }

// RevokeMerge asks for a merge authorisation to be revoked, as the agent
// ends.
type RevokeMerge struct{}

// HandOver asks for Holder's lease to be taken and, when Rotate, the
// agent's token rotated for its TUI (a release to the person keeps it):
// HandOverReady{Gen, Token} or HandOverFailed{Gen}.
type HandOver struct {
	Gen    int
	Holder string
	Rotate bool
}

// ReleaseLease asks for the attach's lease to be let go.
type ReleaseLease struct{ Holder string }

// ResumeConv asks for the conversation to be resumed by id, its events
// stamped with Gen: Resumed{Gen} or ResumeFailed{Gen}. A session it
// replaces (a joined one the person quit) must have gone first: the owner
// waits for the old one's exit, or stops it, before it starts the new one
// under the same name. Resumed must be
// posted before any of its events: the machine drops them until then.
type ResumeConv struct {
	Gen  int
	Note string
	// Adopt takes back a session that outlived the daemon, if there is one,
	// before resuming by id: a recovery, an unpark or a restart. A
	// hand-back's resume never does: its session is the person's, gone.
	Adopt bool
	// AdoptOnly takes such a session back but starts nothing when there is
	// none (ResumeFailed.NoSession): the host is draining.
	AdoptOnly bool
}

// Finish asks for the ticket to be moved to done, with the summary:
// Finished or FinishFailed.
type Finish struct{ Summary string }

// Notice is a notice from slop-bot that a Notify queues for the agent.
type Notice int

// The notices.
const (
	NoticeHandBack Notice = iota + 1
	NoticeDoneFailed
	NoticeBlocked
	NoticeUnblocked
	NoticeRepos
	NoticeLimitReset
	// NoticeNetworkRetry is a turn cut off by the harness losing its API.
	NoticeNetworkRetry
	NoticeContinue
	// NoticeTurnCut is a turn cut short because the host was being drained.
	NoticeTurnCut
)

// Notify asks for a notice to be queued for the agent. Deliveries are
// separate effects.
type Notify struct {
	Notice Notice
	Detail string
}

// UserNote is why the user is told something.
type UserNote int

// The notes.
const (
	UserStalled UserNote = iota + 1
	UserTurnFailed
	UserNudgedOut
	UserUnsubmitted
	UserExited
	UserResumeFailed
)

// TellUser asks for the user to be told about the agent.
type TellUser struct {
	Note   UserNote
	Detail string
	// Tool is the tool that was running when the agent went quiet, if known.
	Tool string
}

// Record asks for an event in the agent's log (`slop-bot events`). A
// hand-back's carries its why and outcome.
type Record struct {
	Type api.EventType
	// Why is an end's, a give-up's or a hand-back's reason.
	Why string
	// LeaveTicket is a give-up's that doesn't park the ticket (GiveUp).
	LeaveTicket bool
	Outcome     HandBackOutcome
	// ConversationWas is a hand-back's old conversation id, when its resume
	// came back under another.
	ConversationWas string
	// Holder, Now and Released are an attach's.
	Holder   string
	Now      bool
	Released bool
	// State is the recorded state a park leaves the agent in.
	State state.AgentState
	// Exit is a joined session's exit code.
	Exit int
	// Adopted is a resume that took back a session that outlived the
	// daemon.
	Adopted bool
}

// RunEnd asks for an ended agent's end work: its worktrees cleaned up
// (when Cleanup asked), then the records its end emitted. EndWorkDone
// says it is done.
type RunEnd struct{}

// KickScheduler asks the scheduler to look again.
type KickScheduler struct{}

// QueueForSlot asks for the agent to be queued for a slot.
type QueueForSlot struct{}

// Dequeue asks for the agent to give up its place in the slot queue.
type Dequeue struct{}

// Recover asks the owner's recovery to decide: Resume, GiveUp, or End
// when the ticket finished meanwhile; or nothing, when the agent has ended
// or already runs again, or the recovery count couldn't be kept.
type Recover struct{}

// HandBackOutcome is what became of an agent when its attach ended.
type HandBackOutcome string

// The outcomes.
const (
	OutcomeResumed  HandBackOutcome = "resumed"
	OutcomeFinished HandBackOutcome = "finished"
	OutcomeEnded    HandBackOutcome = "ended"
)

// Reply answers Call with Value or Err. The actor routes it to the caller
// (chartactor.Replier).
type Reply struct {
	Call  CallID
	Value any
	Err   error
}

// Reply implements chartactor.Replier.
func (r Reply) Reply() (CallID, any, error) { return r.Call, r.Value, r.Err }

// Defer says Call is answered by a later Reply (chartactor.Deferrer).
type Defer struct{ Call CallID }

// Defer implements chartactor.Deferrer.
func (d Defer) Defer() CallID { return d.Call }

// The errors a Reply carries.
var (
	ErrAlreadyAttached = errors.New("agentfsm: the agent is already attached")
	ErrNotAttached     = errors.New("agentfsm: the agent isn't attached by you")
	ErrAttachPending   = errors.New("agentfsm: the agent is being attached")
	ErrNotLive         = errors.New("agentfsm: the agent isn't running")
	ErrParked          = errors.New("agentfsm: the agent is parked and being resumed")
	ErrNoHandOver      = errors.New("agentfsm: the agent can't be handed over to a TUI")
	ErrFinishing       = errors.New("agentfsm: the agent is finishing")
	ErrStopping        = errors.New("agentfsm: slop-bot is stopping")
	ErrHandOverFailed  = errors.New("agentfsm: the hand-over failed")
	ErrResumeFailed    = errors.New("agentfsm: the conversation couldn't be resumed")
)

// AfterPublish is an effect its owner runs only once the status the
// event's step left the agent in is published, after the step's other
// effects, in this order: the deliveries (Deliver, Steer, Nudge) as the
// machine asked for them, then the recovery, then the scheduler's kick,
// then the end (RunEnd).
//
// A delivery takes a slot by the published status (a slot a hand-back
// carries, a park or a daemon stop under way). A delivery's outcome lets go of
// the slot that delivery claimed only as the status that counts its turn
// goes out, so a redelivery run before the publish would find the claim
// still held. A recovery asks whether the agent runs again already. A
// scheduler looking before the publish would decide on the agent as it
// was, and nothing would have it look again. The end reads whether a
// resume is under way from the published status, and goes last, after
// anything else the ending step asked for.
type AfterPublish interface {
	Effect
	afterPublish()
}

func (Deliver) afterPublish()       {}
func (Steer) afterPublish()         {}
func (Nudge) afterPublish()         {}
func (Recover) afterPublish()       {}
func (KickScheduler) afterPublish() {}
func (RunEnd) afterPublish()        {}

func (StartTimer) effect()      {}
func (StopTimer) effect()       {}
func (PumpConv) effect()        {}
func (ForgetTurn) effect()      {}
func (LoadSettleFacts) effect() {}
func (Deliver) effect()         {}
func (Steer) effect()           {}
func (Interrupt) effect()       {}
func (Nudge) effect()           {}
func (StopConv) effect()        {}
func (Shutdown) effect()        {}
func (Requeue) effect()         {}
func (SyncWorktrees) effect()   {}
func (Cleanup) effect()         {}
func (RevokeMerge) effect()     {}
func (HandOver) effect()        {}
func (ReleaseLease) effect()    {}
func (ResumeConv) effect()      {}
func (Finish) effect()          {}
func (Notify) effect()          {}
func (TellUser) effect()        {}
func (Record) effect()          {}
func (KickScheduler) effect()   {}
func (RunEnd) effect()          {}
func (QueueForSlot) effect()    {}
func (Dequeue) effect()         {}
func (Recover) effect()         {}
func (Reply) effect()           {}
func (Defer) effect()           {}
