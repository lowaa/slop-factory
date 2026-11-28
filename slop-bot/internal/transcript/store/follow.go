package store

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/transcript"
)

// Follower follows one agent's transcript as it grows. Where the harness's
// reader is a Streamer, each Next reads only what was appended since the
// last, from the file it found first: a follow that re-read and re-parsed
// the whole file, and searched the harness's history for it, at every
// event did work growing with the square of the conversation. Otherwise
// (a reader that isn't one, or only the Archive's copy) each Next reads it
// all, as Read does, and returns what is past the entries already returned.
type Follower struct {
	l *Library
	a *state.Agent

	streamer transcript.Streamer
	// path is the live file, once found; off is how far it has been read,
	// partial a last line not yet finished, and parsed how many entries
	// its lines so far made.
	path    string
	off     int64
	partial []byte
	parser  transcript.LineParser
	parsed  int
	// sent counts the entries returned.
	sent int
}

// Follow follows a's transcript; its first Next returns all of it.
func (l *Library) Follow(a *state.Agent) *Follower { return &Follower{l: l, a: a} }

// Next is what the transcript gained since the last call, or ErrNotFound
// while there is none.
func (t *Follower) Next(ctx context.Context) ([]transcript.Entry, error) {
	if t.path == "" {
		streams, err := t.locate()
		switch {
		case !streams:
			return t.whole(ctx)
		case errors.Is(err, transcript.ErrNotFound):
			return t.archived(ctx)
		case err != nil:
			return nil, err
		}
	}
	f, err := os.Open(t.path) // #nosec G304 -- the harness's own transcript, which Locate found
	if errors.Is(err, fs.ErrNotExist) {
		t.path = "" // gone: looked for again next time
		return t.archived(ctx)
	}
	if err != nil {
		return nil, fmt.Errorf("transcript: %w", err)
	}
	defer func() { _ = f.Close() }()
	if fi, err := f.Stat(); err == nil && fi.Size() < t.off {
		t.begin() // rewritten, not appended to: past what was sent
	}
	if _, err := f.Seek(t.off, io.SeekStart); err != nil {
		return nil, fmt.Errorf("transcript: %w", err)
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, fmt.Errorf("transcript: %w", err)
	}
	t.off += int64(len(data))
	data = append(t.partial, data...)
	end := bytes.LastIndexByte(data, '\n') + 1
	t.partial = append([]byte(nil), data[end:]...)
	entries := transcript.ParseLines(t.parser, data[:end])
	from := t.parsed
	t.parsed += len(entries)
	return t.unsent(entries, from), nil
}

// locate finds the live file, for a reader that streams: streams says it
// does, and err why there is no file.
func (t *Follower) locate() (streams bool, err error) {
	r, err := t.l.reader(t.a)
	if err != nil {
		return false, err
	}
	s, ok := r.(transcript.Streamer)
	if !ok {
		return false, nil
	}
	path, err := r.Locate(t.a.ConversationID)
	if err != nil {
		return true, err
	}
	t.streamer, t.path = s, path
	t.begin()
	return true, nil
}

// archived is the Archive's copy, past what was returned, while the
// harness has none.
func (t *Follower) archived(ctx context.Context) ([]transcript.Entry, error) {
	entries, err := t.l.archive.Load(ctx, t.a.ID)
	if err != nil {
		return nil, err
	}
	return t.unsent(entries, 0), nil
}

// begin reads the file from its start again.
func (t *Follower) begin() {
	t.off, t.partial, t.parser, t.parsed = 0, nil, t.streamer.NewParser(), 0
}

// whole reads the transcript as Read does, returning what is new.
func (t *Follower) whole(ctx context.Context) ([]transcript.Entry, error) {
	entries, err := t.l.Read(ctx, t.a)
	if err != nil {
		return nil, err
	}
	return t.unsent(entries, 0), nil
}

// unsent is entries, the transcript's from index from on, less those
// already returned.
func (t *Follower) unsent(entries []transcript.Entry, from int) []transcript.Entry {
	skip := max(t.sent-from, 0)
	if skip >= len(entries) {
		return nil
	}
	fresh := entries[skip:]
	t.sent += len(fresh)
	return fresh
}
