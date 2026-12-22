package proc_test

import (
	"bufio"
	"bytes"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/dev-tools/gate/internal/proc"
)

// long is a limit no test reaches.
const long = time.Minute

// script is a shell script under a Runner, talked to through its pipes.
type script struct {
	*proc.Runner
	stop chan os.Signal
	in   *os.File // closing it ends a script that reads
	out  *os.File
	warn *bytes.Buffer
	done chan *proc.Outcome
}

func newScript(t *testing.T, text string) *script {
	t.Helper()
	childIn, in, err := os.Pipe()
	require.NoError(t, err)
	out, childOut, err := os.Pipe()
	require.NoError(t, err)
	s := &script{stop: make(chan os.Signal, 1), in: in, out: out, warn: &bytes.Buffer{}, done: make(chan *proc.Outcome, 1)}
	s.Runner = &proc.Runner{
		Command: []string{"sh", "-c", text}, Env: os.Environ(), In: childIn, Out: childOut, Err: childOut,
		Limit: long, Grace: long, Measure: func(int) float64 { return 0 }, MeasureEvery: long,
		Stop: s.stop, Warn: s.warn,
	}
	t.Cleanup(func() {
		for _, f := range []*os.File{childIn, in, out} {
			_ = f.Close()
		}
	})
	return s
}

// begin runs it, and leaves the write end of its output to it alone.
func (s *script) begin() *bufio.Reader {
	go func() {
		s.done <- s.Run()
		_ = s.Out.Close()
	}()
	return bufio.NewReader(s.out)
}

func (s *script) line(t *testing.T, out *bufio.Reader) string {
	t.Helper()
	require.NoError(t, s.out.SetReadDeadline(time.Now().Add(long)))
	line, err := out.ReadString('\n')
	require.NoError(t, err)
	return strings.TrimSpace(line)
}

// gone waits for every process that has its output open to end.
func (s *script) gone(t *testing.T, out *bufio.Reader) {
	t.Helper()
	require.NoError(t, s.out.SetReadDeadline(time.Now().Add(long)))
	_, err := io.Copy(io.Discard, out)
	require.NoError(t, err, "every process of the tree ends")
}

func TestExitCodes(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]int{"exit 0": 0, "exit 7": 7, "kill -9 $$": 137} {
		assert.Equal(t, want, newScript(t, text).Run().Code, text)
	}
	s := newScript(t, "")
	s.Command = []string{"./no-such-command"}
	assert.Equal(t, proc.NotStarted, s.Run().Code)
	assert.Contains(t, s.warn.String(), "gate: ")
}

func TestUsageIsTheWholeTrees(t *testing.T) {
	t.Parallel()
	s := newScript(t, `sh -c 'i=0; while [ $i -lt 100000 ]; do i=$((i+1)); done'; echo; read x`)
	readings := []float64{1, 3, 2}
	at := 0
	s.MeasureEvery = time.Millisecond
	s.Measure = func(pid int) float64 {
		if at == len(readings) {
			_ = s.in.Close() // it has been measured enough: let it end
			return 0
		}
		at++
		return readings[at-1]
	}
	o := s.Run()
	assert.Equal(t, 3.0, o.PeakGB)
	assert.Greater(t, o.CPU, time.Millisecond, "the inner shell's loop counts")
}

func TestASignalStopsTheTree(t *testing.T) {
	t.Parallel()
	s := newScript(t, `sleep 300 & echo on; wait`)
	out := s.begin()
	s.line(t, out)
	s.stop <- syscall.SIGINT
	assert.Equal(t, 130, (<-s.done).Code)
	s.gone(t, out)
}

func TestWhatIgnoresTheSignalIsKilled(t *testing.T) {
	t.Parallel()
	for name, text := range map[string]string{
		"the command": `trap '' TERM; echo on; while :; do sleep 300; done`,
		// The command itself ends at once, and leaves this one behind.
		"a child of it": `(trap '' TERM; echo on; while :; do sleep 300; done) & wait`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newScript(t, text)
			s.Grace = 50 * time.Millisecond
			out := s.begin()
			s.line(t, out)
			s.stop <- syscall.SIGTERM
			assert.Equal(t, 143, (<-s.done).Code)
			s.gone(t, out)
		})
	}
}

func TestTheLimitStopsIt(t *testing.T) {
	t.Parallel()
	s := newScript(t, `sleep 300`)
	s.Limit = 30 * time.Millisecond
	out := s.begin()
	o := <-s.done
	assert.Equal(t, proc.TimedOut, o.Code)
	assert.True(t, o.TimedOut)
	assert.Contains(t, s.warn.String(), "gate: stopped after 0.0005 min: sh -c sleep 300")
	s.gone(t, out)
}

func TestItRunsAtALowerPriority(t *testing.T) {
	t.Parallel()
	mine, err := exec.Command("nice").Output()
	require.NoError(t, err)
	nice, err := strconv.Atoi(strings.TrimSpace(string(mine)))
	require.NoError(t, err)

	s := newScript(t, "nice")
	out := s.begin()
	assert.Equal(t, strconv.Itoa(min(19, nice+5)), s.line(t, out))
	<-s.done

	after, err := exec.Command("nice").Output()
	require.NoError(t, err)
	assert.Equal(t, string(mine), string(after), "and gate itself doesn't")
}
