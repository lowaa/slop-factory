package agents

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/logx"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// ErrNotPending is an answer to a permission ask that can't take one: a
// question, or a request already closed. Nothing was sent to the harness.
var ErrNotPending = errors.New("agents: the ask isn't a pending permission request")

// Notes on how a permission ask closed, for a request that closed
// without its harness saying how.
const (
	sessionEndedNote = "the session ended before anyone answered"
	restartNote      = "slop-bot restarted, and the request went with the session"
	noLongerNote     = "the request was no longer pending"
	unrecordedReason = "slop-bot couldn't put this request to the user, so it was denied"
)

// permissionEvent records what a conversation's permission event means
// for its asks, before the machine sees it: a request asked becomes an
// ask the user answers (allow, deny); one closed closes its ask. A request
// that can't be put to the user is denied, never left to hold the turn.
func (a *agent) permissionEvent(ctx context.Context, s *session, ev *harness.Event) {
	switch {
	case ev.Kind == harness.PermissionAsked && ev.Permission != nil:
		if err := a.askPermission(ctx, ev.Permission); err != nil {
			a.deps.logger.Warn("agents: putting a permission request to the user; denied", "agent", a.id, "err", err)
			a.denyUnasked(ctx, s, ev.Permission.ID)
		}
	case ev.Kind == harness.PermissionClosed && ev.Permission != nil:
		a.closePermission(ctx, ev.Permission.ID, ev.Text)
	case ev.Kind == harness.Exited:
		// The driver closes every request before its exit; this is for
		// one whose close couldn't be recorded.
		if _, err := a.deps.stores.messages.ClosePermissionAsksOf(ctx, a.id, sessionEndedNote); err != nil {
			a.deps.logger.Warn("agents: closing an ended session's permission asks", "agent", a.id, "err", err)
		}
	}
}

func (a *agent) askPermission(ctx context.Context, r *harness.PermissionRequest) error {
	// A session taken back after a restart asks again what it still has
	// pending: the ask the user may be answering is the one it had.
	if _, err := a.deps.stores.messages.OpenPermissionAsk(ctx, a.id, r.ID); err == nil {
		return nil
	}
	_, err := a.deps.stores.messages.Ask(ctx, &state.NewAsk{
		From: a.id,
		Permission: &state.Permission{
			RequestID: r.ID, Tool: r.Tool, Input: r.Input, Cwd: r.Cwd, Reason: r.Reason,
		},
		Render: func(id int64) string { return permissionQuestion(a.id, id, r) },
	})
	if err != nil {
		return err
	}
	a.deps.host.event(ctx, EventAsked, a.id, a.ticket, &api.AskedPayload{Question: "permission to run " + r.Tool})
	return nil
}

// settleAsks closes the permission asks the agent had open when the
// daemon stopped that its conversation, brought back, no longer has
// pending: every one, for a conversation resumed by id, whose requests
// went with the old session. It reports whether any closed: an agent
// that was waiting on one had its turn cut short.
func (a *agent) settleAsks(ctx context.Context, conv harness.Conversation, adopted bool) bool {
	var keep []string
	if p, ok := conv.(harness.Permitter); ok && adopted {
		keep = p.PendingPermissions()
		if len(keep) == 0 {
			keep = nil
		}
	}
	n, err := a.deps.stores.messages.ClosePermissionAsksOf(ctx, a.id, restartNote, keep...)
	if err != nil {
		a.deps.logger.Warn("agents: closing the permission asks a restart left", "agent", a.id, "err", err)
	}
	return n > 0
}

func (a *agent) denyUnasked(ctx context.Context, s *session, id string) {
	p, ok := s.conv.(harness.Permitter)
	if !ok {
		return
	}
	if err := p.AnswerPermission(ctx, &harness.PermissionAnswer{ID: id, Reason: unrecordedReason}); err != nil {
		a.deps.logger.Warn("agents: denying a permission request", "agent", a.id, "err", err)
	}
}

func (a *agent) closePermission(ctx context.Context, requestID, note string) {
	ask, err := a.deps.stores.messages.OpenPermissionAsk(ctx, a.id, requestID)
	if errors.Is(err, state.ErrNoAsk) {
		return // answered, and closed by the answer; or never asked (denyUnasked)
	}
	if err == nil {
		_, err = a.deps.stores.messages.ClosePermissionAsk(ctx, ask.ID, note)
	}
	if err != nil {
		a.deps.logger.Warn("agents: closing a permission ask", "agent", a.id, logx.RequestID, requestID, "err", err)
	}
}

