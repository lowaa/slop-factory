package claudecode

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/rpcdriver"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// Claude Code asks the host (slop-bot, on stdio: --permission-prompt-tool
// stdio) whether a tool call may run when its own checks want a person: a
// control_request of subtype can_use_tool, answered by a control_response
// whose behavior is allow (with the input to run) or deny (with a message
// the model reads as the tool's result). control_cancel_request withdraws
// one. Without --permission-prompt-tool, -p refuses such a call outright
// (2.1.347, the protocol spike).
const (
	subtypeCanUseTool   = "can_use_tool"
	behaviorAllow       = "allow"
	behaviorDeny        = "deny"
	recordCancel        = "control_cancel_request"
	turnEndedUnanswered = "the turn ended before anyone answered"
	withdrawn           = "Claude Code withdrew the request"
)

// guardTimeout bounds one guard verdict, which runs on the decoding
// goroutine. The guard answers in milliseconds, and the pre-tool hook has
// already screened the call before Claude Code asks; this only stops a
// wedged one (a hung git) holding the session.
const guardTimeout = 30 * time.Second

// permissions is the codec's side of Claude Code's permission requests.
// Its methods run one at a time (rpcdriver.Permissions).
type permissions struct {
	// gate, when set, screens each request first: one it refuses is
	// denied with its reason, never put to a person. by is the agent it
	// screens for, and call reads Claude Code's tool into the gate's form.
	gate harness.ToolGate
	by   ident.Principal
	call func(tool, command, cwd string) *harness.Call
	// cwd is the session's: the request names none.
	cwd     string
	pending []*harness.PermissionRequest
	logger  *slog.Logger
}

// canUseTool is a can_use_tool request's body.
type canUseTool struct {
	Subtype     string          `json:"subtype"`
	ToolName    string          `json:"tool_name"`
	Input       json.RawMessage `json:"input"`
	Description string          `json:"description"`
	BlockedPath string          `json:"blocked_path"`
}

type controlResponse struct {
	Type     string              `json:"type"`
	Response controlResponseBody `json:"response"`
}

type controlResponseBody struct {
	Subtype   string             `json:"subtype"`
	RequestID string             `json:"request_id"`
	Response  permissionDecision `json:"response"`
}

type permissionDecision struct {
	Behavior     string          `json:"behavior"`
	UpdatedInput json.RawMessage `json:"updatedInput,omitempty"`
	Message      string          `json:"message,omitempty"`
}

// asked is a can_use_tool request: denied at once if the gate refuses it,
// otherwise pending until answered, withdrawn or denied by the driver.
func (p *permissions) asked(id string, req *canUseTool, w *rpcdriver.Wire) []harness.Event {
	input := req.Input
	if len(input) == 0 {
		input = json.RawMessage("{}")
	}
	if v := p.screen(req.ToolName, input); v != nil && !v.Allow {
		if err := p.write(w, id, &permissionDecision{Behavior: behaviorDeny, Message: v.Reason}); err != nil {
			p.warn("claudecode: denying a guarded permission request", "err", err)
		}
		return nil
	}
	r := &harness.PermissionRequest{ID: id, Tool: req.ToolName, Input: input, Cwd: p.cwd, Reason: reasonOf(req)}
	p.pending = append(p.pending, r)
	return []harness.Event{{Kind: harness.PermissionAsked, Tool: r.Tool, Permission: r, Pending: len(p.pending)}}
}

// screen is the gate's verdict on a request, or nil without a gate.
func (p *permissions) screen(tool string, input json.RawMessage) *harness.ToolVerdict {
	if p.gate == nil {
		return nil
	}
	var in struct {
		Command string `json:"command"`
	}
	_ = json.Unmarshal(input, &in) // a tool without one isn't a shell command
	ctx, cancel := context.WithTimeout(context.Background(), guardTimeout)
	defer cancel()
	return p.gate.Check(ctx, p.by, p.call(tool, in.Command, p.cwd))
}

// reasonOf is what Claude Code says of the call: the model's own
// description of it, and the path its checks stopped at.
func reasonOf(req *canUseTool) string {
	reason := req.Description
	if req.BlockedPath != "" {
		if reason != "" {
			reason += "; "
		}
		reason += "it needs approval for " + req.BlockedPath
	}
	return reason
}

// Answer implements rpcdriver.Permissions.
func (p *permissions) Answer(w *rpcdriver.Wire, a *harness.PermissionAnswer) ([]harness.Event, error) {
	i := slices.IndexFunc(p.pending, func(r *harness.PermissionRequest) bool { return r.ID == a.ID })
	if i < 0 {
		return nil, fmt.Errorf("%w: %s", harness.ErrNoRequest, a.ID)
	}
	r := p.pending[i]
	d, note := &permissionDecision{Behavior: behaviorAllow, UpdatedInput: r.Input}, "allowed by the user"
	if !a.Allow {
		d, note = &permissionDecision{Behavior: behaviorDeny, Message: denial(a.Reason)}, "denied by the user"
		if a.Reason != "" {
			note += ": " + a.Reason
		}
	}
	if err := p.write(w, a.ID, d); err != nil {
		return nil, err
	}
	return []harness.Event{p.close(i, note)}, nil
}

// denial is what a denied agent reads.
func denial(reason string) string {
	if reason == "" {
		return "The user denied this tool call. Try another way, or ask the user."
	}
	return "The user denied this tool call: " + reason
}

// DenyAll implements rpcdriver.Permissions.
// Pending implements rpcdriver.Permissions.
func (p *permissions) Pending() []string {
	ids := make([]string, len(p.pending))
	for i, r := range p.pending {
		ids[i] = r.ID
	}
	return ids
}

func (p *permissions) DenyAll(w *rpcdriver.Wire, reason string) []harness.Event {
	var evs []harness.Event
	for len(p.pending) > 0 {
		if err := p.write(w, p.pending[0].ID, &permissionDecision{Behavior: behaviorDeny, Message: reason}); err != nil {
			p.warn("claudecode: denying an unanswered permission request", "err", err)
		}
		evs = append(evs, p.close(0, reason))
	}
	return evs
}

// cancelled is Claude Code withdrawing request id: nothing to answer.
func (p *permissions) cancelled(id string) []harness.Event {
	i := slices.IndexFunc(p.pending, func(r *harness.PermissionRequest) bool { return r.ID == id })
	if i < 0 {
		return nil
	}
	return []harness.Event{p.close(i, withdrawn)}
}

// close drops pending request i, as note says.
func (p *permissions) close(i int, note string) harness.Event {
	r := p.pending[i]
	p.pending = slices.Delete(p.pending, i, i+1)
	return harness.Event{Kind: harness.PermissionClosed, Permission: &harness.PermissionRequest{ID: r.ID}, Text: note, Pending: len(p.pending)}
}

// warn logs msg, where the codec has a logger (a codec test may give none).
func (p *permissions) warn(msg string, args ...any) {
	if p.logger != nil {
		p.logger.Warn(msg, args...)
	}
}

func (p *permissions) write(w *rpcdriver.Wire, id string, d *permissionDecision) error {
	return rpcdriver.WriteJSON(w, controlResponse{
		Type:     "control_response",
		Response: controlResponseBody{Subtype: "success", RequestID: id, Response: *d},
	}, nil)
}
