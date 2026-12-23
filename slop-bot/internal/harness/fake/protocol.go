// Package fake is a scriptable stand-in harness for slop-bot's own tests.
// It speaks a minimal programmatic protocol over stdin and stdout (fake/rpc),
// or runs as a TUI in a terminal and reports through hooks (fake/tui), and a
// test drives what it does through a Controller. It decides nothing: it
// does what the test says and reports what it received, so a test can
// assert on slop-bot's behaviour, not a model's.
package fake

import "github.com/lowaa/slop-factory/slop-bot/internal/harness"

// Wire messages from slop-bot to the fake, on its stdin.
type inMsg struct {
	Files       []harness.File `json:"files,omitempty"`
	MidTurnOnly bool           `json:"mid_turn_only,omitempty"`
	Op          string         `json:"op"` // hello | user | interrupt | permission
	// ID and Allow of a permission answer; its Text is the reason.
	ID    string `json:"id,omitempty"`
	Allow bool   `json:"allow,omitempty"`
	// Text of a user message.
	Text string `json:"text,omitempty"`
	// From is who sent a user message.
	From string `json:"from,omitempty"`
}

// Wire messages from the fake to slop-bot, on its stdout.
type outMsg struct {
	// hello | turn_start | turn_end | tool_start | tool_end | text | usage | limit | reconnecting | warning |
	// permission (ID, Tool, Text: the input) | permission_cancel (ID)
	Ev      string `json:"ev"`
	ID      string `json:"id,omitempty"`
	Outcome string `json:"outcome,omitempty"`
	Cause   string `json:"cause,omitempty"`
	Tool    string `json:"tool,omitempty"`
	Text    string `json:"text,omitempty"`
	Input   int64  `json:"input,omitempty"`
	Output  int64  `json:"output,omitempty"`
	// Used and ResetsAt (unix seconds) of a limit.
	Used     float64 `json:"used,omitempty"`
	ResetsAt int64   `json:"resets_at,omitempty"`
	Window   string  `json:"window,omitempty"`
	Weekly   bool    `json:"weekly,omitempty"`
}

// Command is what a test tells the fake to do.
type Command struct {
	Cmd string `json:"cmd"`
	// Outcome for turn_end: completed | interrupted | failed.
	Outcome string `json:"outcome,omitempty"`
	Cause   string `json:"cause,omitempty"`
	// Tool for tool_start and tool_end.
	Tool string `json:"tool,omitempty"`
	// Text of text; and for tool_start and tool_end, the input and output
	// the transcript records.
	Text string `json:"text,omitempty"`
	// Used is the percentage of the plan used, and ResetsAt (unix seconds)
	// when its window resets, for limit; Window names the window.
	Used     float64 `json:"used,omitempty"`
	ResetsAt int64   `json:"resets_at,omitempty"`
	Window   string  `json:"window,omitempty"`
	Weekly   bool    `json:"weekly,omitempty"`
	// Argv for run: a command the fake runs, as an agent's tool call would
	// (e.g. `slop-bot ask ...`), with the fake's own environment.
	Argv []string `json:"argv,omitempty"`
	// Code for exit.
	Code int `json:"code,omitempty"`
	// Request is the id of permission's request (its Tool and its input,
	// as JSON, in Text) and permission_cancel's.
	Request string `json:"request,omitempty"`
	// On for ignore_interrupts, ignore_eof and quiet_cancel.
	On bool `json:"on,omitempty"`
	// Count for drop_submits.
	Count int `json:"count,omitempty"`
}

// Version is the version the fake reports to --version.
const Version = "1.4.2"

// Commands.
const (
	CmdTurnStart = "turn_start"
	CmdTurnEnd   = "turn_end"
	CmdToolStart = "tool_start"
	CmdToolEnd   = "tool_end"
	CmdText      = "text"
	CmdUsage     = "usage"
	CmdLimit     = "limit"
	CmdRun       = "run"
	// CmdReconnecting (rpc mode) says the turn's API can't be reached and is
	// being tried again, as Codex does.
	CmdReconnecting     = "reconnecting"
	CmdExit             = "exit"
	CmdIgnoreInterrupts = "ignore_interrupts"
	CmdIgnoreEOF        = "ignore_eof"
	// CmdWarning (rpc mode) has the driver report a Warning with Text, as
	// rpcdriver does of a harness that may have changed under it.
	CmdWarning = "warning"
	// CmdPermission (rpc mode) asks permission, mid-turn, for a tool call;
	// the answer comes back as a RepPermission. CmdPermissionCancel
	// withdraws the request.
	CmdPermission       = "permission"
	CmdPermissionCancel = "permission_cancel"
	// CmdStep (TUI mode) runs the step hook, before a model call: where a
	// TUI harness takes injected messages mid-turn (agy's PreInvocation).
	CmdStep = "step"
	// CmdDropSubmits (TUI mode) ignores the next Count submit keys, as a
	// harness still handling a paste swallows an Enter.
	CmdDropSubmits = "drop_submits"
	// CmdQuietCancel (TUI mode) makes a cancel run no hook, as agy's
	// doesn't: only the screen shows it.
	CmdQuietCancel = "quiet_cancel"
	// CmdIgnoreHangup (TUI mode) makes the fake survive SIGHUP, as a TUI
	// that misses its terminal closing would.
	CmdIgnoreHangup = "ignore_hangup"
	// CmdHook (TUI mode) runs the hook named Text, which the fake's profile
	// doesn't know: a hook a newer harness added.
	CmdHook = "hook"
	// CmdFooter (TUI mode) draws Text in place of the busy or idle footer,
	// as a harness that changed its footer would; "" restores it.
	CmdFooter = "footer"
)

