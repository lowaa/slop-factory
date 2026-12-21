package codex

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/codex/protocol"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/rpcdriver"
)

var _ rpcdriver.Permissions = (*codec)(nil)

// A non-permissive agent runs in Codex's sandbox under "on-request"
// (threadParams): Codex asks only to go beyond it, and each such request
// is put to the user (harness.PermissionAsked), after the merge guard.

const (
	// withdrawn is how a request Codex resolved itself closed.
	withdrawn = "Codex withdrew the request"
	// turnEnded is how one the turn's end left unanswered closed.
	turnEnded = "the turn ended before anyone answered"
	// deniedByUser is what a denied agent reads, before the user's reason.
	deniedByUser = "The user denied this request"
	// turnWide warns of the one grant that outlasts its request.
	turnWide = "if allowed, it holds for the rest of this turn, and the merge guard doesn't see the commands that use it"
)

// ask is a request put to the user, awaiting their answer.
type ask struct {
	// Msg is Codex's request, which its answer is made from.
	Msg *message `json:"msg"`
	// Thread and Turn are who asked: where a denial's reason may go.
	Thread  string                     `json:"thread,omitempty"`
	Turn    string                     `json:"turn,omitempty"`
	Request *harness.PermissionRequest `json:"request"`
}

// asksUser says m is a request for the user to decide.
func (c *codec) asksUser(m *message) bool {
	if c.opts.permissive || m.ID == nil {
		return false
	}
	switch m.Method {
	case protocol.MethodItemCommandExecutionRequestApproval, protocol.MethodExecCommandApproval,
		protocol.MethodItemFileChangeRequestApproval, protocol.MethodApplyPatchApproval,
		protocol.MethodItemPermissionsRequestApproval:
		return true
	}
	return false
}

