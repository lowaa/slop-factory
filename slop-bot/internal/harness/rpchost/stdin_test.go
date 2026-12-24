package rpchost

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/testwait"
)

// fillFIFO writes marked lines into the session's stdin FIFO until the
// kernel refuses more, leaving the copy blocked on a full harness pipe and
// the FIFO full. Each 512-byte write is at most PIPE_BUF, so lines are
// whole, and it returns the bytes written and the last line.
func fillFIFO(t *testing.T, w *wrapped) (int, string) {
	t.Helper()
	fd, err := syscall.Open(w.l.path(stdinFIFO), syscall.O_WRONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	require.NoError(t, err)
	defer func() { _ = syscall.Close(fd) }()
	total := 0
	last := ""
	for seq := 0; total < 1<<20; seq++ {
		prefix := fmt.Sprintf("%06d ", seq)
		line := prefix + strings.Repeat("x", 512-len(prefix)-1)
		chunk := []byte(line + "\n")
		n, werr := syscall.Write(fd, chunk)
		if n > 0 {
			require.Equal(t, len(chunk), n, "a write of at most PIPE_BUF was partial")
			total += n
			last = line
		}
		if werr != nil {
			if errors.Is(werr, syscall.EINTR) {
				continue
			}
			require.True(t, errors.Is(werr, syscall.EAGAIN) || errors.Is(werr, syscall.EWOULDBLOCK), "writing FIFO: %v", werr)
			return total, last
		}
	}
	t.Fatal("the FIFO never filled")
	return 0, ""
}

// lines reads out's lines into a channel, so tests wait on them under
// testwait.Recv instead of blocking the test goroutine.
func lines(out *bufio.Reader) <-chan string {
	ch := make(chan string, 16)
	go func() {
		defer close(ch)
		for {
			line, err := out.ReadString('\n')
			if err != nil {
				return
			}
			ch <- line
		}
	}()
	return ch
}

func nextLine(t *testing.T, ch <-chan string) string {
	t.Helper()
	line, ok := testwait.Recv(t, "the harness's next line", ch)
	require.True(t, ok, "the harness's output ended")
	return line
}

func shSpecIn(t *testing.T, dir, script string) *harness.LaunchSpec {
	t.Helper()
	path, err := exec.LookPath("sh")
	require.NoError(t, err)
	return &harness.LaunchSpec{Path: path, Args: []string{"-c", script}, Env: []string{"PATH=" + os.Getenv("PATH")}, Dir: dir}
}

// Everything the daemon wrote before asking for EOF reaches the harness
// first, even with the copy backed up on a full pipe and the rest still in
// the FIFO as the hold closes.
func TestTheStdinCopyPassesEverythingBeforeEOF(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	w := wrap(t, shSpecIn(t, dir, `echo ready
while [ ! -e go ]; do sleep 0.01; done
awk '{ n += length($0) + 1; last = $0 } END { printf "%d\n%s\n", n, last }'
echo EOF`), &WrapOptions{})
	ctl := w.open(ctlFIFO)
	out := lines(w.output())
	require.Equal(t, "ready\n", nextLine(t, out))

	total, last := fillFIFO(t, w)

	_, err := ctl.WriteString(ctlEOF + "\n")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go"), nil, 0o600))

	assert.Equal(t, fmt.Sprintf("%d\n", total), nextLine(t, out), "every byte arrived before EOF")
	assert.Equal(t, last+"\n", nextLine(t, out), "the last line arrived before EOF")
	assert.Equal(t, "EOF\n", nextLine(t, out))
	assert.Equal(t, 0, w.exit())
}

// A daemon that closes its end mid-message and a new one that opens it
// continues the same message: the copy neither drops the part nor repeats
// it, because the wrapper's hold keeps the FIFO from seeing EOF.
func TestTheStdinCopyKeepsAMessageAcrossADaemonRestart(t *testing.T) {
	t.Parallel()
	w := wrap(t, shSpec(t, `while IFS= read -r l; do printf '%s\n' "$l"; done; echo EOF`), &WrapOptions{})
	ctl := w.open(ctlFIFO)
	in1 := w.open(stdinFIFO)
	out := lines(w.output())
	_, err := in1.WriteString("first\nhel")
	require.NoError(t, err)
	require.NoError(t, in1.Close())

	in2 := w.open(stdinFIFO)
	_, err = in2.WriteString("lo\n")
	require.NoError(t, err)

	assert.Equal(t, "first\n", nextLine(t, out))
	assert.Equal(t, "hello\n", nextLine(t, out), "the rest of the interrupted message arrived once, whole")

	require.NoError(t, in2.Close())
	_, err = ctl.WriteString(ctlEOF + "\n")
	require.NoError(t, err)
	assert.Equal(t, "EOF\n", nextLine(t, out))
	assert.Equal(t, 0, w.exit())
}

// A harness that exits while no daemon writes ends the copy promptly: the
// wrapper returns (stop waits for the copy goroutine), and a daemon's write
// fails instead of blocking on it.
func TestTheStdinCopyEndsWhenTheHarnessExits(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	w := wrap(t, shSpecIn(t, dir, `echo up
while [ ! -e go ]; do sleep 0.01; done
exit 0`), &WrapOptions{})
	in := w.open(stdinFIFO)
	out := lines(w.output())
	require.Equal(t, "up\n", nextLine(t, out))

	require.NoError(t, os.WriteFile(filepath.Join(dir, "go"), nil, 0o600))
	assert.Equal(t, 0, w.exit(), "the wrapper ends without waiting on the idle FIFO")

	wrote := make(chan error, 1)
	go func() {
		_, err := in.Write(make([]byte, 1<<20))
		wrote <- err
	}()
	writeErr, _ := testwait.Recv(t, "the daemon's write to a gone harness to fail", wrote)
	require.Error(t, writeErr, "the daemon's writer is not left blocked by a full FIFO")
}

// A harness that exits while the copy is blocked writing a full pipe still
// ends the copy promptly and leaves no daemon writer stuck.
func TestTheStdinCopyEndsWhenItsPipeIsFullAndTheHarnessExits(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	w := wrap(t, shSpecIn(t, dir, `echo up
while [ ! -e go ]; do sleep 0.01; done
exit 0`), &WrapOptions{})
	in := w.open(stdinFIFO)
	out := lines(w.output())
	require.Equal(t, "up\n", nextLine(t, out))

	_, _ = fillFIFO(t, w)
	wrote := make(chan error, 1)
	go func() {
		_, err := in.Write(make([]byte, 1<<20))
		wrote <- err
	}()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go"), nil, 0o600))
	assert.Equal(t, 0, w.exit(), "the wrapper wakes a copy blocked writing the full pipe")
	writeErr, _ := testwait.Recv(t, "the daemon's blocked write to fail", wrote)
	require.Error(t, writeErr, "the daemon's writer is not left blocked")
}

// The wrapper still ends the copy when its session directory has been
// removed under it: the wake goes through the hold it already owns, not
// the FIFO's path.
func TestTheStdinCopyEndsWhenItsSessionDirectoryWasRemoved(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	w := wrap(t, shSpecIn(t, dir, `while [ ! -e go ]; do sleep 0.01; done
exit 0`), &WrapOptions{})
	testwait.Until(t, "the wrapper to say the harness is ready", func() bool {
		return w.l.exists(readyFile)
	})
	require.NoError(t, os.RemoveAll(w.l.dir))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go"), nil, 0o600))
	assert.Equal(t, 0, w.exit(), "the wrapper ends even with its session directory removed")
}

func TestNewStdinPipeFailsWithoutItsFIFO(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "missing")
	_, _, err := newStdinPipe(fifo)
	var pathErr *os.PathError
	require.ErrorAs(t, err, &pathErr)
	assert.Equal(t, fifo, pathErr.Path)
}

