// Package tuidriver is the shared kit behind every TUI harness driver
// (agy/tui, and any later */tui): it runs the harness's own TUI in a
// SessionHost (tmux) and maps it, through a per-harness Profile, onto
// harness.Conversation.
//
// What it knows comes from the harness's hooks first, through a HookHub;
// from screen markers, polled, where a hook is missing (agy fires none on
// cancel); and from pane death for the exit. It types into the TUI only
// when it must: a message goes in through a hook reply where the profile
// can inject one, and otherwise as a short pointer, pasted while the
// harness is idle and never while a person is attached.
//
// The kit owns the harness.Conversation contract, as rpcdriver does: it
// brackets the turns its hooks and the screen report, queues the events
// so no hook's answer waits on the consumer, and refuses Send and
// Interrupt once a Stop has begun.
package tuidriver

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/versions"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// Driver is the driver name every TUI implementation registers under.
const Driver = "tui"

// Profile is everything the kit needs to know about one harness's TUI.
type Profile struct {
	// Harness is the harness's name, e.g. "agy".
	Harness string
	// Command is the TUI's launch: a new conversation, or resume's when it
	// is non-nil. Env is the complete environment.
	Command func(ws *harness.Workspace, resume *harness.ConversationRef) (*harness.LaunchSpec, error)
	// InstallHooks makes the session run hook (argv, the event name
	// appended) for each hook event, session-only: through spec's flags or
	// environment, or files in the workspace, never the user's own config.
	InstallHooks func(ws *harness.Workspace, spec *harness.LaunchSpec, hook []string) error
	// SubmitKey and CancelKey are tmux key names, e.g. "Enter", "Escape".
	SubmitKey string
	CancelKey string
	Markers   *Markers
	// Quit is what ends the session cleanly when the harness is idle.
	Quit []Input
	// ParseHook reads one hook invocation's payload.
	ParseHook func(event string, payload []byte) (*HookCall, error)
	// Reply is the JSON the harness reads back from a hook, carrying the
	// messages to inject, if any. It is called for every hook, because some
	// harnesses read a missing answer as a refusal (agy's PreToolUse).
	Reply func(call *HookCall, inject []*harness.Message) ([]byte, error)
	// Injects means some hook replies can carry messages to the model (see
	// HookCall.Inject).
	Injects bool
	// Deny, optional, is the reply that refuses the tool call a hook asks
	// about (HookCall.Tool), with the reason the model is given. With it,
	// the kit puts such calls to its Gate.
	Deny func(reason string) []byte
	// Default is the reply when slop-bot's daemon can't answer: what the
	// harness does on its own (agy's PreToolUse must allow explicitly).
	Default func(event string) []byte
	// VersionArgs, optional, makes the binary print its version (agy's
	// --version). Each session's start runs it, while the harness starts, to
	// check the version against Tested; a profile without it isn't checked.
	VersionArgs []string
	// Tested is the harness's tested range (its Descriptor.Tested).
	Tested versions.Range
	// Rendered says whether a paste of text shows on screen, given the
	// screen before it and now. nil is the default: text appears more often
	// than it did before (the same pointer may still be on screen from an
	// earlier delivery), ignoring whitespace, which line wrapping inserts.
	Rendered func(before, after, text string) bool
}

// Markers recognise the harness's state on screen. They are the fallback
// for what its hooks don't say.
type Markers struct {
	// Busy and Idle match while a turn runs, and at an idle prompt.
	Busy *regexp.Regexp
	Idle *regexp.Regexp
	// Interrupted, optional, matches once a turn was cancelled.
	Interrupted *regexp.Regexp
	// Gone, optional, matches the screen of a resume that found no
	// conversation, for a harness that says so and carries on in a new one.
	Gone *regexp.Regexp
}

// Input is one step of a key sequence: text typed literally, then keys.
type Input struct {
	Text string
	Keys []string
}

// InjectPoint is where a hook's reply can put a message in front of the
// model.
type InjectPoint int

const (
	// InjectNone: the reply can't carry a message.
	InjectNone InjectPoint = iota
	// InjectMidTurn: the model reads it before its next step (agy's
	// PreInvocation injectSteps).
	InjectMidTurn
	// InjectTurnEnd: the turn is ending, and a reply with a message keeps it
	// going (agy's Stop continue). The kit then drops the hook's TurnEnded.
	InjectTurnEnd
)

// HookCall is one hook invocation, as the profile reads it.
type HookCall struct {
	// Event is the hook's event name.
	Event string
	// ConversationID is the harness's id, where the payload has one.
	ConversationID string
	// Events are what the hook says happened. Ready means the session can
	// take a message; TurnStarted and TurnEnded bracket a turn. Until Ready,
	// only Ready counts: work before it is the harness's own start-up (agy
	// names a new conversation only once it has run a prompt, so its profile
	// launches with one), and no part of the conversation the core drives.
	Events []harness.Event
	// Submitted means the harness took a prompt: the confirmation a pasted
	// pointer waits for.
	Submitted bool
	Inject    InjectPoint
	// Tool is the tool call a pre-tool hook asks about, in the gate's
	// canonical form (the profile reads its harness's names into it),
	// which the reply can refuse (Profile.Deny).
	Tool *harness.Call
}

// Offline is the reply to a hook slop-bot's daemon couldn't take: the
// profile's Default, but a tool call gate refuses is refused, so that the
// daemon being away never waves through what it would have stopped. The
// gate is asked as the zero Principal: there is no daemon to say who the
// caller is.
func (p *Profile) Offline(ctx context.Context, event string, payload []byte, gate harness.ToolGate) ([]byte, error) {
	if p.ParseHook == nil || p.Default == nil {
		return nil, fmt.Errorf("tuidriver: %s's profile has no offline reply", p.Harness)
	}
	call, err := p.ParseHook(event, payload)
	if err == nil && call.Tool != nil && p.Deny != nil && gate != nil {
		if v := gate.Check(ctx, ident.Principal{}, call.Tool); !v.Allow {
			return p.Deny(v.Reason), nil
		}
	}
	return p.Default(event), nil
}

// HookHub routes the hooks a harness runs (`slop-bot hook <event>`) to the
// conversation whose session ran them. The daemon implements it.
type HookHub interface {
	// Route sends session's hook invocations to h until unroute is called.
	Route(session string, h HookHandler) (unroute func(), err error)
	// Command is the argv the session's harness runs for a hook, before the
	// event name.
	Command(session string) []string
}

// HookHandler answers one hook invocation: its event name and the JSON
// payload the harness passed, and the JSON reply the harness reads back.
type HookHandler func(ctx context.Context, event string, payload []byte) ([]byte, error)

func (p *Profile) rendered(before, after, text string) bool {
	if p.Rendered != nil {
		return p.Rendered(before, after, text)
	}
	t := stripSpace(text)
	return strings.Count(stripSpace(after), t) > strings.Count(stripSpace(before), t)
}

func stripSpace(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
}

type screenState int

const (
	screenUnknown screenState = iota
	screenIdle
	screenBusy
)

func (m *Markers) classify(screen string) screenState {
	busy, idle := m.Busy.MatchString(screen), m.Idle.MatchString(screen)
	switch {
	case busy && !idle:
		return screenBusy
	case idle && !busy:
		return screenIdle
	}
	return screenUnknown
}

// gone is the line saying a resume found no conversation, or "".
func (m *Markers) gone(screen string) string {
	if m.Gone == nil {
		return ""
	}
	return m.Gone.FindString(screen)
}

func (m *Markers) interrupted(screen string) bool {
	return m.Interrupted != nil && m.Interrupted.MatchString(screen)
}
