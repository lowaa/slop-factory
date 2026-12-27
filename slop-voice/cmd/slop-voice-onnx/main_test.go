package main

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protowire"

	"github.com/lowaa/slop-factory/slop-voice/internal/onnx"
	"github.com/lowaa/slop-factory/slop-voice/internal/onnxhost"
)

// realEngine names the directory that engines/onnx.sh installed to.
const realEngine = "SLOP_VOICE_REAL_ONNX"

// TestMain is the engine when a test runs a copy of it under that name.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == onnx.Program {
		main()
	}
	os.Exit(m.Run())
}

// field and number encode one field of a protobuf message.
func field(id protowire.Number, value []byte) []byte {
	return protowire.AppendBytes(protowire.AppendTag(nil, id, protowire.BytesType), value)
}

func number(id protowire.Number, v uint64) []byte {
	return protowire.AppendVarint(protowire.AppendTag(nil, id, protowire.VarintType), v)
}

func join(parts ...[]byte) (all []byte) {
	for _, p := range parts {
		all = append(all, p...)
	}
	return all
}

const (
	float  = 1
	int64s = 7
	truth  = 9
)

func node(op string, in, out []string, attributes ...[]byte) []byte {
	var n []byte
	for _, name := range in {
		n = append(n, field(1, []byte(name))...)
	}
	for _, name := range out {
		n = append(n, field(2, []byte(name))...)
	}
	return field(1, join(n, field(4, []byte(op)), join(attributes...)))
}

// input and output declare a tensor: a vector of any length, or a scalar.
func input(name string, kind uint64, scalar bool) []byte {
	return field(11, tensor(name, kind, scalar))
}
func output(name string, kind uint64, scalar bool) []byte {
	return field(12, tensor(name, kind, scalar))
}

func tensor(name string, kind uint64, scalar bool) []byte {
	shape := field(2, field(1, field(2, []byte("n"))))
	if scalar {
		shape = field(2, nil)
	}
	return join(field(1, []byte(name)), field(2, field(1, join(number(1, kind), shape))))
}

func modelOf(graph ...[]byte) []byte {
	return join(number(1, 8), field(7, join(join(graph...), field(2, []byte("test")))), field(8, number(2, 17)))
}

// addModel is z = x + float(y).
func addModel() []byte {
	to := field(5, join(field(1, []byte("to")), number(3, float), number(20, 2)))
	return modelOf(
		node("Cast", []string{"y"}, []string{"f"}, to), node("Add", []string{"x", "f"}, []string{"z"}),
		input("x", float, false), input("y", int64s, false), output("z", float, false),
	)
}

// endlessModel goes on adding x to itself y times.
func endlessModel() []byte {
	body := join(
		node("Identity", []string{"more"}, []string{"go"}), node("Add", []string{"v", "v"}, []string{"w"}), field(2, []byte("body")),
		input("i", int64s, true), input("more", truth, true), input("v", float, false),
		output("go", truth, true), output("w", float, false),
	)
	return modelOf(
		node("Loop", []string{"y", "", "x"}, []string{"z"}, field(5, join(field(1, []byte("body")), field(6, body), number(20, 5)))),
		input("x", float, false), input("y", int64s, false), output("z", float, false),
	)
}

// wholeModel answers with whole numbers.
func wholeModel() []byte {
	return modelOf(node("Identity", []string{"y"}, []string{"z"}), input("x", float, false), input("y", int64s, false), output("z", int64s, false))
}

type rig struct {
	*onnx.Session
	engine *onnx.Engine
	bin    string
	dir    string // everything the engine could take for a home
}

// real is where the real engine is.
func real(t testing.TB) string {
	t.Helper()
	dir := os.Getenv(realEngine)
	if dir == "" {
		t.Skipf("%s isn't set: engines/onnx.sh installs what it needs", realEngine)
	}
	return dir
}

// program is a directory with a copy of this test as the engine. A link
// wouldn't do: the engine looks for the library beside its real file.
func program(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	self, err := os.ReadFile(os.Args[0])
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, onnx.Program), self, 0o700)) // #nosec G306 G703 -- a program, the test's own
	return dir
}