// stop after the copy has already ended on EOF leaves nothing to wake.
func TestStdinCopyStopWhenItHasAlreadyEnded(t *testing.T) {
	devnull, err := os.Open(os.DevNull)
	require.NoError(t, err)
	r, w, err := os.Pipe()
	require.NoError(t, err)
	require.NoError(t, r.Close())
	c := &stdinCopy{in: devnull, out: w, done: make(chan struct{}), stopCh: make(chan struct{})}
	go c.copy()
	c.stop(nil)
}

// A copy writing to a pipe whose reader has gone returns at once.
func TestStdinCopyEndsWhenItsPipeHasNoReader(t *testing.T) {
	dataR, dataW, err := os.Pipe()
	require.NoError(t, err)
	_, err = dataW.WriteString("data")
	require.NoError(t, err)
	require.NoError(t, dataW.Close())
	r, w, err := os.Pipe()
	require.NoError(t, err)
	require.NoError(t, r.Close())
	c := &stdinCopy{in: dataR, out: w, done: make(chan struct{}), stopCh: make(chan struct{})}
	c.copy()
}

// nodeLines reads lines from stdin with Node's readline, which waits on
// stdin with kqueue on macOS, and reports each line's sequence and length.
const nodeLines = `const readline = require('readline');
const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
rl.on('line', (line) => {
  process.stdout.write(line.slice(0, 6) + ' ' + line.length + '\n');
});
`

