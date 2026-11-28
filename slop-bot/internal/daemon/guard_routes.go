package daemon

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/tuidriver"
	"github.com/lowaa/slop-factory/slop-bot/internal/ident"
	"github.com/lowaa/slop-factory/slop-bot/internal/mergeguard"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

// eventAppender records an event.
type eventAppender interface {
	Append(ctx context.Context, e *state.NewEvent) (int64, error)
}

// toolGuard is the merge guard with its refusals recorded: for `slop-bot
// hook pre-tool` and a TUI harness's pre-tool hook (relayed by `slop-bot
// hook tui`), where the caller is the request's, and for Codex's
// approvals, asked in-process for the agent the codec runs. It implements
// codex.Guard.
type toolGuard struct {
	guard  *mergeguard.Guard
	events eventAppender
	logger *slog.Logger
}

// Check is the guard's verdict on a tool call by by.
func (g *toolGuard) Check(ctx context.Context, by ident.Principal, call *mergeguard.Call) *mergeguard.Verdict {
	v := g.guard.Check(ctx, by, call)
	if !v.Allow {
		payload, _ := json.Marshal(&api.MergeRefusedPayload{Kind: string(v.Finding.Kind), Detail: v.Finding.Detail})
		if _, err := g.events.Append(ctx, &state.NewEvent{
			Type: state.EventType(api.EventMergeRefused), Agent: by.Agent, Ticket: by.Ticket, Payload: payload,
		}); err != nil {
			g.logger.Warn("daemon: recording a refused merge", "err", err)
		}
	}
	return v
}

// tui is the TUI kit's Guard: the merge guard, as for any harness.
func (g *toolGuard) tui(ctx context.Context, call *tuidriver.ToolCall) string {
	v := g.Check(ctx, control.PrincipalFrom(ctx), &mergeguard.Call{Tool: call.Name, Command: call.Command, Cwd: call.Cwd})
	if v.Allow {
		return ""
	}
	return v.Reason
}

// preTool is the guard's verdict on one of the calling agent's tool calls.
func (g *toolGuard) preTool(r *control.Request, in *api.PreTool) (*api.PreToolVerdict, error) {
	v := g.Check(r.Context(), r.By, &mergeguard.Call{Tool: in.Tool, Command: in.Command, Cwd: in.Cwd})
	out := &api.PreToolVerdict{Allow: v.Allow, Reason: v.Reason}
	if v.Finding != nil {
		out.Merge = string(v.Finding.Kind)
	}
	return out, nil
}
