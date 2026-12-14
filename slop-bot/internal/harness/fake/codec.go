package fake

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/rpcdriver"
)

// codec is the fake's protocol for rpcdriver.
type codec struct{}

func (codec) Open(ctx context.Context, w *rpcdriver.Wire, next func(context.Context) ([]byte, error)) (string, error) {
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

func (codec) Send(_ context.Context, w *rpcdriver.Wire, msg *harness.Message, _ bool) error {
	return rpcdriver.WriteJSON(w, inMsg{Op: "user", Text: msg.Text, From: msg.From.String()}, msg)
}

func (codec) Interrupt(_ context.Context, w *rpcdriver.Wire) error {
	return rpcdriver.WriteJSON(w, inMsg{Op: "interrupt"}, nil)
}

func (codec) Decode(line []byte, _ *rpcdriver.Wire) ([]harness.Event, error) {
	var m outMsg
	if err := json.Unmarshal(line, &m); err != nil {
		return nil, err
	}
	switch m.Ev {
	case "turn_start":
		return []harness.Event{{Kind: harness.TurnStarted}}, nil
	case "turn_end":
		return []harness.Event{{Kind: harness.TurnEnded, Outcome: harness.TurnOutcome(m.Outcome)}}, nil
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
