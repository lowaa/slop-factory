// Package harness is slop-bot's seam onto the coding-agent harnesses
// (Claude Code, Codex, pi, agy). An implementation is one harness driven one
// way, a driver: claude-code/stream-json, agy/tui and so on. The core
// (scheduler, lifecycle, tell, attach, CLI) sees only AIHarness and
// Conversation, and never knows whether a conversation runs over a protocol
// or a TUI.
package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/lowaa/slop-factory/harness/transcript"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// AIHarness is one harness under one driver.
type AIHarness interface {
	// Name is the harness, e.g. "claude-code".
	Name() string
	// Driver is how it is driven, e.g. "stream-json" or "tui".
	Driver() string
	Capabilities() Capabilities
	// Features are the optional things it can do beyond a conversation.
	Features() *Features
	// Start launches a session in ws, resuming resume's conversation when it
	// is non-nil.
	Start(ctx context.Context, ws *Workspace, resume *ConversationRef) (Conversation, error)
}

// Conversation is one live session, driven whichever way.
//
// Its contract holds whatever harness and driver are behind it; the driver
// kits (rpcdriver, tuidriver) own it, so an implementation inherits it, and
// the conformance suite checks it:
//
//   - Turns are bracketed: Events carries TurnStarted and TurnEnded in
//     strict pairs, never two starts without an end between, never an end
//     without its start, whatever the harness reports. An exit ends a turn
//     without a TurnEnded: Exited says it.
//   - Events never needs draining: no call (Stop, Close, Send) and no
//     answer the driver owes the harness (an approval, a hook's reply)
//     waits for the consumer. Events queue, in order, until read.
//   - Stopping is a state: once Stop has begun, Send and Interrupt return
//     ErrStopping with nothing sent, until a Stop gives up (ErrAttached);
//     once the session has exited they return ErrExited. Stop after the
//     exit returns nil.
type Conversation interface {
	// Ref is the harness's own id for the conversation, for resume.
	Ref() ConversationRef
	// Send delivers a user message: steered into the running turn where the
	// driver can, otherwise at the next turn boundary. A message sent while
	// idle starts a turn. It doesn't wait for the harness to read it. A TUI
	// driver may return ErrAttached (nothing was sent: send it later) or
	// ErrUnsubmitted (part of it was typed: don't send it again).
	Send(ctx context.Context, msg *Message) error
	// Interrupt stops the running turn; the session stays usable. Idle,
	// there is nothing to stop, and it returns nil.
	Interrupt(ctx context.Context) error
	// Events is the structured stream: turns, tools, text, usage, warnings,
	// exit. It closes after the session has exited, with Exited last; or,
	// with no Exited, when its owner lets go of a session that lives on (a
	// TUI driver's Close, at daemon shutdown, for a later Adopt).
	Events() <-chan Event
	// Stop ends the session. Without force it waits for the running turn to
	// settle first, and for any that follows it without a Send. It returns
	// once the session is gone and resumable, or, without force, ErrAttached
	// from a TUI driver that won't type its quit into a session a person is
	// attached to: the session runs on, and the caller forces or waits. With
	// force, or once ctx has ended, the session is killed.
	Stop(ctx context.Context, force bool) error
	// AttachPlan says how a person takes this conversation over.
	AttachPlan(ctx context.Context) (*AttachPlan, error)
	// Undelivered, once Events has closed (with Exited, or after a
	// Lasting's Close), are the messages Send took that never reached the
	// harness: held for a hook, a turn's end, or a turn to steer into, or
	// still in the driver's write queue, not yet written whole to the
	// harness's input, when it went. One may be reported that the harness
	// did read (a later message's line still queued), never the reverse:
	// delivering twice beats losing a message. The caller queues them
	// again, or they are lost with the session.
	Undelivered() []*Message
}

// Features are a harness's optional abilities, each nil where it has none,
// so the core asks the harness rather than probing it for interfaces.
type Features struct {
	// Adopt takes over agent's session, which outlived the daemon that
	// started it (a TUI driver's, in slop-bot's tmux server): ErrNoSession
	// if it didn't. known is the conversation id the caller has on record
	// for agent ("" for none): what the session is taken to be when it has
	// lost its own record of it. A harness with Adopt has Lasting
	// conversations and declares Capabilities.OutlivesDaemon: at shutdown the daemon lets go of them instead of
	// stopping them, and after a restart takes each back instead of
	// resuming it, so a turn in flight carries on rather than being cut
	// short.
	Adopt func(ctx context.Context, agent ident.AgentID, known string) (Conversation, error)
	// Forget removes what the harness keeps of its own for ws outside it
	// (agy's sidecar folder), once the agent is done with the workspace.
	Forget func(ws *Workspace) error
	// Transcripts reads the harness's own transcript files.
	Transcripts func() transcript.Reader
}