// putToUser asks the user about m, or refuses it at once: a merge the guard
// refuses, a request the user can't be shown whole, or one with no running
// turn to wait in. The guard runs on this goroutine, unlike a permissive
// agent's checks: requests are rare here, and the ask is an event, which
// only Decode can report.
func (c *codec) putToUser(w *rpcdriver.Wire, m *message) ([]harness.Event, error) {
	var refused *screened
	if c.guarded(m) {
		if s := c.screen(m); !s.verdict.Allow {
			refused = s
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if refused != nil {
		return nil, c.answer(w, m, refused)
	}
	a, err := c.askOf(m)
	if err == nil && (c.turnID == "" || c.interrupted) {
		err = errors.New("no turn is running")
	}
	if err != nil {
		c.opts.logger.Warn("codex: a request that can't be put to the user; declined", "method", m.Method, "err", err)
		return nil, c.refuse(w, m, "slop-bot couldn't put this request to the user, so it was denied")
	}
	c.asks = append(c.asks, a)
	return []harness.Event{c.asked(a, len(c.asks))}, nil
}

func (c *codec) asked(a *ask, pending int) harness.Event {
	return harness.Event{Kind: harness.PermissionAsked, Tool: a.Request.Tool, Permission: a.Request, Pending: pending}
}

// approvalScope is what the approval requests' params share; the legacy
// ones name a conversation and a call where the others name a thread and
// an item.
type approvalScope struct {
	ThreadID       string `json:"threadId"`
	TurnID         string `json:"turnId"`
	ItemID         string `json:"itemId"`
	ConversationID string `json:"conversationId"`
	CallID         string `json:"callId"`
	Cwd            string `json:"cwd"`
	Reason         string `json:"reason"`
	GrantRoot      string `json:"grantRoot"`
}

// askOf reads m into what the user is shown. mu is held.
func (c *codec) askOf(m *message) (*ask, error) {
	var p approvalScope
	if err := decodeParams(m, &p); err != nil {
		return nil, err
	}
	if p.GrantRoot != "" {
		// An allow covers one request, and this asks for the session.
		return nil, fmt.Errorf("it asks for write access to %s for the whole session", p.GrantRoot)
	}
	item := cmp.Or(p.ItemID, p.CallID)
	r := &harness.PermissionRequest{
		// Codex numbers its requests from 0 in each process, so the item
		// keeps an ask from being taken for a resumed session's.
		ID:    string(m.ID) + ":" + item,
		Input: m.Params, Cwd: cmp.Or(p.Cwd, c.opts.cwd), Reason: p.Reason,
	}
	switch m.Method {
	case protocol.MethodItemCommandExecutionRequestApproval, protocol.MethodExecCommandApproval:
		if _, err := commandOf(m); err != nil {
			return nil, err
		}
		r.Tool = shellTool
	case protocol.MethodItemPermissionsRequestApproval:
		r.Tool = "request_permissions"
		if r.Reason != "" {
			r.Reason += "; "
		}
		r.Reason += turnWide
	case protocol.MethodApplyPatchApproval:
		r.Tool = patchTool
	case protocol.MethodItemFileChangeRequestApproval:
		// The request only names the item; the item says what it changes.
		changes := c.changes[item]
		if len(changes) == 0 {
			return nil, fmt.Errorf("file change %q wasn't described", item)
		}
		input, err := json.Marshal(map[string]any{"changes": changes})
		if err != nil {
			return nil, err
		}
		r.Tool, r.Input = patchTool, input
	}
	return &ask{Msg: m, Thread: cmp.Or(p.ThreadID, p.ConversationID), Turn: p.TurnID, Request: r}, nil
}

// noteChanges keeps what a file change starting would write, any thread's,
// for the approval request that only names it. mu is held.
func (c *codec) noteChanges(m *message) {
	if c.opts.permissive || m.Method != protocol.MethodItemStarted {
		return
	}
	var n itemNotification
	if json.Unmarshal(m.Params, &n) == nil && len(n.Item.Changes) > 0 {
		c.changes[n.Item.ID] = n.Item.Changes
	}
}

// patchTool is Codex's file-editing tool.
const patchTool = "apply_patch"

// Answer implements rpcdriver.Permissions.
func (c *codec) Answer(w *rpcdriver.Wire, an *harness.PermissionAnswer) ([]harness.Event, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	i := slices.IndexFunc(c.asks, func(a *ask) bool { return a.Request.ID == an.ID })
	if i < 0 {
		return nil, fmt.Errorf("%w: %s", harness.ErrNoRequest, an.ID)
	}
	a := c.asks[i]
	if an.Allow {
		result, err := approval(a.Msg)
		if err == nil {
			err = c.reply(w, a.Msg, result)
		}
		if err != nil {
			return nil, err
		}
		return []harness.Event{c.closeAsk(i, "allowed by the user")}, nil
	}
	note, reason := "denied by the user", deniedByUser+"."
	if an.Reason != "" {
		note += ": " + an.Reason
		reason = deniedByUser + ": " + an.Reason
	}
	s := &screened{verdict: &harness.ToolVerdict{Reason: reason}, thread: a.Thread, turnID: a.Turn}
	if err := c.answer(w, a.Msg, s); err != nil {
		return nil, err
	}
	return []harness.Event{c.closeAsk(i, note)}, nil
}

// DenyAll implements rpcdriver.Permissions. The session is going, so the
// reason isn't steered in: that would leave the denial waiting on Codex.
func (c *codec) DenyAll(w *rpcdriver.Wire, reason string) []harness.Event {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.denyAll(w, reason)
}

// denyAll refuses every request pending and closes it. mu is held.
func (c *codec) denyAll(w *rpcdriver.Wire, reason string) []harness.Event {
	var evs []harness.Event
	for len(c.asks) > 0 {
		if err := c.refuse(w, c.asks[0].Msg, reason); err != nil {
			c.opts.logger.Warn("codex: denying an unanswered request", "err", err)
		}
		evs = append(evs, c.closeAsk(0, reason))
	}
	return evs
}

// Pending implements rpcdriver.Permissions.
func (c *codec) Pending() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	ids := make([]string, len(c.asks))
	for i, a := range c.asks {
		ids[i] = a.Request.ID
	}
	return ids
}

// resolved is Codex saying a request needs no answer any more: one it was
// given, or one an interrupt withdrew. mu is held.
func (c *codec) resolved(params json.RawMessage) ([]harness.Event, error) {
	var n struct {
		RequestID json.RawMessage `json:"requestId"`
	}
	if err := json.Unmarshal(params, &n); err != nil {
		return nil, err
	}
	i := slices.IndexFunc(c.asks, func(a *ask) bool { return bytes.Equal(a.Msg.ID, n.RequestID) })
	if i < 0 {
		return nil, nil
	}
	return []harness.Event{c.closeAsk(i, withdrawn)}, nil
}

// closeAsk drops pending ask i, as note says. mu is held.
func (c *codec) closeAsk(i int, note string) harness.Event {
	id := c.asks[i].Request.ID
	c.asks = slices.Delete(c.asks, i, i+1)
	return harness.Event{Kind: harness.PermissionClosed, Permission: &harness.PermissionRequest{ID: id}, Text: note, Pending: len(c.asks)}
}
