package onnx_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/testfifo"
	"github.com/lowaa/slop-factory/slop-voice/internal/onnx"
	"github.com/lowaa/slop-factory/slop-voice/internal/onnxhost"
)

// TestMain is the engine when a test runs a copy of it under that name.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) != onnx.Program {
		os.Exit(m.Run())
	}
	if onnxhost.Serve(os.Stdin, os.Stdout, &fake{dir: os.Getenv("FAKE_DIR")}) != nil {
		os.Exit(1)
	}
}

// noExitSleep saves the second that the race detector adds to a process's end.
const noExitSleep = "GORACE=atexit_sleep_ms=0"

// fake doubles its input, or does what the model's path or the input says.
type fake struct {
	dir   string
	stuck sync.Mutex
}

func (f *fake) Load(m *onnxhost.Model) (onnxhost.Session, error) {
	switch filepath.Base(m.Path) {
	case "broken":
		return nil, errors.New("the model says: secret")
	case "deadly":
		os.Exit(3)
	case "slow", "slow-again":
		if filepath.Base(m.Path) == "slow-again" && !f.loadedBefore() {
			break
		}
		f.stuck.Lock() // for good: nothing else loads in this process
		say(f.dir, "loading")
		select {}
	}
	f.stuck.Lock()
	defer f.stuck.Unlock()
	// Counted in a file, as a crash takes the memory.
	log, err := os.OpenFile(filepath.Join(f.dir, "loads"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	defer func() { _ = log.Close() }()
	_, err = log.WriteString(filepath.Base(m.Path) + "\n")
	return &session{dir: f.dir, model: m}, err
}

func (f *fake) loadedBefore() bool {
	_, err := os.Stat(filepath.Join(f.dir, "loads"))
	return err == nil
}

type session struct {
	dir   string
	model *onnxhost.Model
}

func (*session) Close() error { return nil }

const (
	crash = -1
	fail  = -2
	wait  = -3
	none  = -4
)

func (s *session) Run(ctx context.Context, in []*onnxhost.Tensor) ([]*onnxhost.Tensor, error) {
	switch in[0].Float32[0] {
	case crash:
		os.Exit(3)
	case fail:
		return nil, errors.New("couldn't say: secret")
	case none:
		return nil, nil
	case wait:
		say(s.dir, "waiting")
		<-ctx.Done()
		say(s.dir, "cancelled")
		return nil, ctx.Err()
	}
	out := &onnxhost.Tensor{Shape: in[0].Shape}
	for i, v := range in[0].Float32 {
		out.Float32 = append(out.Float32, 2*v+float32(in[1].Int64[i]))
	}
	return []*onnxhost.Tensor{out}, nil
}

// say writes a line to the FIFO the test holds (rig.listen).
func say(dir, what string) {
	f, err := os.OpenFile(filepath.Join(dir, "says"), os.O_WRONLY, 0)
	if err != nil {
		os.Exit(4)
	}
	_, _ = f.WriteString(what + "\n")
	_ = f.Close()
}

type rig struct {
	*onnx.Engine
	dir  string
	says *testfifo.FIFO
}

func newRig(t *testing.T) *rig {
	t.Helper()
	dir := t.TempDir()
	self, err := os.Executable()
	require.NoError(t, err)
	require.NoError(t, os.Symlink(self, filepath.Join(dir, onnx.Program)))
	e := onnx.New(&onnx.Options{Dir: dir, Env: []string{"FAKE_DIR=" + dir, noExitSleep}})
	t.Cleanup(func() { assert.NoError(t, e.Close()) })
	return &rig{Engine: e, dir: dir}
}

func (r *rig) load(t *testing.T, name string) *onnx.Session {
	t.Helper()
	s, err := r.Load(t.Context(), model(name))
	require.NoError(t, err)
	return s
}

func (r *rig) loads(t *testing.T) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(r.dir, "loads"))
	require.NoError(t, err)
	return strings.Fields(string(raw))
}

func model(name string) *onnx.Model {
	return &onnx.Model{Path: "/models/" + name, Threads: 1, Inputs: []string{"x", "y"}, Outputs: []string{"z"}}
}

func run(ctx context.Context, s *onnx.Session, x float32, y int64) (*onnx.Tensor, error) {
	out, err := s.Run(ctx, &onnx.Tensor{Shape: []int64{1, 1}, Float32: []float32{x}}, &onnx.Tensor{Shape: []int64{1}, Int64: []int64{y}})
	if err != nil {
		return nil, err
	}
	return out[0], nil
}

func runs(t *testing.T, s *onnx.Session) {
	t.Helper()
	z, err := run(t.Context(), s, 1.5, -4)
	require.NoError(t, err)
	assert.Equal(t, &onnx.Tensor{Shape: []int64{1, 1}, Float32: []float32{-1}}, z)
}

func TestRunsSeveralModelsAtOnce(t *testing.T) {
	r := newRig(t)
	a, b := r.load(t, "a"), r.load(t, "b")
	var all sync.WaitGroup
	for i := range 50 {
		for _, s := range []*onnx.Session{a, b} {
			all.Go(func() {
				z, err := run(t.Context(), s, float32(i), int64(i))
				if assert.NoError(t, err) {
					assert.Equal(t, []float32{float32(3 * i)}, z.Float32)
				}
			})
		}
	}
	all.Wait()
	assert.Equal(t, []string{"a", "b"}, r.loads(t))
}