// TurnTeller is a Conversation that says whether a turn is running now. A
// session taken back mid-turn (Adopt) says so in its events too, but only
// once they are read.
type TurnTeller interface {
	InTurn() bool
}

// TurnForgetter is a Conversation that can be told the turn it reports
// isn't running: one opened by something that wasn't work, with nothing
// sent and nothing shown since. It ends that turn with TurnForgotten, and
// the next message or sign of work opens one again. It does nothing, and
// reports false, when no turn is running or a message was sent into it.
type TurnForgetter interface {
	ForgetTurn() bool
}

// Lasting is a conversation whose session can outlive it (see
// Features.Adopt).
type Lasting interface {
	// Close lets go of the session without ending it: Events closes with no
	// Exited, and the session runs on for a later Adopt. Undelivered
	// then says what it held.
	Close() error
}

var (
	// ErrNoSession means there is no session to adopt: it ended with the
	// daemon, or never started.
	ErrNoSession = errors.New("harness: no session to adopt")
	// ErrAttached means a person is attached to a TUI session, so the driver
	// won't type into it. Nothing was typed.
	ErrAttached = errors.New("harness: a person is attached to the session")
	// ErrUnsubmitted means typing began, then stopped short of submitting:
	// the text may sit in the prompt, so sending again would type it twice.
	// It wraps ErrAttached when a person attached meanwhile; otherwise the
	// harness never confirmed, and nobody may be there to submit it.
	ErrUnsubmitted = errors.New("harness: typed into the prompt but not submitted")
	// ErrStopping means a Stop has begun: nothing was sent, and the caller
	// keeps the message for the next session.
	ErrStopping = errors.New("harness: the session is stopping")
	// ErrExited means the session has exited: nothing was sent.
	ErrExited = errors.New("harness: the session has exited")
	// ErrConversationGone means a resume found no conversation to resume:
	// the harness has no record of it any more. Resuming again can't help,
	// unlike a harness that crashed on the way up.
	ErrConversationGone = errors.New("harness: the conversation to resume is gone")
	// ErrToolFree means a session can't be held to Workspace.ToolFree.
	// Start returns it with nothing sent to the model; Exited carries it for
	// a session ended because something ran in it after all.
	ErrToolFree = errors.New("harness: the session can't be kept free of tools")
	// ErrUnsupported means the workspace asks for something the driver can't
	// do, so nothing was launched.
	ErrUnsupported = errors.New("harness: the driver can't run such a session")
)

// Capabilities are what a harness's driver can do, so the core picks the best
// path per harness instead of special-casing names.
type Capabilities struct {
	Files FileCapabilities
	// MidTurnSteer means Send during a turn reaches the model in that turn.
	MidTurnSteer bool
	// TurnScopedSteer means a steer can expire without starting a new
	// turn, even when the running turn ends just before it arrives.
	TurnScopedSteer bool
	// OutlivesDaemon means the session runs on when the daemon lets go of it
	// (the conversation is Lasting), for the next daemon to Adopt: a person
	// may be in it meanwhile.
	OutlivesDaemon bool
	// Joinable means a person attaches by joining the running session
	// (AttachPlan's Join), rather than having it handed over.
	Joinable bool
	// ToolFree means Start honours Workspace.ToolFree. Without it, Start
	// refuses such a workspace with ErrToolFree.
	ToolFree bool
	// Ephemeral and SystemPrompt mean Start honours the Workspace's fields
	// of those names. Without them, Start refuses with ErrUnsupported.
	Ephemeral    bool
	SystemPrompt bool
}

// ConversationRef is enough to resume a conversation later.
type ConversationRef struct {
	Harness string `json:"harness"`
	Driver  string `json:"driver"`
	ID      string `json:"id"`
}

// Message is what an agent receives. From is shown to the agent so it can
// weigh a message by who sent it.
type Message struct {
	Files []File
	// MidTurnOnly is a transient scheduler request. Drop it if the turn
	// ends before delivery, including when a steer is refused.
	MidTurnOnly bool
	From        ident.Principal
	Text        string
	// IDs are the inbox messages Text renders. A driver that can't put Text
	// in front of the model (a TUI, idle) points the agent at its inbox
	// instead, and says so through the daemon's pointer, which keeps these
	// in the agent's inbox until it reads them.
	IDs []int64
}

