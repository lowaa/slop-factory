package main

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protowire"

	"github.com/lowaa/slop-factory/slop-voice/internal/onnx"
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

// addModel is an ONNX model of z = x + float(y), for vectors of any length.
func addModel() []byte {
	const float, int64s = 1, 7
	node := func(op string, attribute []byte, out string, in ...string) []byte {
		var n []byte
		for _, name := range in {
			n = append(n, field(1, []byte(name))...)
		}
		return field(1, join(n, field(2, []byte(out)), field(4, []byte(op)), attribute))
	}
	tensor := func(id protowire.Number, name string, kind uint64) []byte {
		shape := field(2, field(1, field(2, []byte("n"))))
		return field(id, join(field(1, []byte(name)), field(2, field(1, join(number(1, kind), shape)))))
	}
	to := field(5, join(field(1, []byte("to")), number(3, float), number(20, 2)))
	graph := join(
		node("Cast", to, "f", "y"), node("Add", nil, "z", "x", "f"), field(2, []byte("add")),
		tensor(11, "x", float), tensor(11, "y", int64s), tensor(12, "z", float),
	)
	return join(number(1, 8), field(7, graph), field(8, number(2, 17)))
}

type rig struct {
	*onnx.Session
	engine *onnx.Engine
	dir    string // everything the engine could take for a home
}

func start(t *testing.T) *rig {
	t.Helper()
	real := os.Getenv(realEngine)
	if real == "" {
		t.Skipf("%s isn't set: engines/onnx.sh installs what it needs", realEngine)
	}
	bin, home := t.TempDir(), t.TempDir()
	self, err := os.ReadFile(os.Args[0])
	require.NoError(t, err)
	// A copy, as the engine looks for the library beside its real file.
	require.NoError(t, os.WriteFile(filepath.Join(bin, onnx.Program), self, 0o700)) // #nosec G306 G703 -- a program, the test's own
	require.NoError(t, os.Symlink(filepath.Join(real, library), filepath.Join(bin, library)))
	path := filepath.Join(bin, "add.onnx")
	require.NoError(t, os.WriteFile(path, addModel(), 0o600))
	e := onnx.New(&onnx.Options{Dir: bin, Env: []string{
		"HOME=" + home, "XDG_CACHE_HOME=" + home, "TMPDIR=" + home, "GORACE=atexit_sleep_ms=0",
		"GOCOVERDIR=" + os.Getenv("GOCOVERDIR"),
	}})
	t.Cleanup(func() { assert.NoError(t, e.Close()) })
	s, err := e.Load(t.Context(), &onnx.Model{Path: path, Threads: 2, Inputs: []string{"x", "y"}, Outputs: []string{"z"}})
	require.NoError(t, err)
	return &rig{Session: s, engine: e, dir: home}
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
	real := os.Getenv(realEngine)
	if real == "" {
		b.Skip(realEngine + " isn't set")
	}
	path := filepath.Join(b.TempDir(), "add.onnx")
	require.NoError(b, os.WriteFile(path, addModel(), 0o600))
	e := onnx.New(&onnx.Options{Dir: real})
	defer func() { _ = e.Close() }()
	s, err := e.Load(b.Context(), &onnx.Model{Path: path, Threads: 1, Inputs: []string{"x", "y"}, Outputs: []string{"z"}})
	require.NoError(b, err)
	x, y := &onnx.Tensor{Shape: []int64{512}, Float32: make([]float32, 512)}, &onnx.Tensor{Shape: []int64{512}, Int64: make([]int64, 512)}
	for b.Loop() {
		_, err := s.Run(b.Context(), x, y)
		require.NoError(b, err)
	}
}