// permissionQuestion is the ask the user reads: the whole call, never a
// summary, since it is what they approve.
func permissionQuestion(agent ident.AgentID, askID int64, r *harness.PermissionRequest) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Permission needed: agent %s's harness asks to run a tool call, and its turn waits on your answer.\n", agent)
	fmt.Fprintf(&b, "Tool: %s\n", visible(r.Tool, ""))
	fmt.Fprintf(&b, "Working directory: %s\n", visible(r.Cwd, ""))
	if r.Reason != "" {
		fmt.Fprintf(&b, "Reason: %s\n", visible(r.Reason, ""))
	}
	if cmd, ok := shellCommand(r.Input); ok {
		fmt.Fprintf(&b, "Command:\n%s\n", visible(cmd, "\n\t"))
	}
	fmt.Fprintf(&b, "Input:\n%s\n", visible(indentJSON(r.Input), "\n"))
	fmt.Fprintf(&b, "Answer: `slop-bot allow %d`, or `slop-bot deny %d [reason]`.", askID, askID)
	return b.String()
}

// shellCommand is the command of a shell tool's input, shown as it would
// run: the JSON quoting of the input hides what a heredoc or quotes say.
func shellCommand(input json.RawMessage) (string, bool) {
	var in struct {
		Command *string `json:"command"`
	}
	if json.Unmarshal(input, &in) != nil || in.Command == nil {
		return "", false
	}
	return *in.Command, true
}

// visible is s with what a terminal would act on rather than show
// (control characters, and format characters such as the bidi overrides)
// written as escapes, so a call can't disguise itself in the ask the user
// approves: a carriage return or an escape sequence that overwrites the
// line, text that reads in another order. keep are the controls left as
// they are: a command's newlines and tabs, the indented input's newlines.
// JSON escapes control characters but not format ones, so the input needs
// it too.
func visible(s, keep string) string {
	var b strings.Builder
	for _, r := range s {
		if (unicode.IsControl(r) || unicode.Is(unicode.Cf, r)) && !strings.ContainsRune(keep, r) {
			fmt.Fprintf(&b, "\\u{%04x}", r)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func indentJSON(input json.RawMessage) string {
	var b bytes.Buffer
	if json.Indent(&b, input, "", "  ") != nil {
		return string(input)
	}
	return b.String()
}

// AnswerPermission is `slop-bot allow` and `slop-bot deny`: the user's
// answer to permission ask askID, sent to the one request it was asked
// for. A question, a closed ask, or a request its harness no longer has
// pending (withdrawn, or its session gone) is refused, and nothing is
// sent.
func (m *Manager) AnswerPermission(ctx context.Context, p ident.Principal, askID int64, allow bool, reason string) error {
	if !p.IsUser() {
		return ErrUserOnly
	}
	ask, err := m.opts.State.Messages.GetAsk(ctx, askID)
	if err != nil {
		return err
	}
	switch {
	case ask.Permission == nil:
		return fmt.Errorf("%w: ask %d is a question: answer it with `slop-bot tell %s`", ErrNotPending, askID, ask.From)
	case ask.ClosedAt != nil:
		return fmt.Errorf("%w: ask %d is closed (%s)", ErrNotPending, askID, closedNote(ask))
	}
	agent := ident.AgentID(ask.From)
	r, ok := m.runner(agent)
	var sess *session
	if ok {
		sess = r.session()
	}
	permitter, ok := conversationPermitter(sess)
	if !ok {
		m.closeStale(ctx, ask, sessionEndedNote)
		return fmt.Errorf("%w: ask %d: agent %s's session has ended", ErrNotPending, askID, agent)
	}
	answer := &harness.PermissionAnswer{ID: ask.Permission.RequestID, Allow: allow, Reason: reason}
	if err := permitter.AnswerPermission(ctx, answer); err != nil {
		if errors.Is(err, harness.ErrNoRequest) {
			m.closeStale(ctx, ask, noLongerNote)
			return fmt.Errorf("%w: ask %d: %s", ErrNotPending, askID, noLongerNote)
		}
		return err
	}
	// Closed here too, so the answer shows at once; whichever of this and
	// the harness's close comes second changes nothing.
	note := "allowed by the user"
	if !allow {
		note = "denied by the user"
		if reason != "" {
			note += ": " + reason
		}
	}
	if _, err := m.opts.State.Messages.ClosePermissionAsk(ctx, askID, note); err != nil {
		m.opts.Logger.Warn("agents: closing an answered permission ask", "ask", askID, "err", err)
	}
	return nil
}

func conversationPermitter(s *session) (harness.Permitter, bool) {
	if s == nil {
		return nil, false
	}
	p, ok := s.conv.(harness.Permitter)
	return p, ok
}

// closeStale closes an ask whose request is gone, as note says.
func (m *Manager) closeStale(ctx context.Context, ask *state.Ask, note string) {
	if _, err := m.opts.State.Messages.ClosePermissionAsk(ctx, ask.ID, note); err != nil {
		m.opts.Logger.Warn("agents: closing a stale permission ask", "ask", ask.ID, "err", err)
	}
}

func closedNote(ask *state.Ask) string {
	if ask.ClosedNote != "" {
		return ask.ClosedNote
	}
	return "its agent ended"
}
