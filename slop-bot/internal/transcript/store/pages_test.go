package store_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/claudecode"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/transcript"
	"github.com/lowaa/slop-factory/slop-bot/internal/transcript/store"
)

type pagesFixture struct {
	*archiveFixture
	h     *countingHarness
	lib   *store.Library
	agent *state.Agent
}

func newPages(t *testing.T) *pagesFixture {
	t.Helper()
	f := &pagesFixture{archiveFixture: newArchive(t), h: &countingHarness{path: filepath.Join(t.TempDir(), "t.jsonl")}}
	f.lib = store.NewLibrary(harnesses{"h": f.h}, f.archive)
	f.agent = &state.Agent{ID: "t1-aaaaaa", Ticket: "1", Harness: "h", ConversationID: "c1"}
	return f
}

func lines(prefix string, n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "%s%d\n", prefix, i+1)
	}
	return b.String()
}

func (f *pagesFixture) write(t *testing.T, content string) {
	t.Helper()
	require.NoError(t, os.WriteFile(f.h.path, []byte(content), 0o600))
}

func (f *pagesFixture) page(t *testing.T, end, n int) *store.Page {
	t.Helper()
	p, err := f.lib.Page(t.Context(), f.agent, end, n)
	require.NoError(t, err)
	return p
}

// Backscroll parses what it shows and the gap to the mark before it, not
// the whole transcript again.
func TestPagesOfALongTranscriptReadOnlyThemselves(t *testing.T) {
	t.Parallel()
	f := newPages(t)
	f.write(t, lines("e", 10000))
	p := f.page(t, 0, 2)
	assert.Equal(t, []string{"e9999", "e10000"}, texts(p.Entries))
	assert.Equal(t, 9998, p.Start)
	assert.Equal(t, 10000, p.Total)

	before := f.h.parsed.Load()
	p = f.page(t, 5000, 50)
	assert.Equal(t, 4950, p.Start)
	require.Len(t, p.Entries, 50)
	assert.Equal(t, "e4951", p.Entries[0].Text)
	assert.Equal(t, "e5000", p.Entries[49].Text)
	assert.LessOrEqual(t, f.h.parsed.Load()-before, int64(50+512))

	assert.Equal(t, []string{"e1", "e2"}, texts(f.page(t, 2, 5).Entries), "the first page is short")
	p = f.page(t, 10001, 5)
	assert.Empty(t, p.Entries, "past the end")
	assert.Equal(t, 10000, p.Total)
}

// A file that grew is read from where the last read stopped; a line still
// being written waits.
func TestPagesFollowATranscriptThatGrows(t *testing.T) {
	t.Parallel()
	f := newPages(t)
	f.write(t, lines("e", 3000)+"\n  \npart")
	assert.Equal(t, 3000, f.page(t, 0, 1).Total)
	before := f.h.parsed.Load()
	w, err := os.OpenFile(f.h.path, os.O_APPEND|os.O_WRONLY, 0)
	require.NoError(t, err)
	_, err = w.WriteString("ial\nnext\n")
	require.NoError(t, err)
	require.NoError(t, w.Close())
	p := f.page(t, 0, 2)
	assert.Equal(t, []string{"partial", "next"}, texts(p.Entries))
	assert.Equal(t, 3002, p.Total)
	assert.LessOrEqual(t, f.h.parsed.Load()-before, int64(2+512+2), "what came before isn't indexed again")
}

// A file that isn't the one indexed is indexed afresh, however alike the
// two look from outside.
func TestPagesOfAReplacedTranscriptStartAgain(t *testing.T) {
	t.Parallel()
	// As many bytes as what was indexed, in one line fewer.
	joined := strings.Replace(lines("e", 300), "\n", "-", 1)
	for name, change := range map[string]func(t *testing.T, f *pagesFixture){
		"shorter": func(t *testing.T, f *pagesFixture) { f.write(t, joined[:len(joined)/2]+"\n") },
		"longer":  func(t *testing.T, f *pagesFixture) { f.write(t, joined+"more\n") },
		"the same size": func(t *testing.T, f *pagesFixture) {
			f.write(t, joined)
			later := time.Now().Add(time.Hour)
			require.NoError(t, os.Chtimes(f.h.path, later, later))
		},
		"another file, the same size and time": func(t *testing.T, f *pagesFixture) {
			fi, err := os.Stat(f.h.path)
			require.NoError(t, err)
			aside := f.h.path + ".new"
			require.NoError(t, os.WriteFile(aside, []byte(joined), 0o600))
			require.NoError(t, os.Chtimes(aside, fi.ModTime(), fi.ModTime()))
			require.NoError(t, os.Rename(aside, f.h.path))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newPages(t)
			f.write(t, lines("e", 300))
			f.page(t, 0, 1)
			change(t, f)
			assert.Equal(t, []string{"e1-e2"}, texts(f.page(t, 1, 1).Entries))
			assert.Equal(t, []string{"e101"}, texts(f.page(t, 100, 1).Entries))
			whole, err := f.lib.Read(t.Context(), f.agent)
			require.NoError(t, err)
			assert.Equal(t, len(whole), f.page(t, 0, 1).Total)
		})
	}
}

