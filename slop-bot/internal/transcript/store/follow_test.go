package store_test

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
	"github.com/lowaa/slop-factory/slop-bot/internal/transcript/store"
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

func (h *countingHarness) Features() *harness.Features {
	return &harness.Features{Transcripts: h.Transcripts}
}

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

func (p *countingParser) Fork() transcript.LineParser { return p }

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
	lib := store.NewLibrary(harnesses{"h": h}, newArchive(t).archive)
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

// wholeReader parses its transcript only whole: no Streamer.
type wholeReader struct{ h *countingHarness }

func (r *wholeReader) Locate(id string) (string, error) { return (&countingReader{h: r.h}).Locate(id) }
func (r *wholeReader) Parse(data []byte) ([]transcript.Entry, error) {
	return transcript.ParseEach(data, func(raw []byte) []transcript.Entry {
		return []transcript.Entry{{Kind: transcript.User, Text: string(raw)}}
	})
}

type wholeHarness struct{ countingHarness }

func (h *wholeHarness) Transcripts() transcript.Reader { return &wholeReader{h: &h.countingHarness} }

func (h *wholeHarness) Features() *harness.Features {
	return &harness.Features{Transcripts: h.Transcripts}
}

// A reader that can't stream is read whole each time, as before: each Next
// still returns only what is new.
func TestAFollowOfAReaderThatCantStreamReadsItWhole(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := &wholeHarness{countingHarness{path: filepath.Join(t.TempDir(), "t.jsonl")}}
	lib := store.NewLibrary(harnesses{"h": h}, newArchive(t).archive)
	f := lib.Follow(&state.Agent{ID: "t1-aaaaaa", Ticket: "1", Harness: "h", ConversationID: "c1"})
	require.NoError(t, os.WriteFile(h.path, []byte("one\n"), 0o600))
	got, err := f.Next(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"one"}, texts(got))

	require.NoError(t, os.WriteFile(h.path, []byte("one\ntwo\n"), 0o600))
	got, err = f.Next(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"two"}, texts(got))
}

// A live file that goes away mid-follow (the harness pruned it) falls back
// to the Archive's copy, past what was already returned, and is looked for
// again after.
func TestAFollowWhoseFileGoesFallsBackToTheArchive(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := &countingHarness{path: filepath.Join(t.TempDir(), "t.jsonl")}
	a := newArchive(t)
	agent := &state.Agent{ID: "t1-aaaaaa", Ticket: "1", Harness: "h", ConversationID: "c1"}
	lib := store.NewLibrary(harnesses{"h": h}, a.archive)
	f := lib.Follow(agent)
	require.NoError(t, os.WriteFile(h.path, []byte("one\n"), 0o600))
	_, err := f.Next(ctx)
	require.NoError(t, err)

	require.NoError(t, a.archive.Keep(ctx, agent.ID, agent.Ticket, []transcript.Entry{{Kind: transcript.User, Text: "one"}, {Kind: transcript.User, Text: "kept"}}))
	require.NoError(t, os.Remove(h.path))
	got, err := f.Next(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"kept"}, texts(got))
	before := h.located.Load()
	_, err = f.Next(ctx)
	require.NoError(t, err)
	assert.Greater(t, h.located.Load(), before, "looked for again")
}

// An agent whose harness isn't configured has no transcript to follow.
func TestAFollowOfAnUnknownHarnessIsNotFound(t *testing.T) {
	t.Parallel()
	lib := store.NewLibrary(harnesses{}, newArchive(t).archive)
	_, err := lib.Follow(&state.Agent{ID: "t1-aaaaaa", Ticket: "1", Harness: "gone", ConversationID: "c1"}).Next(context.Background())
	require.ErrorIs(t, err, transcript.ErrNotFound)
}

// A transcript rewritten rather than appended to (smaller than what was
// read) is read again from its start, past what was already returned.
func TestAFollowOfARewrittenTranscriptStartsAgain(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := &countingHarness{path: filepath.Join(t.TempDir(), "t.jsonl")}
	lib := store.NewLibrary(harnesses{"h": h}, newArchive(t).archive)
	f := lib.Follow(&state.Agent{ID: "t1-aaaaaa", Ticket: "1", Harness: "h", ConversationID: "c1"})
	require.NoError(t, os.WriteFile(h.path, []byte("a long first line\nb\n"), 0o600))
	_, err := f.Next(ctx)
	require.NoError(t, err)

	require.NoError(t, os.WriteFile(h.path, []byte("x\ny\nz\n"), 0o600))
	got, err := f.Next(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"z"}, texts(got))
}
