package proc_test

import (
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/dev-tools/gate/internal/proc"
)

func TestMemoryIsTheWholeTrees(t *testing.T) {
	t.Parallel()
	// tail keeps a last line it hasn't seen the end of: all 100 MB of it. The
	// parenthesis in its name must not confuse the reading of /proc.
	s := newScript(t, `(head -c 100000000 /dev/zero; echo on >&2; cat) | (exec -a 'a) b' tail -n1 >/dev/null)`)
	s.Command[0] = "bash"
	var peak float64
	s.MeasureEvery = time.Millisecond
	s.Measure = func(pid int) float64 {
		gb := proc.TreeGB(pid)
		if peak = max(peak, gb); peak > 0.09 {
			_ = s.in.Close()
		}
		return gb
	}
	o := s.Run()
	assert.Zero(t, o.Code)
	assert.InDelta(t, 0.1, o.PeakGB, 0.03)
}

func TestMemoryOfNothing(t *testing.T) {
	t.Parallel()
	assert.Zero(t, proc.TreeGB(-1))
	kept := make([]byte, 1<<20)
	assert.Greater(t, proc.TreeGB(os.Getpid()), 0.0)
	runtime.KeepAlive(kept)
}

func TestTheMachineHasMemory(t *testing.T) {
	t.Parallel()
	assert.Greater(t, proc.MachineGB(), 0.1)
}
