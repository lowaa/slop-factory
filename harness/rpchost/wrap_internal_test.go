package rpchost

import (
	"bufio"
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/testwait"
)

// These run the wrapper in the test's process, with no tmux: the daemon's
// side is played by hand, on the session's files.

type wrapped struct {
	t    *testing.T
	l    layout
	code chan int
	log  *bytes.Buffer
}

func wrap(t *testing.T, spec *harness.LaunchSpec, opts *WrapOptions) *wrapped {
	t.Helper()
	l := layout{dir: filepath.Join(t.TempDir(), "run")}
	require.NoError(t, l.make())
	require.NoError(t, l.writeSpec(spec))
	w := &wrapped{t: t, l: l, code: make(chan int, 1), log: &bytes.Buffer{}}
	go func() { w.code <- Wrap(l.dir, w.log, opts) }()
	return w
}

func shSpec(t *testing.T, script string) *harness.LaunchSpec {
	t.Helper()
	path, err := exec.LookPath("sh")
	require.NoError(t, err)
	return &harness.LaunchSpec{Path: path, Args: []string{"-c", script}, Env: []string{"PATH=" + os.Getenv("PATH")}, Dir: t.TempDir()}
}

// open opens one of the wrapper's FIFOs to write, as the daemon does, once
// the wrapper holds it.
func (w *wrapped) open(name string) *os.File {
	w.t.Helper()
	// Blocking: it returns once the wrapper has its end.
	var f *os.File
	var err error
	require.True(w.t, testwait.Do(w.t, "the wrapper to hold its "+name, func() { f, err = os.OpenFile(w.l.path(name), os.O_WRONLY, 0) }))
	require.NoError(w.t, err)
	w.t.Cleanup(func() { _ = f.Close() })
	return f
}

func (w *wrapped) output() *bufio.Reader {
	return bufio.NewReader(newTail(w.l, 0, func() bool { return w.l.exists(exitFile) }, 0))
}

func (w *wrapped) exit() int {
	w.t.Helper()
	code, _ := testwait.Recv(w.t, "the wrapper to end", w.code)
	return code
}

func TestTheWrapperRunsTheHarnessOnItsFiles(t *testing.T) {
	t.Parallel()
	w := wrap(t, shSpec(t, `read -r l; echo "got $l"; echo oops >&2; exit 4`), &WrapOptions{})
	in := w.open(stdinFIFO)
	_, err := in.WriteString("x\n")
	require.NoError(t, err)
	out := w.output()
	line, err := out.ReadString('\n')
	require.NoError(t, err)
	assert.Equal(t, "got x\n", line)
	_, err = out.ReadString('\n')
	assert.ErrorIs(t, err, io.EOF, "the output ends once the exit is recorded")
	assert.Equal(t, 4, w.exit())
	code, ok, err := w.l.exitStatus()
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, 4, code)
	assert.Contains(t, w.l.stderr(), "oops")
	assert.False(t, w.l.exists(specFile), "the spec, with the token in it, is gone once read")
	assert.True(t, w.l.exists(readyFile))
}

func TestTheWrapperEndsStdinOnCommand(t *testing.T) {
	t.Parallel()
	w := wrap(t, shSpec(t, `echo up; while IFS= read -r l; do echo "$l"; done; echo EOF`), &WrapOptions{})
	ctl := w.open(ctlFIFO)
	in := w.open(stdinFIFO)
	out := w.output()
	next := func() string {
		l, err := out.ReadString('\n')
		require.NoError(t, err)
		return strings.TrimSuffix(l, "\n")
	}
	require.Equal(t, "up", next())
	_, err := in.WriteString("before\n")
	require.NoError(t, err)
	assert.Equal(t, "before", next())
	require.NoError(t, in.Close())
	_, err = ctl.WriteString("bogus\n" + ctlEOF + "\n")
	require.NoError(t, err)
	assert.Equal(t, "EOF", next(), "with both ends closed the harness reads EOF")
	assert.Equal(t, 0, w.exit())
	assert.Contains(t, w.log.String(), `unknown command "bogus"`)
}

func TestTheWrapperTermsOnCommand(t *testing.T) {
	t.Parallel()
	w := wrap(t, shSpec(t, `trap 'echo term; exit 5' TERM; echo up; while :; do sleep 0.05; done`), &WrapOptions{})
	ctl := w.open(ctlFIFO)
	out := w.output()
	l, err := out.ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "up\n", l)
	_, err = ctl.WriteString(ctlTerm + "\n")
	require.NoError(t, err)
	l, err = out.ReadString('\n')
	require.NoError(t, err)
	assert.Equal(t, "term\n", l)
	assert.Equal(t, 5, w.exit())
}

func TestTheWrapperKillsOnCommand(t *testing.T) {
	t.Parallel()
	w := wrap(t, shSpec(t, `trap '' TERM; echo up; while :; do sleep 0.05; done`), &WrapOptions{})
	ctl := w.open(ctlFIFO)
	l, err := w.output().ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "up\n", l)
	_, err = ctl.WriteString(ctlKill + "\n")
	require.NoError(t, err)
	assert.Equal(t, 128+int(syscall.SIGKILL), w.exit())
}

