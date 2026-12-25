package testfifo_test

// TEMPORARY (ticket 416): the loop that showed a reader asleep in open(2)
// missing a shell writer on macOS (4 of 300), through a held FIFO instead.
// Removed before merging.

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/testfifo"
)

func TestProofAHeldFIFOMissesNoWriterThatComesAndGoes(t *testing.T) {
	const rounds = 600
	missed := 0
	for range rounds {
		f := testfifo.Held(t, filepath.Join(t.TempDir(), "f"))
		require.NoError(t, exec.Command("sh", "-c", `echo started > "$0"`, f.Path()).Run()) // #nosec G204 -- fixed command
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		line, err := f.ReadLine(ctx)
		cancel()
		if err != nil {
			missed++
			continue
		}
		require.Equal(t, "started", line)
		require.NoError(t, f.Close())
	}
	t.Logf("sh writer: %d of %d held FIFOs missed it", missed, rounds)
	assert.Zero(t, missed)
}
