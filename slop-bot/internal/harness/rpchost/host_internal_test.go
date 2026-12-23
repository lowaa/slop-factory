package rpchost

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/sessionhost"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// Tests of the ends a start and its output meet only when a wrapper or tmux
// goes at just the wrong moment: with real ones, which is met is chance.

// scriptedSessions answers a start with what the test gives it, and fails
// on any call it has no answer for.
type scriptedSessions struct {
	sessionhost.SessionHost
	start, tag error
	status     func() (*sessionhost.Status, error)
}

func (s *scriptedSessions) Start(context.Context, *sessionhost.StartSpec) error { return s.start }

func (s *scriptedSessions) SetTag(context.Context, string, string, string) error { return s.tag }

func (s *scriptedSessions) Kill(context.Context, string) error { return nil }

func (s *scriptedSessions) Status(context.Context, string) (*sessionhost.Status, error) {
	return s.status()
}

func scriptedHost(t *testing.T, s *scriptedSessions) (h *Host, dir string) {
	t.Helper()
	dir = t.TempDir()
	h, err := NewHost(&Options{Sessions: s, Command: []string{"wrapper"}, Dir: func(ident.AgentID) string { return dir }})
	require.NoError(t, err)
	return h, dir
}

func TestAStartTheSessionHostFailsSaysWhy(t *testing.T) {
	t.Parallel()
	broken := errors.New("tmux failed")
	for name, s := range map[string]*scriptedSessions{
		"starting":           {start: broken},
		"tagging":            {tag: broken},
		"reading its status": {status: func() (*sessionhost.Status, error) { return nil, broken }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, _ := scriptedHost(t, s)
			_, err := h.Start(t.Context(), "a1", &harness.LaunchSpec{Path: "sh"})
			require.ErrorIs(t, err, broken)
		})
	}
}

func TestAStartGivenUpWhileItsWrapperComesUpEnds(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h, _ := scriptedHost(t, &scriptedSessions{status: func() (*sessionhost.Status, error) {
		cancel()
		return &sessionhost.Status{}, nil
	}})
	_, err := h.Start(ctx, "a1", &harness.LaunchSpec{Path: "sh"})
	require.ErrorIs(t, err, context.Canceled)
}

// A harness can start and exit between the start's look for the ready file
// and its look at the exit: it ran, so it is taken up, and its output and
// exit read as any other's.
func TestAHarnessThatExitsAsItsStartLooksStillStarted(t *testing.T) {
	t.Parallel()
	var dir string
	s := &scriptedSessions{status: func() (*sessionhost.Status, error) {
		runs, err := filepath.Glob(filepath.Join(dir, "*"))
		if err != nil || len(runs) != 1 {
			return nil, errors.New("no directory for the run")
		}
		for name, content := range map[string]string{readyFile: "1\n", exitFile: "3\n"} {
			if err := os.WriteFile(filepath.Join(runs[0], name), []byte(content), 0o600); err != nil {
				return nil, err
			}
		}
		return &sessionhost.Status{Dead: true, ExitStatus: 3}, nil
	}}
	h, dir2 := scriptedHost(t, s)
	dir = dir2
	p, err := h.Start(t.Context(), "a1", &harness.LaunchSpec{Path: "sh"})
	require.NoError(t, err)
	defer p.Release()
	assert.Equal(t, 3, p.ExitCode())
	assert.True(t, p.final(), "nothing more to come from it")
	_, err = p.Stdout().Read(make([]byte, 1))
	assert.ErrorIs(t, err, io.EOF)
}

// A tail closed under its reader ends the read, whether the reader is at a
// segment or about to look for one.
func TestAClosedTailEndsItsReads(t *testing.T) {
	t.Parallel()
	l := layout{dir: t.TempDir()}
	require.NoError(t, os.WriteFile(l.path(segment(0)), []byte("ab"), 0o600))
	never := func() bool { return false }
	b := make([]byte, 1)

	between := newTail(l, 0, never, 0)
	require.NoError(t, between.Close())
	_, err := between.Read(b)
	require.ErrorIs(t, err, errTailClosed)

	reading := newTail(l, 0, never, 0)
	_, err = reading.Read(b)
	require.NoError(t, err)
	// As Close does, seen by a reader that already had the segment.
	require.NoError(t, reading.f.Close())
	_, err = reading.Read(b)
	require.ErrorIs(t, err, errTailClosed)
}

// A tail whose directory has gone has nothing to look in.
func TestATailWithNoDirectoryFails(t *testing.T) {
	t.Parallel()
	gone := newTail(layout{dir: filepath.Join(t.TempDir(), "gone")}, 0, func() bool { return false }, 0)
	_, err := gone.Read(make([]byte, 1))
	require.ErrorIs(t, err, os.ErrNotExist)
}

// A harness that has gone has no wrapper to drop its hold on stdin: closing
// is only this end's, with nothing to tell.
func TestClosingStdinOnceTheHarnessHasGoneTellsNoWrapper(t *testing.T) {
	t.Parallel()
	r, w, err := os.Pipe()
	require.NoError(t, err)
	defer func() { _ = r.Close() }()
	p := &Process{stdin: w, done: make(chan struct{})}
	close(p.done)
	require.NoError(t, stdinEnd{p}.Close(), "telling a wrapper would fail: there is none")
	require.ErrorIs(t, w.Close(), os.ErrClosed)
}
