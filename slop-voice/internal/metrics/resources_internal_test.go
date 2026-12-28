package metrics

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// kernel lays processes out as procfs does.
type kernel struct {
	t   *testing.T
	dir string
}

// running is a process, with its times in ticks.
type running struct {
	pid, parent               int
	name                      string
	start, cpu, reaped, pages int
}

func (k *kernel) run(p *running) {
	k.t.Helper()
	dir := filepath.Join(k.dir, strconv.Itoa(p.pid))
	require.NoError(k.t, os.MkdirAll(dir, 0o700))
	stat := fmt.Sprintf("%d (%s) S %d 1 1 0 -1 0 0 0 0 0 %d 0 %d 0 20 0 1 0 %d 999 %d 0 0", p.pid, p.name, p.parent, p.cpu, p.reaped, p.start, p.pages)
	require.NoError(k.t, os.WriteFile(filepath.Join(dir, "stat"), []byte(stat), 0o600))
}

func (k *kernel) end(pid int) {
	require.NoError(k.t, os.RemoveAll(filepath.Join(k.dir, strconv.Itoa(pid))))
}

func TestUsage(t *testing.T) {
	t.Parallel()
	k := &kernel{t: t, dir: t.TempDir()}
	u := newUsage(k.dir)
	require.NoError(t, os.MkdirAll(filepath.Join(k.dir, "sys"), 0o700))
	now := func() map[string]float64 { cpu, _ := u.now(); return cpu }

	k.run(&running{u.self, 1, "slop-voice", 10, 200, 0, 1000})
	k.run(&running{9001, u.self, "slop-voice-onnx", 11, 300, 0, 50})
	k.run(&running{9002, u.self, "slop-voice-onnx", 11, 100, 0, 50})
	k.run(&running{9003, u.self, "a ) (b", 11, 100, 0, 1})
	k.run(&running{9004, 9003, "whisper-server", 12, 700, 0, 7})
	k.run(&running{9006, u.self, "transcribe-host", 12, 300, 0, 3})
	k.run(&running{9005, 1, "whisper-server", 12, 9900, 0, 7}) // somebody else's
	cpu, memory := u.now()
	assert.Equal(t, map[string]float64{"slop_voice": 2, "onnx": 4, "whisper": 7, "transcribe": 3, "other": 1, "ended": 0}, cpu)
	page := float64(os.Getpagesize())
	assert.Equal(t, map[string]float64{"slop_voice": 1000 * page, "onnx": 100 * page, "whisper": 7 * page, "transcribe": 3 * page, "other": page}, memory)

	// An engine crashes having used 1 s more, and another takes its number.
	// A harness has come and gone meanwhile, using 2 s.
	k.run(&running{9001, u.self, "slop-voice-onnx", 99, 50, 0, 50})
	k.run(&running{u.self, 1, "slop-voice", 10, 250, 300 + 100 + 200, 1000})
	assert.Equal(t, map[string]float64{"slop_voice": 2.5, "onnx": 4.5, "whisper": 7, "transcribe": 3, "other": 1, "ended": 3}, now())

	was := now()
	k.end(9002)
	assert.Equal(t, was, now(), "nothing is taken back when one ends")
	k.end(u.self)
	assert.Equal(t, was, now(), "nor when nothing can be read")
}

func TestOwnUsage(t *testing.T) {
	t.Parallel()
	cpu, memory := newUsage("").now()
	assert.Contains(t, maps.Collect(maps.All(cpu)), itself)
	assert.Greater(t, memory[itself], 1e6)
}