func TestACrashFailsTheCallAndTheNextOneWorks(t *testing.T) {
	r := newRig(t)
	a, b := r.load(t, "a"), r.load(t, "b")
	_, err := run(t.Context(), a, crash, 0)
	require.ErrorIs(t, err, onnx.ErrCrashed)
	runs(t, a)
	assert.Equal(t, []string{"a", "b", "a"}, r.loads(t))
	require.NoError(t, r.Ready(t.Context()))
	assert.Equal(t, []string{"a", "b", "a", "b"}, r.loads(t), "readiness loads what is still missing")
	runs(t, b)
}

func TestAnEngineThatCrashesOnAModelLeavesAnotherAlone(t *testing.T) {
	working, other := newRig(t), newRig(t)
	s := working.load(t, "a")
	_, err := other.Load(t.Context(), model("deadly"))
	require.ErrorIs(t, err, onnx.ErrCrashed)
	runs(t, s)
	assert.Equal(t, []string{"a"}, working.loads(t))
}

func TestAFailureHasNoneOfTheEnginesWords(t *testing.T) {
	r := newRig(t)
	_, err := r.Load(t.Context(), model("broken"))
	require.ErrorIs(t, err, onnx.ErrFailed)
	assert.NotContains(t, err.Error(), "secret")
	s := r.load(t, "a")
	_, err = run(t.Context(), s, fail, 0)
	require.ErrorIs(t, err, onnx.ErrFailed)
	assert.NotContains(t, err.Error(), "secret")
	_, err = run(t.Context(), s, none, 0)
	require.ErrorIs(t, err, onnx.ErrFailed, "an answer without its outputs")
	runs(t, s)
}

func TestCancellingStopsTheEngineToo(t *testing.T) {
	r := newRig(t)
	r.listen(t)
	s := r.load(t, "a")
	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan error, 1)
	go func() { _, err := run(ctx, s, wait, 0); ended <- err }()
	assert.Equal(t, "waiting", r.hears(t))
	runs(t, s) // beside it
	cancel()
	require.ErrorIs(t, <-ended, context.Canceled)
	assert.Equal(t, "cancelled", r.hears(t))
	runs(t, s)
	assert.Equal(t, []string{"a"}, r.loads(t), "nothing was restarted")
}

func TestALoadThatIsCancelledLeavesNoModelBehind(t *testing.T) {
	r := newRig(t)
	r.listen(t)
	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan error, 1)
	go func() { _, err := r.Load(ctx, model("slow")); ended <- err }()
	assert.Equal(t, "loading", r.hears(t))
	cancel()
	require.ErrorIs(t, <-ended, context.Canceled)
	runs(t, r.load(t, "a"))
}

func TestACancelledCallDoesNotWaitForAnothersLoad(t *testing.T) {
	r := newRig(t)
	r.listen(t)
	s := r.load(t, "slow-again")
	_, err := run(t.Context(), s, crash, 0)
	require.ErrorIs(t, err, onnx.ErrCrashed)
	loading, stop := context.WithCancel(t.Context())
	ended := make(chan error, 1)
	go func() { _, err := run(loading, s, 1, 1); ended <- err }()
	assert.Equal(t, "loading", r.hears(t))
	over, cancel := context.WithCancel(t.Context())
	waiting := &watched{Context: over, asked: make(chan struct{})}
	gaveUp := make(chan error, 1)
	go func() { _, err := run(waiting, s, 1, 1); gaveUp <- err }()
	<-waiting.asked
	cancel()
	require.ErrorIs(t, <-gaveUp, context.Canceled)
	stop()
	require.ErrorIs(t, <-ended, context.Canceled)
}

// watched says when something first waits for it to be over, so that a test
// can end it then rather than before.
type watched struct {
	context.Context
	once  sync.Once
	asked chan struct{}
}

func (w *watched) Done() <-chan struct{} {
	w.once.Do(func() { close(w.asked) })
	return w.Context.Done()
}

// listen makes the FIFO the engine says what it is doing on. The test
// holds it, so the engine's writes never wait and are never missed.
func (r *rig) listen(t *testing.T) {
	t.Helper()
	r.says = testfifo.Held(t, filepath.Join(r.dir, "says"))
}

func (r *rig) hears(t *testing.T) string {
	t.Helper()
	said, err := r.says.ReadLine(t.Context())
	require.NoError(t, err)
	return said
}

func TestNothingRunsOnceItIsOver(t *testing.T) {
	r := newRig(t)
	over, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := r.Load(over, model("a"))
	require.ErrorIs(t, err, context.Canceled)
	a, b := r.load(t, "a"), r.load(t, "b")
	require.NoError(t, a.Close())
	require.NoError(t, a.Close())
	_, err = run(t.Context(), a, 1, 1)
	require.ErrorIs(t, err, onnx.ErrClosed)
	runs(t, b)
	require.NoError(t, r.Close())
	_, err = run(t.Context(), b, 1, 1)
	require.ErrorIs(t, err, onnx.ErrClosed)
	require.NoError(t, b.Close())
}

func TestSaysThatTheEngineIsNotInstalled(t *testing.T) {
	_, err := onnx.New(&onnx.Options{Dir: t.TempDir()}).Load(t.Context(), model("a"))
	require.ErrorIs(t, err, onnx.ErrNotInstalled)
}