// Report is what the fake tells the test.
type Report struct {
	Files []harness.File `json:"files,omitempty"`
	Rep   string         `json:"rep"`
	// ID is the conversation id, on started.
	ID string `json:"id,omitempty"`
	// Resumed is set on started when the fake was asked to resume ID.
	Resumed bool `json:"resumed,omitempty"`
	// TUI is set on started when the fake runs in TUI mode.
	TUI bool `json:"tui,omitempty"`
	// Text and From of a received user message, or a paste's text; MidTurn
	// says it came while a turn ran.
	Text    string `json:"text,omitempty"`
	From    string `json:"from,omitempty"`
	MidTurn bool   `json:"mid_turn,omitempty"`
	// Via is how a user message arrived in TUI mode: ViaKeys or ViaHook.
	Via string `json:"via,omitempty"`
	// Key is a key report's key; Dropped says the fake ignored it.
	Key     string `json:"key,omitempty"`
	Dropped bool   `json:"dropped,omitempty"`
	// Event and Reply are a hook's event and the reply it read back.
	Event string `json:"event,omitempty"`
	Reply string `json:"reply,omitempty"`
	// Code, Stdout and Stderr of a run.
	Code   int    `json:"code,omitempty"`
	Stdout string `json:"stdout,omitempty"`
	Stderr string `json:"stderr,omitempty"`
	// Ack echoes the command a report acknowledges.
	Ack string `json:"ack,omitempty"`
	// Err is set when a command or hook failed.
	Err string `json:"err,omitempty"`
	// Allow is a permission answer's (RepPermission, ID its request's).
	Allow bool `json:"allow,omitempty"`
}

// Reports.
const (
	RepStarted     = "started"
	RepUser        = "user"
	RepInterrupt   = "interrupt"
	RepStdinClosed = "stdin_closed"
	RepRan         = "ran"
	RepAck         = "ack"
	// RepPermission is a permission answer: its ID, Allow, and the
	// reason in Text.
	RepPermission = "permission"
	// TUI mode: what the terminal delivered, each hook's reply, and a quit.
	RepPaste = "paste"
	RepKey   = "key"
	RepHook  = "hook"
	RepQuit  = "quit"
	// RepExiting is the TUI mode's last report, with its exit Code and why
	// in Text. The Session keeps it for its errors rather than passing it
	// on, so it never comes between the reports a test expects.
	RepExiting = "exiting"
)

// TUIQuit is the line that quits the TUI mode, as /exit quits Claude Code's:
// how a person hands an attached agent back.
const TUIQuit = "/quit"

// How a user message arrived, in TUI mode.
const (
	ViaKeys = "keys"
	ViaHook = "hook"
)

// Hook events the TUI mode runs, through EnvHookCmd.
const (
	HookSessionStart = "session_start"
	HookPromptSubmit = "prompt_submit"
	HookTurnStart    = "turn_start"
	HookTurnEnd      = "turn_end"
	HookToolStart    = "tool_start"
	HookToolEnd      = "tool_end"
	HookText         = "text"
	HookUsage        = "usage"
	HookStep         = "step"
)

// HookPayload is what the TUI mode passes a hook on stdin.
type HookPayload struct {
	ConversationID string `json:"conversation_id"`
	Resumed        bool   `json:"resumed,omitempty"`
	Prompt         string `json:"prompt,omitempty"`
	Tool           string `json:"tool,omitempty"`
	Text           string `json:"text,omitempty"`
	Outcome        string `json:"outcome,omitempty"`
	Input          int64  `json:"input,omitempty"`
	Output         int64  `json:"output,omitempty"`
}

// HookReply is what a hook answers on stdout. Inject puts messages in front
// of the model (on step and turn_end); on turn_end, Continue keeps the turn
// going.
type HookReply struct {
	Inject   []InjectedMessage `json:"inject,omitempty"`
	Continue bool              `json:"continue,omitempty"`
	// Deny, on tool_start, refuses the call, with why. The fake only
	// reports it (RepHook's Reply).
	Deny string `json:"deny,omitempty"`
}

// InjectedMessage is one message a hook reply injects.
type InjectedMessage struct {
	From string `json:"from,omitempty"`
	Text string `json:"text"`
}

// MissingID is a conversation the fake has no record of: resuming it is
// how a test makes a resume find nothing.
const MissingID = "fake-missing"

// Environment variables the fake reads.
const (
	// EnvControl is the controller's socket. Without it the fake runs on its
	// own: every message gets one completed turn echoing it.
	EnvControl = "SLOP_BOT_FAKE_CONTROL"
	// EnvID fixes the id of a new conversation.
	EnvID = "SLOP_BOT_FAKE_ID"
	// EnvHookCmd is the TUI mode's hook command, a JSON argv. The fake
	// appends the event name, passes a HookPayload on stdin and reads a
	// HookReply from stdout. It stands in for `slop-bot hook <event>`.
	EnvHookCmd = "SLOP_BOT_FAKE_HOOK_CMD"
	// EnvTranscripts is a directory the fake keeps its transcript in, as
	// <id>.jsonl in the normalised format; unset, it keeps none.
	EnvTranscripts = "SLOP_BOT_FAKE_TRANSCRIPTS"
	// EnvNoSteer, "1", makes the rpc mode a harness that can't steer: a
	// message that arrives mid-turn is taken in when the turn ends, as the
	// next turn's, and reported then (not mid-turn).
	EnvNoSteer = "SLOP_BOT_FAKE_NO_STEER"
)
