package kokoro_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/testfifo"
	"github.com/lowaa/slop-factory/slop-voice/internal/kokorotest"
	"github.com/lowaa/slop-factory/slop-voice/internal/onnx"
	"github.com/lowaa/slop-factory/slop-voice/internal/onnxhost"
)

// standIn is a directory with this test's own program as the engine: its
// TestMain calls runStandIn first. lengths is what is odd about those of its
// phonemes, or "".
func standIn(t testing.TB, lengths string) *engineLog {
	t.Helper()
	dir := t.TempDir()
	if lengths != "" {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "lengths"), []byte(lengths), 0o600))
	}
	self, err := os.Executable()
	require.NoError(t, err)
	require.NoError(t, os.Symlink(self, filepath.Join(dir, onnx.Program)))
	// Held by the test, so the engine's write never waits and is never
	// missed.
	return &engineLog{Dir: dir, stuck: testfifo.Held(t, filepath.Join(dir, "stuck"))}
}

// engineLog is an engine's directory.
type engineLog struct {
	Dir   string
	stuck *testfifo.FIFO
}

// Spoken is what was synthesised: for each piece its voice, rate and phonemes.
func (l *engineLog) Spoken(t testing.TB) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(l.Dir, "spoken"))
	require.NoError(t, err)
	return strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
}

// Stuck waits until the engine is at a piece with "!" in it, which it only
// leaves when it is cancelled or ends.
func (l *engineLog) Stuck(t testing.TB) {
	t.Helper()
	_, err := l.stuck.ReadLine(t.Context())
	require.NoError(t, err)
}

// runStandIn is the engine, if this process was started as one.
func runStandIn() {
	if filepath.Base(os.Args[0]) != onnx.Program {
		return
	}
	dir := filepath.Dir(os.Args[0])
	_ = onnxhost.Serve(os.Stdin, os.Stdout, &runtime{dir: dir}) // the parent is gone either way
	exit()
}

// exit ends the process as os.Exit does, but for the second that the race
// detector would wait.
func exit() { _, _, _ = syscall.RawSyscall(syscall.SYS_EXIT_GROUP, 0, 0, 0) }

type runtime struct{ dir string }

func (r *runtime) Load(m *onnxhost.Model) (onnxhost.Session, error) {
	switch filepath.Base(m.Path) {
	case "g2p-encoder.onnx":
		return run(func(_ context.Context, in []*onnxhost.Tensor) (*onnxhost.Tensor, error) {
			// Passed to the decoder: the letters.
			t := &onnxhost.Tensor{Shape: []int64{int64(len(in[0].Int64))}}
			for _, id := range in[0].Int64 {
				t.Float32 = append(t.Float32, float32(id))
			}
			return t, nil
		}), nil
	case "g2p-decoder.onnx":
		return run(decode), nil
	}
	how, err := os.ReadFile(filepath.Join(r.dir, "lengths"))
	switch {
	case string(how) == "unknown" && m.Inner != nil:
		return nil, errors.New("it has no such value")
	case string(how) == "of another type" && m.Inner != nil:
		return run(func(context.Context, []*onnxhost.Tensor) (*onnxhost.Tensor, error) {
			return nil, errors.New("output 1 isn't float32")
		}), nil
	case string(how) == "ignored" || m.Inner == nil:
		return run(r.speak), nil
	case string(how) == "wrong":
		return timed{run(func(ctx context.Context, in []*onnxhost.Tensor) (*onnxhost.Tensor, error) {
			t, err := r.speak(ctx, in)
			if t != nil {
				t.Float32 = t.Float32[1:]
			}
			return t, err
		})}, nil
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return nil, err
	}
	return timed{run(r.speak)}, nil
}

// decode guesses "GˈEs" for whatever starts with a g, and nothing otherwise.
func decode(_ context.Context, in []*onnxhost.Tensor) (*onnxhost.Tensor, error) {
	const end, phonemes = 2, 6
	next := []int{3, 4, 5, end}[min(len(in[0].Int64)-1, 3)]
	if letters := in[1].Float32; letters[1] != 3 {
		next = end
	}
	t := &onnxhost.Tensor{Shape: []int64{1, int64(len(in[0].Int64)), phonemes}, Float32: make([]float32, len(in[0].Int64)*phonemes)}
	t.Float32[len(t.Float32)-phonemes+next] = 1
	return t, nil
}

// speak makes a tenth of a second for each phoneme, with silence around it.
func (r *runtime) speak(ctx context.Context, in []*onnxhost.Tensor) (*onnxhost.Tensor, error) {
	all := []rune(kokorotest.Phonemes)
	var said strings.Builder
	for _, id := range in[0].Int64[1 : len(in[0].Int64)-1] {
		said.WriteRune(all[id-1])
	}
	if in[1].Float32[1] != float32(len(in[0].Int64)-2) {
		return nil, errors.New("the style isn't the one for this length")
	}
	voice := strconv.Itoa(int(in[1].Float32[0]))
	rate := map[float32]string{1: "", 1.5: " fast"}[in[2].Float32[0]]
	if err := r.log("voice " + voice + rate + ": " + said.String()); err != nil {
		return nil, err
	}
	switch {
	case strings.Contains(said.String(), "!"):
		f, err := os.OpenFile(filepath.Join(r.dir, "stuck"), os.O_WRONLY, 0)
		if err != nil {
			return nil, err
		}
		_, _ = f.WriteString("stuck\n")
		_ = f.Close()
		<-ctx.Done()
		return nil, ctx.Err()
	case strings.Contains(said.String(), "?"):
		exit()
	}
	wave := make([]float32, 24000)
	for range said.Len() {
		wave = append(wave, make([]float32, 2400)...)
	}
	for i := 24000; i < len(wave); i++ {
		wave[i] = 0.5
	}
	return &onnxhost.Tensor{Shape: []int64{int64(len(wave) + 24000)}, Float32: append(wave, make([]float32, 24000)...)}, nil
}

func (r *runtime) log(line string) error {
	f, err := os.OpenFile(filepath.Join(r.dir, "spoken"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	_, err = f.WriteString(line + "\n")
	return err
}

// timed is speak, with how long each phoneme is.
type timed struct{ run }

func (r timed) Run(ctx context.Context, in []*onnxhost.Tensor) ([]*onnxhost.Tensor, error) {
	out, err := r.run.Run(ctx, in)
	if err != nil {
		return nil, err
	}
	n := len(in[0].Int64)
	lengths, all := make([]float32, n), []rune(kokorotest.Phonemes)
	lengths[0], lengths[n-1] = 40, 40
	for i, id := range in[0].Int64[1 : n-1] {
		lengths[i+1] = 4 * float32(utf8.RuneLen(all[id-1]))
	}
	return append(out, &onnxhost.Tensor{Shape: []int64{int64(n)}, Float32: lengths}), nil
}

type run func(ctx context.Context, in []*onnxhost.Tensor) (*onnxhost.Tensor, error)

func (r run) Run(ctx context.Context, in []*onnxhost.Tensor) ([]*onnxhost.Tensor, error) {
	t, err := r(ctx, in)
	if err != nil {
		return nil, err
	}
	return []*onnxhost.Tensor{t}, nil
}

func (run) Close() error { return nil }