// Workspace is everything a harness needs to run one agent.
type Workspace struct {
	Agent  ident.AgentID
	Ticket ident.TicketID
	// Dir is the primary worktree: the harness's cwd.
	Dir string
	// ExtraDirs are the ticket's other worktrees.
	ExtraDirs []string
	// Briefing is the rendered briefing, injected through the harness's
	// system-prompt channel; BriefingFile holds the same text on disk.
	Briefing     string
	BriefingFile string
	// Model and Effort are blank for the implementation's default, which may
	// be one slop-bot chooses rather than the harness's own (pi always
	// passes a model).
	Model  string
	Effort string
	// Permissive runs without permission prompts.
	Permissive bool
	// Env is added to the process environment (the agent token, ...).
	Env map[string]string
	// APIKeyOptIn lets the harness's API key variables through.
	APIKeyOptIn bool
	// ToolFree asks for a session that can only read and write text: no
	// tools, and none of the user's extensions, skills or prompt templates,
	// so nothing in a message can make the harness act. Start fails with
	// ErrToolFree rather than run a session it can't hold to that, and
	// nobody can attach to one: a harness's TUI runs shell commands for
	// whoever is at it. It isn't a sandbox: the harness still runs as the
	// user, on the user's own configuration.
	ToolFree bool
	// Ephemeral asks for a session whose conversation the harness never
	// writes to disk. It can't be resumed, so nobody can attach to it.
	Ephemeral bool
	// SystemPrompt replaces the harness's own, which makes a coding agent of
	// the model. Briefing still follows it. Other users of the machine can
	// see it among the process's arguments.
	SystemPrompt string
	// TellRead asks for a MessageRead event when the model is given a
	// message. Without it there are none. With it there may be none either:
	// a harness or a version of one that can't tell stays quiet, so rely on
	// it only once it has told of an earlier message.
	TellRead bool
}

// RefuseText is the check a driver makes before it launches anything, if it
// can't run a session for text alone: ErrToolFree if ws asks for one without
// tools, and ErrUnsupported if for an ephemeral one or a system prompt.
func RefuseText(name, driver string, ws *Workspace) error {
	switch {
	case ws.ToolFree:
		return fmt.Errorf("%w: %s/%s can't turn its tools off", ErrToolFree, name, driver)
	case ws.Ephemeral:
		return fmt.Errorf("%w: %s/%s saves every conversation", ErrUnsupported, name, driver)
	case ws.SystemPrompt != "":
		return fmt.Errorf("%w: %s/%s can't replace the system prompt", ErrUnsupported, name, driver)
	}
	return nil
}

// AttachKind is how attach takes a conversation over.
type AttachKind int

const (
	// HandOver stops the programmatic session and runs the harness's TUI in
	// the person's terminal, resuming the same conversation.
	HandOver AttachKind = iota + 1
	// Join attaches the person to the session's existing TUI (tmux).
	Join
)

// AttachPlan is how `slop-bot attach` takes this conversation over.
type AttachPlan struct {
	Kind    AttachKind
	Command *LaunchSpec
	// For a browser join, keep the multiplexer read-only and send input
	// separately to the worker's pane. Both are required.
	Display *LaunchSpec
	Input   func(context.Context, []byte) error
}

// LaunchSpec is a process to run.
type LaunchSpec struct {
	Path string
	Args []string
	// Env is the complete environment, as KEY=VALUE.
	Env []string
	Dir string
}

// EventKind classifies an Event.
type EventKind string

// Event kinds.
const (
	// Ready means the session is up and can take a message.
	Ready EventKind = "ready"
	// TurnStarted and TurnEnded bracket a turn.
	TurnStarted EventKind = "turn_started"
	TurnEnded   EventKind = "turn_ended"
	// ToolStarted and ToolEnded bracket a tool call; ToolProgress means it is
	// still running and produced output (a liveness heartbeat, not a result).
	ToolStarted  EventKind = "tool_started"
	ToolProgress EventKind = "tool_progress"
	ToolEnded    EventKind = "tool_ended"
	// MessageRead means the model is given Message, a message Send took,
	// with what it does next: the running turn's, or if none runs, the one
	// about to start. Also a message the harness dealt with by itself (a
	// command of an extension's), which is not to be sent again either.
	// Only with Workspace.TellRead.
	MessageRead EventKind = "message_read"
	// Text is the agent's own output.
	Text EventKind = "text"
	// Thinking is the model thinking, with nothing to show yet: a turn's
	// liveness while it does.
	Thinking EventKind = "thinking"
	// UsageReport carries token usage and, where the harness says, cost.
	UsageReport EventKind = "usage"
	// LimitReport carries how much of the plan's allowance is left.
	LimitReport EventKind = "limit"
	// Reconnecting is a harness that can't reach its API mid-turn and is
	// trying again itself: the turn goes on once it can.
	Reconnecting EventKind = "reconnecting"
	// Warning is the driver's, not the harness's: Text says what looks
	// wrong (a version outside the tested range, output it can't read).
	Warning EventKind = "warning"
	// Exited is the last event when the process is gone (see Events).
	Exited EventKind = "exited"
	// PermissionAsked is the harness asking whether a tool call may run,
	// mid-turn: Permission says what, and the turn waits on the answer
	// (Permitter). PermissionClosed is one no longer pending: answered,
	// withdrawn by the harness, or denied by the driver as the turn or the
	// session ended. Each request is closed exactly once, before the turn's
	// TurnEnded or the session's Exited.
	PermissionAsked  EventKind = "permission_asked"
	PermissionClosed EventKind = "permission_closed"
)

