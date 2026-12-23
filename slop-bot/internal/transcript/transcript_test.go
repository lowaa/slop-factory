package transcript_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/transcript"
)

var t0 = time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)

func TestLinesLeavesAHalfWrittenLastLine(t *testing.T) {
	t.Parallel()
	assert.Equal(t, [][]byte{[]byte("a"), []byte("b")}, transcript.Lines([]byte("a\n\nb\nhalf")))
	assert.Nil(t, transcript.Lines([]byte("half")))
}

func TestEncodeDecodeRoundTrips(t *testing.T) {
	t.Parallel()
	in := []transcript.Entry{
		{At: t0, Kind: transcript.User, Text: "hi"},
		{Kind: transcript.ToolResult, Tool: "shell", CallID: "c1", Text: "out", IsError: true},
		{At: t0, Kind: transcript.UsageKind, Usage: &transcript.Usage{Input: 1, Output: 2, CacheRead: 3}},
		{At: t0, Kind: transcript.TurnStatsKind, Stats: &transcript.TurnStats{
			Models: []string{"Muse-Glimmer-1.5-30B-EXL3-3.5bpw"}, Backends: []string{"strata"},
			DurationMs: 7922, TTFTMs: 6448, DecodeRate: 141.5, Tokens: 216,
		}},
	}
	var buf bytes.Buffer
	require.NoError(t, transcript.Encode(&buf, in))
	out, err := transcript.Decode(buf.Bytes())
	require.NoError(t, err)
	assert.Equal(t, in, out)
}

func TestTruncateCutsToolTextAtARuneBoundary(t *testing.T) {
	t.Parallel()
	in := []transcript.Entry{
		{Kind: transcript.Assistant, Text: strings.Repeat("x", 10)},
		{Kind: transcript.ToolResult, Text: "abé" + strings.Repeat("y", 7)}, // é is 2 bytes, at 2..3
		{Kind: transcript.ToolCall, Text: "short"},
	}
	out := transcript.Truncate(in, 3)
	assert.Equal(t, strings.Repeat("x", 10), out[0].Text, "messages stay whole")
	assert.Equal(t, "ab", out[1].Text, "not half a rune")
	assert.Equal(t, 9, out[1].Truncated)
	assert.Equal(t, "sho", out[2].Text)
	assert.Equal(t, "abé"+strings.Repeat("y", 7), in[1].Text, "the input is untouched")
}

func TestRender(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	for _, e := range []transcript.Entry{
		{Kind: transcript.User, Text: "two\nlines"},
		{Kind: transcript.ToolCall, Tool: "Bash", Text: "ls"},
		{Kind: transcript.ToolResult, Tool: "Bash", Text: "nope", IsError: true, Truncated: 5},
		{Kind: transcript.UsageKind, Usage: &transcript.Usage{Input: 1, Output: 2}},
		{Kind: transcript.TurnStatsKind, Stats: &transcript.TurnStats{
			Models: []string{"Muse-Glimmer-1.5-30B-EXL3-3.5bpw"}, Backends: []string{"strata"},
			DecodeRate: 141.5, TTFTMs: 6448, Tokens: 216, DurationMs: 7922,
		}},
	} {
		require.NoError(t, transcript.Render(&buf, &e))
	}
	assert.Equal(t, `[--:--:--] user: two
    lines
[--:--:--] tool Bash: ls
[--:--:--] result Bash (error): nope
    … 5 more bytes (--full shows them)
[--:--:--] usage: input 1, output 2, cache read 0, cache write 0
[--:--:--] turn stats: model Muse-Glimmer-1.5-30B-EXL3-3.5bpw, backend strata, 142 tok/s, ttft 6448ms, out 216, total 7922ms
`, buf.String())
}

func TestToolInput(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "ls -la", transcript.ToolInput(json.RawMessage(`{"command":"ls -la","description":"list"}`)))
	assert.Equal(t, `{"path":"a.go"}`, transcript.ToolInput(json.RawMessage(`{"path":"a.go"}`)), "no command: the JSON itself")
	assert.Equal(t, `{"command":""}`, transcript.ToolInput(json.RawMessage(`{"command":""}`)))
	assert.Equal(t, "not json", transcript.ToolInput(json.RawMessage(`not json`)))
}

// A parser whose lines each stand alone carries nothing, so its fork reads
// a line as it would.
func TestALineFuncForks(t *testing.T) {
	t.Parallel()
	p := transcript.LineFunc(func(raw []byte) []transcript.Entry {
		return []transcript.Entry{{Kind: transcript.User, Text: string(raw)}}
	})
	assert.Equal(t, p.Line([]byte("a")), p.Fork().Line([]byte("a")))
}

func TestFindTakesTheNewestFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	in := func(id string) string { return filepath.Join(dir, "*", id+".jsonl") }
	_, err := transcript.Find("c1", in)
	require.ErrorIs(t, err, transcript.ErrNotFound)
	for i, sub := range []string{"new", "old"} {
		path := filepath.Join(dir, sub, "c1.jsonl")
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, nil, 0o600))
		at := t0.Add(-time.Duration(i) * time.Hour)
		require.NoError(t, os.Chtimes(path, at, at))
	}
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "a_directory", "c1.jsonl"), 0o700))
	got, err := transcript.Find("c1", in)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "new", "c1.jsonl"), got)

	_, err = transcript.Find("../c1", in)
	require.ErrorContains(t, err, "isn't a conversation id")
	_, err = transcript.Find("c1", func(string) string { return "[" })
	require.ErrorIs(t, err, filepath.ErrBadPattern)
}

func TestParseTimeOfNothingIsZero(t *testing.T) {
	t.Parallel()
	assert.True(t, transcript.ParseTime("yesterday").IsZero())
	assert.Equal(t, t0, transcript.ParseTime("2026-11-28T10:00:00+01:00"))
}