// The Archive's copy is paged once the harness's own is gone.
func TestPagesFallBackToTheArchive(t *testing.T) {
	t.Parallel()
	f := newPages(t)
	_, err := f.lib.Page(t.Context(), f.agent, 0, 1)
	require.ErrorIs(t, err, transcript.ErrNotFound)
	f.write(t, lines("live", 3))
	kept := make([]transcript.Entry, 500)
	for i := range kept {
		kept[i] = transcript.Entry{Kind: transcript.User, Text: fmt.Sprintf("kept%d", i+1)}
	}
	require.NoError(t, f.archive.Keep(t.Context(), f.agent.ID, f.agent.Ticket, kept))
	assert.Equal(t, []string{"live3"}, texts(f.page(t, 0, 1).Entries))
	require.NoError(t, os.Remove(f.h.path))
	p := f.page(t, 400, 2)
	assert.Equal(t, []string{"kept399", "kept400"}, texts(p.Entries))
	assert.Equal(t, 500, p.Total)

	path := filepath.Join(f.dir, string(f.agent.ID)+".jsonl")
	require.NoError(t, os.WriteFile(path, []byte(`{"kind":"user"}`+"\ndamaged\n"), 0o600))
	for range 2 {
		_, err = f.lib.Page(t.Context(), f.agent, 0, 1)
		require.ErrorContains(t, err, "line 2", "a damaged copy is an error, as Load has it")
	}
	require.NoError(t, os.Remove(path))
	_, err = f.lib.Page(t.Context(), f.agent, 0, 1)
	require.ErrorIs(t, err, transcript.ErrNotFound)
}

// A reader that can't stream is read whole, to the same pages.
func TestPagesOfAReaderThatCantStream(t *testing.T) {
	t.Parallel()
	f := newPages(t)
	f.write(t, lines("e", 5))
	lib := store.NewLibrary(harnesses{"h": &wholeHarness{countingHarness{path: f.h.path}}}, f.archive)
	p, err := lib.Page(t.Context(), f.agent, 4, 2)
	require.NoError(t, err)
	assert.Equal(t, &store.Page{Start: 2, Total: 5, Entries: []transcript.Entry{{Kind: transcript.User, Text: "e3"}, {Kind: transcript.User, Text: "e4"}}}, p)
}

type claudeHarness struct {
	harness.AIHarness
	dir string
}

func (h *claudeHarness) Features() *harness.Features {
	return &harness.Features{Transcripts: func() transcript.Reader {
		return &claudecode.TranscriptReader{Environ: func() []string { return []string{"CLAUDE_CONFIG_DIR=" + h.dir} }}
	}}
}

// A parser that carries state gives the same entries from any page as from
// the start: a result far from its call keeps its tool's name, and usage
// repeated across marks is counted once. Readers may page at once.
func TestPagesAreTheWholeTranscriptsEntries(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "projects", "p"), 0o700))
	var b strings.Builder
	for i := range 1000 {
		fmt.Fprintf(&b, `{"type":"assistant","message":{"id":"m%d","content":[{"type":"tool_use","id":"c%d","name":"tool%d","input":{}}],"usage":{"input_tokens":%d}}}`+"\n", i/300, i, i, i)
		if i >= 400 {
			fmt.Fprintf(&b, `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"c%d","content":"r"}]}}`+"\n", i-400)
		}
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "projects", "p", "c1.jsonl"), []byte(b.String()), 0o600))
	lib := store.NewLibrary(harnesses{"h": &claudeHarness{dir: dir}}, newArchive(t).archive)
	agent := &state.Agent{ID: "t1-aaaaaa", Harness: "h", ConversationID: "c1"}
	want, err := lib.Read(t.Context(), agent)
	require.NoError(t, err)
	require.Len(t, want, 1604)
	var wg sync.WaitGroup
	for _, size := range []int{7, 100, 333} {
		wg.Go(func() {
			var got []transcript.Entry
			for end := len(want); end > 0; {
				p, err := lib.Page(t.Context(), agent, end, size)
				if !assert.NoError(t, err) || !assert.NotEmpty(t, p.Entries) {
					return
				}
				got = append(append([]transcript.Entry{}, p.Entries...), got...)
				end = p.Start
			}
			assert.Equal(t, want, got)
		})
	}
	wg.Wait()
}

// Only so many indexes are kept; a transcript whose own was dropped is
// read through again.
func TestPagesKeepFewIndexes(t *testing.T) {
	t.Parallel()
	f := newPages(t)
	first := f.h.path
	f.write(t, lines("e", 1000))
	f.page(t, 0, 1)
	for i := range 16 {
		f.h.path = fmt.Sprintf("%s-%d", first, i)
		f.write(t, "one\n")
		f.page(t, 0, 1)
	}
	f.h.path = first
	before := f.h.parsed.Load()
	assert.Equal(t, 1000, f.page(t, 0, 1).Total)
	assert.GreaterOrEqual(t, f.h.parsed.Load()-before, int64(1000))
}
