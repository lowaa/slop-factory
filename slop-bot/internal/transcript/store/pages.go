package store

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"sort"
	"sync"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/transcript"
)

// Page is a run of a transcript's entries.
type Page struct {
	Entries []transcript.Entry
	// Start is how many entries come before the page's, and Total how many
	// the transcript has.
	Start, Total int
}

// Page is the up to n entries of a's transcript that end with entry number
// end, counting from 1; 0 is the last. A page past the transcript's end is
// empty. It finds the transcript as Read does, but reads only the part
// that holds the page once the file has been read through.
func (l *Library) Page(ctx context.Context, a *state.Agent, end, n int) (*Page, error) {
	p, err := l.livePage(ctx, a, end, n)
	if err == nil || !errors.Is(err, transcript.ErrNotFound) {
		return p, err
	}
	path, err := l.archive.locate(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	return l.indexes.at(path).page(ctx, func() transcript.LineParser { return &decoder{} }, end, n)
}

func (l *Library) livePage(ctx context.Context, a *state.Agent, end, n int) (*Page, error) {
	r, path, err := l.live(a)
	if err != nil {
		return nil, err
	}
	if s, ok := r.(transcript.Streamer); ok {
		return l.indexes.at(path).page(ctx, s.NewParser, end, n)
	}
	entries, err := l.readLive(a)
	if err != nil {
		return nil, err
	}
	p, end := bounds(len(entries), end, n)
	p.Entries = entries[p.Start:end]
	return p, nil
}

// bounds is the page asked for, still without its entries, and the number
// of its last one.
func bounds(total, end, n int) (*Page, int) {
	if end == 0 {
		end = total
	}
	if end > total {
		return &Page{Start: total, Total: total}, total
	}
	return &Page{Start: max(0, end-n), Total: total}, end
}

// decoder reads the Archive's own format, where a line it can't read is
// damage rather than something a newer harness wrote.
type decoder struct {
	line int
	err  error
}

func (d *decoder) Line(raw []byte) []transcript.Entry {
	d.line++
	var e transcript.Entry
	if err := json.Unmarshal(raw, &e); err != nil {
		d.err = fmt.Errorf("transcript: line %d: %w", d.line, err)
		return nil
	}
	return []transcript.Entry{e}
}

func (d *decoder) Fork() transcript.LineParser { f := *d; return &f }

// maxIndexes is how many transcripts keep an index: what a person has open
// at once, with room to spare. One left out is read through again.
const maxIndexes = 16

// indexes are those of the transcripts paged most recently, newest first.
type indexes struct {
	mu     sync.Mutex
	recent []*index
}

func (c *indexes) at(path string) *index {
	c.mu.Lock()
	defer c.mu.Unlock()
	i := slices.IndexFunc(c.recent, func(ix *index) bool { return ix.path == path })
	ix := &index{path: path}
	if i >= 0 {
		ix = c.recent[i]
		c.recent = slices.Delete(c.recent, i, i+1)
	}
	c.recent = slices.Insert(c.recent, 0, ix)
	if len(c.recent) > maxIndexes {
		c.recent = slices.Delete(c.recent, maxIndexes, len(c.recent))
	}
	return ix
}

// A mark comes every markEntries entries or markBytes bytes, whichever is
// sooner: a page reads at most one gap more than its own entries.
const (
	markEntries = 512
	markBytes   = 1 << 20
)

// mark is a place in the file that reading can start from.
type mark struct {
	off     int64
	entries int
	parser  transcript.LineParser
}

// index is where a transcript's entries are in its file. It holds no
// conversation text, only offsets and what the parser carries. Harnesses
// append to a transcript or replace it, as Follower also relies on: a file
// that grew past an unchanged tail was appended to, and anything else is
// indexed afresh. Telling an edit further back as well would mean reading
// the whole file at each page.
type index struct {
	path string

	mu sync.Mutex
	// file is the file as it was last read; nil before the first time.
	file os.FileInfo
	// read is how far its complete lines go, and tail their last bytes'
	// digest, to tell a file that grew from another that is longer.
	read    int64
	tail    [sha256.Size]byte
	parser  transcript.LineParser
	entries int
	marks   []mark
}

func (ix *index) page(ctx context.Context, parser func() transcript.LineParser, end, n int) (*Page, error) {
	f, err := os.Open(ix.path) // #nosec G304 -- a path Locate found, or the Archive's own
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: %s is gone", transcript.ErrNotFound, ix.path)
	}
	if err != nil {
		return nil, fmt.Errorf("transcript: %w", err)
	}
	defer func() { _ = f.Close() }()
	ix.mu.Lock()
	defer ix.mu.Unlock()
	if err := ix.update(ctx, f, parser); err != nil {
		ix.file = nil
		return nil, err
	}
	p, err := ix.load(f, end, n)
	if err != nil {
		ix.file = nil
	}
	return p, err
}

