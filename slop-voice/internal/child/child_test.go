package child_test

import (
	"bufio"
	"errors"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/lowaa/slop-factory/slop-voice/internal/child"
)

const (
	role = "CHILD_TEST_ROLE"
	// noExitSleep saves the second that the race detector adds to a process's end.
	noExitSleep = "GORACE=atexit_sleep_ms=0"
)

// TestMain lets the test binary be the child.
func TestMain(m *testing.M) {
	switch os.Getenv(role) {
	case "echo":
		_, _ = io.Copy(os.Stdout, os.Stdin)
	case "environment":
		_, _ = os.Stdout.WriteString(strings.Join(os.Environ(), "\n"))
	case "stubborn":
		signal.Ignore(syscall.SIGTERM)
		_, _ = os.Stdout.WriteString("ready\n")
		select {}
	case "parent":
		p, err := child.Start(&child.Options{Path: os.Args[0], Env: []string{role + "=wait"}})
		if err != nil {
			os.Exit(1)
		}
		_, _ = os.Stdout.WriteString(strconv.Itoa(p.Pid) + "\n")
		select {}
	case "wait":
		select {}
	default:
		os.Exit(m.Run())
	}
}

func start(t *testing.T, as string, o child.Options) *child.Process {
	t.Helper()
	o.Path, o.Env = os.Args[0], append(o.Env, noExitSleep, role+"="+as)
	p, err := child.Start(&o)
	require.NoError(t, err)
	t.Cleanup(p.Kill)
	return p
}

func TestTalksAndEndsWithItsStdin(t *testing.T) {
	p := start(t, "echo", child.Options{Pipes: true, Grace: time.Hour})
	_, err := io.WriteString(p.In, "hello\n")
	require.NoError(t, err)
	line, err := bufio.NewReader(p.Out).ReadString('\n')
	require.NoError(t, err)
	assert.Equal(t, "hello\n", line)
	p.Stop()
	_, err = p.Out.Read(make([]byte, 1))
	require.ErrorIs(t, err, io.EOF)
}

func TestGetsOnlyTheEnvironmentItIsGiven(t *testing.T) {
	t.Setenv("SOME_API_KEY", "secret")
	p := start(t, "environment", child.Options{Pipes: true, Env: []string{"A=b"}})
	all, err := io.ReadAll(p.Out)
	require.NoError(t, err)
	assert.Equal(t, "A=b\n"+noExitSleep+"\n"+role+"=environment", string(all))
}

func TestWithoutPipesItIsAskedToEnd(t *testing.T) {
	p := start(t, "wait", child.Options{Grace: time.Hour})
	p.Stop()
	<-p.Done()
}

func TestIsKilledIfItWontEnd(t *testing.T) {
	p := start(t, "stubborn", child.Options{Pipes: true, Grace: time.Millisecond})
	_, err := bufio.NewReader(p.Out).ReadString('\n')
	require.NoError(t, err)
	p.Stop()
	<-p.Done()
}

func TestLeavesNoCoreFile(t *testing.T) {
	p := start(t, "wait", child.Options{})
	var limit unix.Rlimit
	require.NoError(t, unix.Prlimit(p.Pid, unix.RLIMIT_CORE, nil, &limit))
	assert.Equal(t, unix.Rlimit{}, limit)
}

// It ends with its parent, even one that is killed.
func TestEndsWithItsParent(t *testing.T) {
	parent := exec.Command(os.Args[0]) // #nosec G204 -- the test itself
	parent.Env = []string{role + "=parent"}
	out, err := parent.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, parent.Start())
	line, err := bufio.NewReader(out).ReadString('\n')
	require.NoError(t, err)
	pid, err := strconv.Atoi(strings.TrimSpace(line))
	require.NoError(t, err)
	watch, err := unix.PidfdOpen(pid, 0)
	require.NoError(t, err)
	defer func() { _ = unix.Close(watch) }()
	require.NoError(t, parent.Process.Kill())
	_ = parent.Wait()
	// The pidfd is readable once the process has ended.
	n, err := unix.Poll([]unix.PollFd{{Fd: int32(watch), Events: unix.POLLIN}}, 10_000) // #nosec G115 -- a file descriptor
	require.NoError(t, err)
	assert.Equal(t, 1, n, "the child is still there")
}

func TestSaysThatTheEngineIsNotInstalled(t *testing.T) {
	_, err := child.Start(&child.Options{Path: filepath.Join(t.TempDir(), "none"), Pipes: true})
	require.ErrorIs(t, err, child.ErrNotInstalled)
}

func TestSaysWhenItCannotStart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "engine")
	require.NoError(t, os.WriteFile(path, nil, 0o600))
	_, err := child.Start(&child.Options{Path: path})
	require.ErrorIs(t, err, syscall.EACCES)
	assert.NotErrorIs(t, err, child.ErrNotInstalled)
}

type instance struct {
	done    chan struct{}
	stopped int
}

func (i *instance) Done() <-chan struct{} { return i.done }
func (i *instance) Stop()                 { i.stopped++ }

func TestKeptStartsWhenNeededAndAfterACrash(t *testing.T) {
	var made []*instance
	k := child.Keep(func() (*instance, error) {
		made = append(made, &instance{done: make(chan struct{})})
		return made[len(made)-1], nil
	})
	assert.Empty(t, made)
	for range 2 {
		got, err := k.Get()
		require.NoError(t, err)
		assert.Same(t, made[0], got)
	}
	close(made[0].done)
	got, err := k.Get()
	require.NoError(t, err)
	assert.Same(t, made[1], got)
	k.Close()
	assert.Equal(t, 1, made[1].stopped)
	_, err = k.Get()
	require.ErrorIs(t, err, child.ErrClosed)
	assert.Len(t, made, 2)
}

func TestKeptTriesAgainAfterAFailedStart(t *testing.T) {
	fail := errors.New("no")
	k := child.Keep(func() (*instance, error) { return &instance{done: make(chan struct{})}, fail })
	_, err := k.Get()
	require.ErrorIs(t, err, fail)
	fail = nil
	_, err = k.Get()
	require.NoError(t, err)
}