func start(t *testing.T) *rig {
	t.Helper()
	from := real(t)
	bin, home := program(t), t.TempDir()
	require.NoError(t, os.Symlink(filepath.Join(from, library), filepath.Join(bin, library)))
	e := onnx.New(&onnx.Options{Dir: bin, Env: []string{
		"HOME=" + home, "XDG_CACHE_HOME=" + home, "TMPDIR=" + home, "GORACE=atexit_sleep_ms=0",
		"GOCOVERDIR=" + os.Getenv("GOCOVERDIR"),
	}})
	t.Cleanup(func() { assert.NoError(t, e.Close()) })
	r := &rig{engine: e, bin: bin, dir: home}
	r.Session = r.load(t, addModel())
	return r
}

func (r *rig) load(t *testing.T, model []byte, inner ...string) *onnx.Session {
	t.Helper()
	path := filepath.Join(r.bin, "model.onnx")
	require.NoError(t, os.WriteFile(path, model, 0o600))
	s, err := r.engine.Load(t.Context(), &onnx.Model{Path: path, Threads: 2, Inputs: []string{"x", "y"}, Outputs: []string{"z"}, Inner: inner})
	require.NoError(t, err)
	return s
}

func (r *rig) add(ctx context.Context, x []float32, y []int64) ([]*onnx.Tensor, error) {
	return r.Run(ctx, &onnx.Tensor{Shape: []int64{int64(len(x))}, Float32: x}, &onnx.Tensor{Shape: []int64{int64(len(y))}, Int64: y})
}

func TestRunsAModel(t *testing.T) {
	r := start(t)
	z, err := r.add(t.Context(), []float32{1.5, 2}, []int64{1, -5})
	require.NoError(t, err)
	assert.Equal(t, []*onnx.Tensor{{Shape: []int64{2}, Float32: []float32{2.5, -3}}}, z)

	_, err = r.add(t.Context(), []float32{1, 2, 3}, []int64{1, 2})
	require.ErrorIs(t, err, onnx.ErrFailed)
	_, err = r.Run(t.Context(), &onnx.Tensor{Shape: []int64{9}, Float32: []float32{1}}, &onnx.Tensor{Shape: []int64{1}, Int64: []int64{1}})
	require.ErrorIs(t, err, onnx.ErrFailed)
	_, err = r.engine.Load(t.Context(), &onnx.Model{Path: "/none.onnx", Threads: 1, Inputs: []string{"x"}, Outputs: []string{"z"}})
	require.ErrorIs(t, err, onnx.ErrFailed)

	z, err = r.add(t.Context(), []float32{1}, []int64{1})
	require.NoError(t, err)
	assert.Equal(t, []float32{2}, z[0].Float32)
	require.NoError(t, r.Close())
}

func TestHandsOutWhatAModelWorksOutOnTheWay(t *testing.T) {
	r := start(t)
	r.Session = r.load(t, addModel(), "f")
	z, err := r.add(t.Context(), []float32{1.5, 2}, []int64{1, -5})
	require.NoError(t, err)
	assert.Equal(t, []*onnx.Tensor{{Shape: []int64{2}, Float32: []float32{2.5, -3}}, {Shape: []int64{2}, Float32: []float32{1, -5}}}, z)
	_, err = r.engine.Load(t.Context(), &onnx.Model{Path: filepath.Join(r.bin, "model.onnx"), Threads: 1, Inputs: []string{"x", "y"}, Outputs: []string{"z"}, Inner: []string{"none"}})
	require.ErrorIs(t, err, onnx.ErrFailed)
	for _, path := range []string{filepath.Join(r.bin, "absent.onnx"), r.bin} {
		_, err = r.engine.Load(t.Context(), &onnx.Model{Path: path, Threads: 1, Inputs: []string{"x", "y"}, Outputs: []string{"z"}, Inner: []string{"f"}})
		require.ErrorIs(t, err, onnx.ErrFailed, "%s can't be read", path)
	}
	r.Session = r.load(t, addModel(), "y")
	_, err = r.add(t.Context(), []float32{1}, []int64{1})
	require.ErrorIs(t, err, onnx.ErrFailed, "of whole numbers, which only shows now")
}