// update brings the index up to date with f.
func (ix *index) update(ctx context.Context, f *os.File, parser func() transcript.LineParser) error {
	fi, err := f.Stat()
	if err != nil {
		return fmt.Errorf("transcript: %w", err)
	}
	same := ix.file != nil && os.SameFile(ix.file, fi)
	if same && fi.Size() == ix.file.Size() && fi.ModTime().Equal(ix.file.ModTime()) {
		return nil
	}
	if same && fi.Size() > ix.file.Size() {
		tail, err := ix.digest(f)
		if err != nil {
			return err
		}
		same = tail == ix.tail
	} else {
		same = false
	}
	if !same {
		ix.read, ix.parser, ix.entries, ix.marks = 0, parser(), 0, nil
	}
	if err := ix.scan(ctx, f, fi.Size()); err != nil {
		return err
	}
	if ix.tail, err = ix.digest(f); err != nil {
		return err
	}
	ix.file = fi
	return nil
}

// tailBytes is enough to hold a line's timestamp and ids, which no two
// transcripts share.
const tailBytes = 4 << 10

func (ix *index) digest(f io.ReaderAt) ([sha256.Size]byte, error) {
	b := make([]byte, min(ix.read, tailBytes))
	if _, err := f.ReadAt(b, ix.read-int64(len(b))); err != nil {
		return [sha256.Size]byte{}, fmt.Errorf("transcript: %w", err)
	}
	return sha256.Sum256(b), nil
}

// scan indexes the complete lines from where it left off to size.
func (ix *index) scan(ctx context.Context, f io.ReaderAt, size int64) error {
	return eachLine(io.NewSectionReader(f, ix.read, size-ix.read), func(raw []byte) (bool, error) {
		if ix.due() {
			if err := ctx.Err(); err != nil {
				return false, err
			}
			ix.marks = append(ix.marks, mark{off: ix.read, entries: ix.entries, parser: ix.parser.Fork()})
		}
		ix.read += int64(len(raw))
		ix.entries += len(parseLine(ix.parser, raw))
		if d, ok := ix.parser.(*decoder); ok && d.err != nil {
			return false, d.err
		}
		return true, nil
	})
}

func (ix *index) due() bool {
	if len(ix.marks) == 0 {
		return true
	}
	last := &ix.marks[len(ix.marks)-1]
	return ix.entries-last.entries >= markEntries || ix.read-last.off >= markBytes
}

// load reads the page from f, starting at the last mark before it.
func (ix *index) load(f io.ReaderAt, end, n int) (*Page, error) {
	p, end := bounds(ix.entries, end, n)
	if p.Start == end {
		return p, nil
	}
	m := &ix.marks[sort.Search(len(ix.marks), func(i int) bool { return ix.marks[i].entries > p.Start })-1]
	parser, at := m.parser.Fork(), m.entries
	err := eachLine(io.NewSectionReader(f, m.off, ix.read-m.off), func(raw []byte) (bool, error) {
		for _, e := range parseLine(parser, raw) {
			if at >= p.Start && at < end {
				p.Entries = append(p.Entries, e)
			}
			at++
		}
		return at < end, nil
	})
	if err != nil {
		return nil, err
	}
	if at < end {
		return nil, fmt.Errorf("transcript: %s changed while it was read", ix.path)
	}
	return p, nil
}

func parseLine(p transcript.LineParser, raw []byte) []transcript.Entry {
	raw = bytes.TrimSuffix(raw, []byte{'\n'})
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	return p.Line(raw)
}

// eachLine gives visit each complete line, newline included, until it
// returns false. A last line with no newline is still being written.
func eachLine(r io.Reader, visit func(raw []byte) (bool, error)) error {
	br := bufio.NewReaderSize(r, 64<<10)
	for {
		raw, err := br.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("transcript: %w", err)
		}
		if more, err := visit(raw); err != nil || !more {
			return err
		}
	}
}
