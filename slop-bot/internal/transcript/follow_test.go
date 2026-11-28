package transcript_test

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/transcript"
)

// countingHarness keeps its transcript as plain text lines, one entry
// each, and counts how often it is searched for and how many lines it
// parses.
type countingHarness struct {
	harness.AIHarness
	path            string
	located, parsed atomic.Int64
}

func (h *countingHarness) Transcripts() transcript.Reader { return &countingReader{h: h} }

type countingReader struct{ h *countingHarness }

func (r *countingReader) Locate(string) (string, error) {
	r.h.located.Add(1)
	if _, err := os.Stat(r.h.path); err != nil {
		return "", transcript.ErrNotFound
	}
	return r.h.path, nil
}

func (r *countingReader) Parse(data []byte) ([]transcript.Entry, error) {
	return transcript.ParseLines(r.NewParser(), data), nil
}

func (r *countingReader) NewParser() transcript.LineParser { return (*countingParser)(r.h) }

type countingParser countingHarness

func (p *countingParser) Line(raw []byte) []transcript.Entry {
	p.parsed.Add(1)
	return []transcript.Entry{{Kind: transcript.User, Text: string(raw)}}
}

func texts(entries []transcript.Entry) []string {
	var out []string
	for _, e := range entries {
		out = append(out, e.Text)
	}
	return out
}

// A followed transcript is read as it grows: each line parsed once, the
// file found once, and a line still being written left for the next read.
func TestAFollowReadsOnlyWhatWasAppended(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := &countingHarness{path: filepath.Join(t.TempDir(), "t.jsonl")}
	lib := transcript.NewLibrary(harnesses{"h": h}, newArchive(t).archive)
	f := lib.Follow(&state.Agent{ID: "t1-aaaaaa", Ticket: "1", Harness: "h", ConversationID: "c1"})

	_, err := f.Next(ctx)
	require.ErrorIs(t, err, transcript.ErrNotFound, "nothing yet")

	require.NoError(t, os.WriteFile(h.path, []byte("one\ntwo\nthr"), 0o600))
	got, err := f.Next(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"one", "two"}, texts(got))

	w, err := os.OpenFile(h.path, os.O_APPEND|os.O_WRONLY, 0)
	require.NoError(t, err)
	defer func() { _ = w.Close() }()
	_, err = w.WriteString("ee\nfour\n")
	require.NoError(t, err)
	got, err = f.Next(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"three", "four"}, texts(got))

	got, err = f.Next(ctx)
	require.NoError(t, err)
	assert.Empty(t, got)
	assert.Equal(t, int64(4), h.parsed.Load(), "each line parsed once")
	assert.Equal(t, int64(2), h.located.Load(), "searched for until found, then not again")
}

// A transcript rewritten rather than appended to (smaller than what was
// read) is read again from its start, past what was already returned.
func TestAFollowOfARewrittenTranscriptStartsAgain(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := &countingHarness{path: filepath.Join(t.TempDir(), "t.jsonl")}
	lib := transcript.NewLibrary(harnesses{"h": h}, newArchive(t).archive)
	f := lib.Follow(&state.Agent{ID: "t1-aaaaaa", Ticket: "1", Harness: "h", ConversationID: "c1"})
	require.NoError(t, os.WriteFile(h.path, []byte("a long first line\nb\n"), 0o600))
	_, err := f.Next(ctx)
	require.NoError(t, err)

	require.NoError(t, os.WriteFile(h.path, []byte("x\ny\nz\n"), 0o600))
	got, err := f.Next(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"z"}, texts(got))
}