// The harness reads lines larger than a macOS FIFO (8 KB) on its stdin
// hundreds of times with no stall: it waits on a pipe, not on the FIFO.
func TestTheHarnessReadsLongStdinLinesOnItsPipe(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	scriptDir := t.TempDir()
	script := filepath.Join(scriptDir, "lines.js")
	require.NoError(t, os.WriteFile(script, []byte(nodeLines), 0o600))
	w := wrap(t, &harness.LaunchSpec{
		Path: node,
		Args: []string{script},
		Env:  []string{"PATH=" + os.Getenv("PATH")},
		Dir:  t.TempDir(),
	}, &WrapOptions{})
	ctl := w.open(ctlFIFO)
	in := w.open(stdinFIFO)
	t.Cleanup(func() {
		f, err := os.OpenFile(w.l.path(ctlFIFO), os.O_WRONLY|syscall.O_NONBLOCK, 0)
		if err != nil {
			return
		}
		_, _ = f.WriteString(ctlKill + "\n")
		_ = f.Close()
	})

	type reply struct {
		line string
		err  error
	}
	replies := make(chan reply, 8)
	go func() {
		r := bufio.NewReader(w.output())
		for {
			s, err := r.ReadString('\n')
			if err != nil {
				replies <- reply{err: err}
				return
			}
			replies <- reply{line: strings.TrimSuffix(s, "\n")}
		}
	}()
	lines := make(chan []byte)
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		for b := range lines {
			if _, err := in.Write(b); err != nil {
				replies <- reply{err: fmt.Errorf("writing stdin: %w", err)}
				return
			}
		}
	}()

	const each = 200
	for _, size := range []int{4 << 10, 9 << 10, 70 << 10, 1 << 20} {
		for i := 0; i < each; i++ {
			seq := fmt.Sprintf("%06d", i)
			line := []byte(strings.Repeat("x", size))
			copy(line, seq)
			line = append(line, '\n')
			lines <- line
			got, _ := testwait.Recv(t, fmt.Sprintf("Node to read line %d of %d bytes", i, size), replies)
			require.NoError(t, got.err)
			require.Equal(t, fmt.Sprintf("%s %d", seq, size), got.line)
		}
	}
	close(lines)
	<-writerDone
	require.NoError(t, in.Close())
	_, err = ctl.WriteString(ctlEOF + "\n")
	require.NoError(t, err)
	assert.Equal(t, 0, w.exit())
}