// In this process, where it is certain that the run gets under way.
func TestStopsARunThatIsCancelled(t *testing.T) {
	r, err := newRuntime(filepath.Join(real(t), library))
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "model.onnx")
	require.NoError(t, os.WriteFile(path, endlessModel(), 0o600))
	s, err := r.Load(&onnxhost.Model{Path: path, Threads: 1, Inputs: []string{"x", "y"}, Outputs: []string{"z"}})
	require.NoError(t, err)
	defer func() { assert.NoError(t, s.Close()) }()
	run := func(ctx context.Context, times int64) ([]*onnx.Tensor, error) {
		return s.Run(ctx, []*onnx.Tensor{{Shape: []int64{1}, Float32: []float32{1}}, {Shape: []int64{1}, Int64: []int64{times}}})
	}
	z, err := run(t.Context(), 3)
	require.NoError(t, err)
	assert.Equal(t, []float32{8}, z[0].Float32)
	over, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = run(over, math.MaxInt64)
	require.Error(t, err)
}

func TestTakesOnlyFloatsForAnAnswer(t *testing.T) {
	whole := &rig{Session: start(t).load(t, wholeModel())}
	_, err := whole.add(t.Context(), []float32{1}, []int64{1})
	require.ErrorIs(t, err, onnx.ErrFailed)
}

func TestEndsWithoutTheLibrary(t *testing.T) {
	e := onnx.New(&onnx.Options{Dir: program(t)})
	_, err := e.Load(t.Context(), &onnx.Model{Path: "/none"})
	require.ErrorIs(t, err, onnx.ErrCrashed)
	require.NoError(t, e.Close())
}

// Later versions of ONNX Runtime report to Microsoft, and keep a database and
// a device ID for it.
func TestConnectsToNothingAndWritesNothing(t *testing.T) {
	r := start(t)
	_, err := r.add(t.Context(), []float32{1}, []int64{1})
	require.NoError(t, err)
	pid := engineOf(t)
	fds := filepath.Join("/proc", pid, "fd")
	open, err := os.ReadDir(fds)
	require.NoError(t, err)
	require.NotEmpty(t, open)
	for _, fd := range open {
		to, err := os.Readlink(filepath.Join(fds, fd.Name()))
		if err == nil {
			assert.False(t, strings.HasPrefix(to, "socket:"), "a socket is open")
		}
	}
	require.NoError(t, r.engine.Close())
	left, err := os.ReadDir(r.dir)
	require.NoError(t, err)
	assert.Empty(t, left)
}

// engineOf is the process ID of this test's one child.
func engineOf(t *testing.T) string {
	t.Helper()
	tasks, err := filepath.Glob("/proc/self/task/*/children")
	require.NoError(t, err)
	var all []string
	for _, path := range tasks {
		raw, err := os.ReadFile(path) // #nosec G304 -- from /proc
		if err == nil {
			all = append(all, strings.Fields(string(raw))...)
		}
	}
	require.Len(t, all, 1)
	_, err = strconv.Atoi(all[0])
	require.NoError(t, err)
	return all[0]
}

func BenchmarkCall(b *testing.B) {
	from := real(b)
	path := filepath.Join(b.TempDir(), "add.onnx")
	require.NoError(b, os.WriteFile(path, addModel(), 0o600))
	e := onnx.New(&onnx.Options{Dir: from})
	defer func() { _ = e.Close() }()
	s, err := e.Load(b.Context(), &onnx.Model{Path: path, Threads: 1, Inputs: []string{"x", "y"}, Outputs: []string{"z"}})
	require.NoError(b, err)
	x, y := &onnx.Tensor{Shape: []int64{512}, Float32: make([]float32, 512)}, &onnx.Tensor{Shape: []int64{512}, Int64: make([]int64, 512)}
	for b.Loop() {
		_, err := s.Run(b.Context(), x, y)
		require.NoError(b, err)
	}
}