func TestTheWrapperRecordsAHarnessItCantStart(t *testing.T) {
	t.Parallel()
	w := wrap(t, &harness.LaunchSpec{Path: "/nonexistent/harness"}, &WrapOptions{})
	assert.Equal(t, startFailed, w.exit())
	code, ok, err := w.l.exitStatus()
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, startFailed, code)
	assert.Contains(t, w.l.stderr(), "/nonexistent/harness")
	assert.False(t, w.l.exists(readyFile))
}

func TestTheWrapperRecordsASpecItCantRead(t *testing.T) {
	t.Parallel()
	l := layout{dir: t.TempDir()}
	assert.Equal(t, startFailed, Wrap(l.dir, io.Discard, &WrapOptions{}))
	assert.Contains(t, l.stderr(), specFile)
	require.NoError(t, os.WriteFile(l.path(specFile), []byte("{"), 0o600))
	assert.Equal(t, startFailed, Wrap(l.dir, io.Discard, &WrapOptions{}))
	assert.Contains(t, l.stderr(), "reading "+specFile)
}

func TestSegmentsRotateAtLineBoundaries(t *testing.T) {
	t.Parallel()
	l := layout{dir: t.TempDir()}
	w, err := newSegWriter(l, 10)
	require.NoError(t, err)
	// One write spanning the limit, and lines longer than it.
	_, err = w.Write([]byte("aaaa\nbbbbbbbb\ncccccccccccccc\nd"))
	require.NoError(t, err)
	_, err = w.Write([]byte("d\n"))
	require.NoError(t, err)
	require.NoError(t, w.Close())
	offs, err := l.segments()
	require.NoError(t, err)
	var got []string
	for _, off := range offs {
		b, err := os.ReadFile(l.path(segment(off)))
		require.NoError(t, err)
		got = append(got, string(b))
	}
	assert.Equal(t, []string{"aaaa\nbbbbbbbb\n", "cccccccccccccc\n", "dd\n"}, got,
		"the line that reaches the limit ends a segment, whole")
	assert.Equal(t, []int64{0, 14, 29}, offs, "each named by its first byte's offset")
}

func TestTheTailReadsFromAnOffsetAcrossSegmentsAndStopsAtClose(t *testing.T) {
	t.Parallel()
	l := layout{dir: t.TempDir()}
	w, err := newSegWriter(l, 4)
	require.NoError(t, err)
	_, err = w.Write([]byte("one\ntwo\nthree\n"))
	require.NoError(t, err)
	tl := newTail(l, int64(len("one\nt")), func() bool { return false }, time.Millisecond)
	r := bufio.NewReader(tl)
	s, err := r.ReadString('\n')
	require.NoError(t, err)
	assert.Equal(t, "wo\n", s, "from the offset, mid-segment")
	s, err = r.ReadString('\n')
	require.NoError(t, err)
	assert.Equal(t, "three\n", s)
	tl.Consumed(int64(len("one\ntwo\nthree\n")))
	offs, err := l.segments()
	require.NoError(t, err)
	assert.NotContains(t, offs, int64(0), "one before the offset read from goes")
	assert.NotContains(t, offs, int64(4), "and one read past")
	assert.Contains(t, offs, int64(14))

	done := make(chan error, 1)
	go func() { _, err := r.ReadString('\n'); done <- err }()
	require.NoError(t, tl.Close())
	assert.ErrorIs(t, <-done, errTailClosed, "a read waiting for more ends at Close")
	require.NoError(t, w.Close())
}

func TestLayoutReadsWhatTheWrapperWrote(t *testing.T) {
	t.Parallel()
	l := layout{dir: t.TempDir()}
	_, ok, err := l.exitStatus()
	require.NoError(t, err)
	assert.False(t, ok)
	require.NoError(t, os.WriteFile(l.path(exitFile), []byte("nope"), 0o600))
	_, _, err = l.exitStatus()
	assert.Error(t, err)
	assert.Empty(t, l.stderr())
	for _, name := range []string{"out.zz", "out.-1", "other"} {
		require.NoError(t, os.WriteFile(l.path(name), nil, 0o600))
	}
	offs, err := l.segments()
	require.NoError(t, err)
	assert.Empty(t, offs, "only out.<hex offset> is a segment")
}

func TestConcurrentWritesOfOneFileEachLandWhole(t *testing.T) {
	t.Parallel()
	const writers, rounds = 8, 20
	path := filepath.Join(t.TempDir(), exitFile)
	var contents []string
	for i := range writers {
		contents = append(contents, strings.Repeat(string(rune('a'+i)), 1000*(i+1)))
	}
	for range rounds {
		var wg sync.WaitGroup
		start := make(chan struct{})
		errs := make([]error, writers)
		for i, c := range contents {
			wg.Go(func() {
				<-start
				errs[i] = writeFile(path, []byte(c))
			})
		}
		close(start)
		wg.Wait()
		for _, err := range errs {
			require.NoError(t, err)
		}
		got, err := os.ReadFile(path) // #nosec G304 -- the test's temp dir
		require.NoError(t, err)
		require.True(t, slices.Contains(contents, string(got)), "one writer's whole content, not a mix")
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	require.NoError(t, err)
	assert.Len(t, entries, 1, "no temp file left")
}
