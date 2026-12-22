package pi

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/transcript"
)

// A follow reads the transcript as it grows (store.Follower).
var _ transcript.Streamer = (*TranscriptReader)(nil)

// Transcripts is Features' Transcripts.
func (h *Harness) Transcripts() transcript.Reader {
	return &TranscriptReader{Environ: h.Environment(), AgentDir: h.AgentDir}
}

// TranscriptReader reads pi's session JSONL,
// <agent dir>/sessions/--<cwd>--/<time>_<session id>.jsonl, where the agent
// dir is $PI_CODING_AGENT_DIR, else ~/.pi/agent.
type TranscriptReader struct {
	Environ func() []string
	// AgentDir overrides the environment's, as Harness.AgentDir does.
	AgentDir string
}

// Locate implements transcript.Reader.
func (r *TranscriptReader) Locate(id string) (string, error) {
	dir := r.AgentDir
	if dir == "" {
		var err error
		if dir, err = transcript.HarnessDir(r.Environ(), "PI_CODING_AGENT_DIR", filepath.Join(".pi", "agent")); err != nil {
			return "", err
		}
	}
	return transcript.Find(id, func(id string) string { return filepath.Join(dir, "sessions", "*", "*_"+id+".jsonl") })
}

type sessionLine struct {
	Type       string          `json:"type"`
	Timestamp  string          `json:"timestamp"`
	Message    sessionMessage  `json:"message"`
	CustomType string          `json:"customType"`
	Data       json.RawMessage `json:"data"`
}

// turnStats is the data of pi's custom "turn-stats" line, written after
// each model request with what answered and how fast.
type turnStats struct {
	FinishedAt      int64    `json:"finishedAt"`
	DurationMs      float64  `json:"durationMs"`
	TTFTMs          float64  `json:"ttftMs"`
	DecodeRate      float64  `json:"decodeRate"`
	PrefillRate     float64  `json:"prefillRate"`
	PrefillMs       float64  `json:"prefillMs"`
	DecodeMs        float64  `json:"decodeMs"`
	CacheHitPercent float64  `json:"cacheHitPercent"`
	Tokens          int64    `json:"tokens"`
	PromptTokens    int64    `json:"promptTokens"`
	CachedTokens    int64    `json:"cachedTokens"`
	ComputedTokens  int64    `json:"computedTokens"`
	ReasoningTokens int64    `json:"reasoningTokens"`
	Models          []string `json:"models"`
	Backends        []string `json:"backends"`
	Streamed        bool     `json:"streamed"`
}

type sessionMessage struct {
	Role       string          `json:"role"`
	Content    json.RawMessage `json:"content"`
	ToolCallID string          `json:"toolCallId"`
	ToolName   string          `json:"toolName"`
	IsError    bool            `json:"isError"`
	Usage      *struct {
		Input      int64 `json:"input"`
		Output     int64 `json:"output"`
		CacheRead  int64 `json:"cacheRead"`
		CacheWrite int64 `json:"cacheWrite"`
	} `json:"usage"`
}

type piBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// Parse implements transcript.Reader: the message lines, by role, plus
// pi's turn-stats lines. The system prompt, model and thinking-level
// changes are settings, not conversation.
func (r *TranscriptReader) Parse(data []byte) ([]transcript.Entry, error) {
	return transcript.ParseEach(data, sessionEntries)
}

// NewParser implements transcript.Streamer: each line stands alone.
func (r *TranscriptReader) NewParser() transcript.LineParser {
	return transcript.LineFunc(sessionEntries)
}

func sessionEntries(raw []byte) []transcript.Entry {
	var l sessionLine
	if json.Unmarshal(raw, &l) != nil {
		return nil
	}
	if l.Type == "custom" {
		if l.CustomType == "turn-stats" {
			return turnStatsEntries(&l)
		}
		return nil
	}
	if l.Type != "message" {
		return nil
	}
	at := transcript.ParseTime(l.Timestamp)
	m := &l.Message
	blocks := piBlocks(m.Content)
	switch m.Role {
	case "user":
		if text := joinText(blocks); text != "" {
			return []transcript.Entry{{At: at, Kind: transcript.User, Text: text}}
		}
	case "assistant":
		return assistantEntries(at, m, blocks)
	case "toolResult":
		return []transcript.Entry{{At: at, Kind: transcript.ToolResult, Tool: m.ToolName, CallID: m.ToolCallID, Text: joinText(blocks), IsError: m.IsError}}
	}
	return nil
}

func turnStatsEntries(l *sessionLine) []transcript.Entry {
	var ts turnStats
	if json.Unmarshal(l.Data, &ts) != nil {
		return nil
	}
	at := transcript.ParseTime(l.Timestamp)
	if at.IsZero() && ts.FinishedAt > 0 {
		at = time.UnixMilli(ts.FinishedAt).UTC()
	}
	return []transcript.Entry{{
		At:   at,
		Kind: transcript.TurnStatsKind,
		Stats: &transcript.TurnStats{
			Models:          ts.Models,
			Backends:        ts.Backends,
			DurationMs:      ts.DurationMs,
			TTFTMs:          ts.TTFTMs,
			DecodeRate:      ts.DecodeRate,
			PrefillRate:     ts.PrefillRate,
			PrefillMs:       ts.PrefillMs,
			DecodeMs:        ts.DecodeMs,
			Tokens:          ts.Tokens,
			PromptTokens:    ts.PromptTokens,
			CachedTokens:    ts.CachedTokens,
			ComputedTokens:  ts.ComputedTokens,
			CacheHitPercent: ts.CacheHitPercent,
			ReasoningTokens: ts.ReasoningTokens,
			Streamed:        ts.Streamed,
		},
	}}
}

func assistantEntries(at time.Time, m *sessionMessage, blocks []piBlock) []transcript.Entry {
	var out []transcript.Entry
	for _, b := range blocks {
		switch b.Type {
		case "text":
			if strings.TrimSpace(b.Text) != "" {
				out = append(out, transcript.Entry{At: at, Kind: transcript.Assistant, Text: b.Text})
			}
		case "thinking":
			if strings.TrimSpace(b.Thinking) != "" {
				out = append(out, transcript.Entry{At: at, Kind: transcript.Thinking, Text: b.Thinking})
			}
		case "toolCall":
			out = append(out, transcript.Entry{At: at, Kind: transcript.ToolCall, Tool: b.Name, CallID: b.ID, Text: transcript.ToolInput(b.Arguments)})
		}
	}
	if u := m.Usage; u != nil {
		// pi's input already excludes the cached parts.
		out = append(out, transcript.Entry{At: at, Kind: transcript.UsageKind, Usage: &transcript.Usage{
			Input: u.Input, Output: u.Output, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite,
		}})
	}
	return out
}

func piBlocks(raw json.RawMessage) []piBlock {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return []piBlock{{Type: "text", Text: s}}
	}
	var blocks []piBlock
	_ = json.Unmarshal(raw, &blocks)
	return blocks
}

func joinText(blocks []piBlock) string {
	var parts []string
	for _, b := range blocks {
		if b.Type == "text" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}
