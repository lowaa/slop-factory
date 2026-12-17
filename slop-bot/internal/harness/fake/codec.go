package fake

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/rpcdriver"
)

// codec is the fake's protocol for rpcdriver. pending are its permission
// requests (rpcdriver.Permissions runs them one at a time with Decode).
type codec struct {
	pending []string
}

func (*codec) Open(ctx context.Context, w *rpcdriver.Wire, next func(context.Context) ([]byte, error)) (string, error) {
	if err := rpcdriver.WriteJSON(w, inMsg{Op: "hello"}, nil); err != nil {
		return "", err
	}
	for {
		line, err := next(ctx)
		if err != nil {
			return "", err
		}
		var m outMsg
		if json.Unmarshal(line, &m) != nil {
			continue
		}
		switch m.Ev {
		case "hello":
			return m.ID, nil
		case "gone":
			return "", fmt.Errorf("fake: no conversation %s: %w", m.ID, harness.ErrConversationGone)
		}
	}
}

func (*codec) Send(_ context.Context, w *rpcdriver.Wire, msg *harness.Message, _ bool) error {
	return rpcdriver.WriteJSON(w, inMsg{Op: "user", Text: msg.Text, From: msg.From.String()}, msg)
}

func (*codec) Interrupt(_ context.Context, w *rpcdriver.Wire) error {
	return rpcdriver.WriteJSON(w, inMsg{Op: "interrupt"}, nil)
}

func (c *codec) Decode(line []byte, w *rpcdriver.Wire) ([]harness.Event, error) {
	var m outMsg
	if err := json.Unmarshal(line, &m); err != nil {
		return nil, err
	}
	switch m.Ev {
	case "turn_start":
		return []harness.Event{{Kind: harness.TurnStarted}}, nil
	case "turn_end":
		// As Claude Code's codec: no request outlives its turn.
		evs := c.DenyAll(w, "the turn ended")
		return append(evs, harness.Event{Kind: harness.TurnEnded, Outcome: harness.TurnOutcome(m.Outcome)}), nil
	case "permission":
		c.pending = append(c.pending, m.ID)
		r := &harness.PermissionRequest{ID: m.ID, Tool: m.Tool, Input: json.RawMessage(m.Text), Cwd: "/fake"}
		return []harness.Event{{Kind: harness.PermissionAsked, Tool: m.Tool, Permission: r, Pending: len(c.pending)}}, nil
	case "permission_cancel":
		i := slices.Index(c.pending, m.ID)
		if i < 0 {
			return nil, nil
		}
		return []harness.Event{c.close(i, "withdrawn")}, nil
	case "tool_start":
		return []harness.Event{{Kind: harness.ToolStarted, Tool: m.Tool}}, nil
	case "tool_end":
		return []harness.Event{{Kind: harness.ToolEnded, Tool: m.Tool}}, nil
	case "text":
		return []harness.Event{{Kind: harness.Text, Text: m.Text}}, nil
	case "limit":
		l := &harness.Limit{Window: m.Window, UsedPercent: m.Used}
		if m.ResetsAt != 0 {
			l.ResetsAt = time.Unix(m.ResetsAt, 0).UTC()
		}
		return []harness.Event{{Kind: harness.LimitReport, Limit: l}}, nil
	case "warning":
		return []harness.Event{{Kind: harness.Warning, Text: m.Text}}, nil
	case "usage":
		return []harness.Event{{Kind: harness.UsageReport, Usage: &harness.Usage{InputTokens: m.Input, OutputTokens: m.Output}}}, nil
	default:
		return nil, fmt.Errorf("fake: unknown event %q", m.Ev)
	}
}

// Answer implements rpcdriver.Permissions.
func (c *codec) Answer(w *rpcdriver.Wire, a *harness.PermissionAnswer) ([]harness.Event, error) {
	i := slices.Index(c.pending, a.ID)
	if i < 0 {
		return nil, harness.ErrNoRequest
	}
	if err := rpcdriver.WriteJSON(w, inMsg{Op: "permission", ID: a.ID, Allow: a.Allow, Text: a.Reason}, nil); err != nil {
		return nil, err
	}
	return []harness.Event{c.close(i, "answered")}, nil
}

// DenyAll implements rpcdriver.Permissions.
func (c *codec) DenyAll(w *rpcdriver.Wire, reason string) []harness.Event {
	var evs []harness.Event
	for len(c.pending) > 0 {
		_ = rpcdriver.WriteJSON(w, inMsg{Op: "permission", ID: c.pending[0], Text: reason}, nil)
		evs = append(evs, c.close(0, reason))
	}
	return evs
}

func (c *codec) close(i int, note string) harness.Event {
	id := c.pending[i]
	c.pending = slices.Delete(c.pending, i, i+1)
	return harness.Event{Kind: harness.PermissionClosed, Permission: &harness.PermissionRequest{ID: id}, Text: note, Pending: len(c.pending)}
}