// TurnOutcome is how a turn ended.
type TurnOutcome string

// Turn outcomes.
const (
	TurnCompleted   TurnOutcome = "completed"
	TurnInterrupted TurnOutcome = "interrupted"
	TurnFailed      TurnOutcome = "failed"
	// TurnForgotten ends a turn the consumer told the driver isn't running
	// (TurnForgetter): it closes the bracket, and nothing ran to settle.
	TurnForgotten TurnOutcome = "forgotten"
)

// FailureCause distinguishes failures that need different recovery. The zero
// value covers other failures, including drivers without structured errors.
type FailureCause string

const (
	FailureLimit   FailureCause = "limit"
	FailureContext FailureCause = "context_window"
	// FailureNetwork is an API the harness couldn't reach, or that answered
	// it was down or overloaded: the same turn works once it is back. A
	// driver reports it only for a failure the harness itself identifies.
	FailureNetwork FailureCause = "network"
)

// Waits reports whether a turn that failed for c is tried again by itself
// later: nothing is sent to the conversation until then.
func (c FailureCause) Waits() bool { return c == FailureLimit || c == FailureNetwork }

// Event is one thing that happened in a conversation.
type Event struct {
	Kind EventKind
	At   time.Time
	// Outcome is set on TurnEnded.
	Outcome TurnOutcome
	// A failed turn can also carry the exhausted window in Limit.
	Cause FailureCause
	// Tool is set on ToolStarted, ToolProgress and ToolEnded.
	Tool string
	// Text is set on Text and Warning, on ToolStarted as the command detail,
	// and on TurnEnded when the harness reports an error.
	Text  string
	Usage *Usage
	Limit *Limit
	// Message is set on MessageRead: the very one given to Send.
	Message *Message
	// ExitCode and Err are set on Exited.
	ExitCode int
	Err      error
	// Permission is set on PermissionAsked (the whole request) and
	// PermissionClosed (its ID; Text says how it closed). Pending is how
	// many of the conversation's requests are still open after this event.
	Permission *PermissionRequest
	Pending    int
}

// PermissionRequest is a harness asking whether one tool call may run.
type PermissionRequest struct {
	// ID is the harness's own id for the request, which its answer names.
	ID string
	// Tool is the harness's name for the tool, and Input its input exactly
	// as the harness sent it: what a person approves is the whole call.
	Tool  string
	Input json.RawMessage
	// Cwd is where it would run.
	Cwd string
	// Reason is why the harness asks, where it says.
	Reason string
}

// PermissionAnswer is the answer to one PermissionRequest, by its ID.
type PermissionAnswer struct {
	ID    string
	Allow bool
	// Reason is what a denied agent is told.
	Reason string
}

// Permitter is a conversation whose harness can ask for permission
// mid-turn (PermissionAsked), and takes the answer.
type Permitter interface {
	// AnswerPermission answers the pending request a.ID: ErrNoRequest if
	// it isn't pending (answered, withdrawn, or never asked), so a late or
	// repeated answer can't reach another request.
	AnswerPermission(ctx context.Context, a *PermissionAnswer) error
	// PendingPermissions are the ids of the requests awaiting an answer:
	// what a session taken back after a restart still asks.
	PendingPermissions() []string
}

// ErrNoRequest means the permission request an answer names isn't pending.
var ErrNoRequest = errors.New("harness: no such permission request is pending")

// Usage is token usage for a turn, or for work a harness does between turns,
// such as a compaction.
type Usage struct {
	InputTokens      int64
	OutputTokens     int64
	CacheReadTokens  int64
	CacheWriteTokens int64
	// CostUSD is the harness's own figure, where it gives one.
	CostUSD float64
	// CostEstimated means CostUSD is the harness's estimate from list
	// prices, not what was billed: on a subscription login nothing is
	// charged per token, so it must not be summed as spend.
	CostEstimated bool
}

// Limit is one of the plan's windows, as a harness reports it. A plan has
// several (a 5-hour and a weekly one, say), each reported as its own Limit:
// every one at its limit holds the harness, so none may stand in for
// another.
type Limit struct {
	// Window names the window, unique within the harness, e.g. "five_hour"
	// or "codex/primary"; "" for a harness that reports just one.
	Window string
	// UsedPercent of the window.
	UsedPercent float64
	// ResetsAt is zero when the harness didn't say.
	ResetsAt time.Time
	// Weekly says the window is the plan's week, which background work is
	// capped against (concurrency.background.max_weekly_usage).
	Weekly bool
}
