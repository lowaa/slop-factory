package claudecode

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/transcript"
)

// A follow reads the transcript as it grows (store.Follower).
var _ transcript.Streamer = (*TranscriptReader)(nil)

// Transcripts is Features' Transcripts.
func (h *Harness) Transcripts() transcript.Reader {
	return &TranscriptReader{Environ: h.Environment()}
}

// TranscriptReader reads Claude Code's session JSONL,
// $CLAUDE_CONFIG_DIR/projects/<cwd with / and . as ->/<session id>.jsonl
// (else under ~/.claude). Programmatic and TUI sessions write the same
// file, so one transcript covers a conversation across attaches.
type TranscriptReader struct {
	Environ func() []string
}

// Locate implements transcript.Reader. It finds the session by id in any
// project directory, rather than by re-deriving the cwd's encoding.
func (r *TranscriptReader) Locate(id string) (string, error) {
	dir, err := transcript.HarnessDir(r.Environ(), "CLAUDE_CONFIG_DIR", ".claude")
	if err != nil {
		return "", err
	}
	return transcript.Find(id, func(id string) string { return filepath.Join(dir, "projects", "*", id+".jsonl") })
}

type transcriptLine struct {
	Type        string `json:"type"`
	Timestamp   string `json:"timestamp"`
	IsSidechain bool   `json:"isSidechain"`
	IsMeta      bool   `json:"isMeta"`
	Message     struct {
		ID      string          `json:"id"`
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
		Usage   *struct {
			InputTokens              int64 `json:"input_tokens"`
			OutputTokens             int64 `json:"output_tokens"`
			CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
			CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
		} `json:"usage"`
	} `json:"message"`
}

type contentBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

// Parse implements transcript.Reader. Only user and assistant lines are the
// conversation; the rest (attachments, API request records, cost state)
// are Claude Code's bookkeeping. One API message is split over several
// assistant lines, one per content block, each repeating the message's
// usage, so usage is counted once per message id.
func (r *TranscriptReader) Parse(data []byte) ([]transcript.Entry, error) {
	return transcript.ParseLines(r.NewParser(), data), nil
}

// NewParser implements transcript.Streamer.
func (r *TranscriptReader) NewParser() transcript.LineParser {
	return &lineParser{}
}

// lineParser keeps the tool calls' names, for their results, and the
// messages whose usage it has counted.
type lineParser struct {
	tools   history[string]
	counted history[bool]
}

// Fork implements transcript.LineParser.
func (p *lineParser) Fork() transcript.LineParser {
	return &lineParser{tools: p.tools.fork(), counted: p.counted.fork()}
}

// history is a map that forks without copying: what was set before a fork
// is shared and never written again. A session can have tens of thousands
// of calls, and a seek index forks it hundreds of times.
type history[V any] struct {
	shared []map[string]V
	own    map[string]V
}

func (h *history[V]) set(k string, v V) {
	if h.own == nil {
		h.own = map[string]V{}
	}
	h.own[k] = v
}

// get is the latest value set for k. The newest is searched first: a
// result nearly always follows its call closely.
func (h *history[V]) get(k string) V {
	if v, ok := h.own[k]; ok {
		return v
	}
	for _, m := range slices.Backward(h.shared) {
		if v, ok := m[k]; ok {
			return v
		}
	}
	var none V
	return none
}

func (h *history[V]) fork() history[V] {
	if len(h.own) > 0 {
		h.shared, h.own = append(h.shared, h.own), nil
	}
	// Clipped, so neither side's next append lands in the other's.
	h.shared = slices.Clip(h.shared)
	return history[V]{shared: h.shared}
}

func (p *lineParser) Line(raw []byte) []transcript.Entry {
	var l transcriptLine
	if json.Unmarshal(raw, &l) != nil {
		return nil
	}
	// Sub-agents' lines and Claude Code's own injected notes aren't the
	// agent's conversation.
	if l.IsSidechain || l.IsMeta || (l.Type != "user" && l.Type != "assistant") {
		return nil
	}
	var out []transcript.Entry
	at := transcript.ParseTime(l.Timestamp)
	blocks := contentBlocks(l.Message.Content)
	for i := range blocks {
		if e, ok := claudeEntry(l.Type, at, &blocks[i], &p.tools); ok {
			out = append(out, e)
		}
	}
	if u := l.Message.Usage; l.Type == "assistant" && u != nil && l.Message.ID != "" && !p.counted.get(l.Message.ID) {
		p.counted.set(l.Message.ID, true)
		out = append(out, transcript.Entry{At: at, Kind: transcript.UsageKind, Usage: &transcript.Usage{
			Input: u.InputTokens, Output: u.OutputTokens, CacheRead: u.CacheReadInputTokens, CacheWrite: u.CacheCreationInputTokens,
		}})
	}
	return out
}

// contentBlocks reads a message's content, which is a plain string for a
// typed prompt and a list of blocks otherwise.
func contentBlocks(raw json.RawMessage) []contentBlock {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return []contentBlock{{Type: "text", Text: s}}
	}
	var blocks []contentBlock
	_ = json.Unmarshal(raw, &blocks)
	return blocks
}

func claudeEntry(role string, at time.Time, b *contentBlock, tools *history[string]) (transcript.Entry, bool) {
	switch b.Type {
	case "text":
		if strings.TrimSpace(b.Text) == "" {
			return transcript.Entry{}, false
		}
		kind := transcript.Assistant
		if role == "user" {
			kind = transcript.User
		}
		return transcript.Entry{At: at, Kind: kind, Text: b.Text}, true
	case "tool_use":
		tools.set(b.ID, b.Name)
		return transcript.Entry{At: at, Kind: transcript.ToolCall, Tool: b.Name, CallID: b.ID, Text: transcript.ToolInput(b.Input)}, true
	case "tool_result":
		return transcript.Entry{At: at, Kind: transcript.ToolResult, Tool: tools.get(b.ToolUseID), CallID: b.ToolUseID,
			Text: resultText(b.Content), IsError: b.IsError}, true
	}
	// thinking (its text is not kept), images, and anything newer.
	return transcript.Entry{}, false
}

// resultText is a tool result's text, which is a string or a list of text
// blocks.
func resultText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []contentBlock
	_ = json.Unmarshal(raw, &blocks)
	var parts []string
	for _, b := range blocks {
		if b.Type == "text" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}
