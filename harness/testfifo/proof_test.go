package testfifo_test

// TEMPORARY (ticket 416): shows whether a reader asleep in a FIFO's open(2)
// can miss a writer that opens, writes and closes before it is scheduled.
// Removed before merging.

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// afterGone is how long a reader may take to return once its writer has
// come and gone before the round counts as a miss. A miss is then proven by
// freeing it: a writer of our own lets its open return.
const afterGone = 2 * time.Second

func TestProofAReaderInOpenMissesAWriterThatComesAndGoes(t *testing.T) {
	writers := []struct {
		name   string
		rounds int
		write  func(t *testing.T, path string)
	}{
		{"go", 2000, writeGo},
		{"sh", 300, writeSh},
	}
	for _, w := range writers {
		t.Run(w.name, func(t *testing.T) {
			missed := 0
			for range w.rounds {
				path := filepath.Join(t.TempDir(), "f")
				require.NoError(t, syscall.Mkfifo(path, 0o600))
				// opened says the reader's open has returned; it then reads to
				// the end, as the hung test does, so it holds the FIFO for as
				// long as the writer.
				opened := make(chan error, 1)
				go func() {
					f, err := os.Open(path) // #nosec G304 -- the test's own FIFO
					opened <- err
					if err == nil {
						_, _ = io.ReadAll(f)
						_ = f.Close()
					}
				}()
				w.write(t, path)
				select {
				case err := <-opened:
					require.NoError(t, err)
				case <-time.After(afterGone):
					missed++
					f, err := os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK, 0) // #nosec G304 -- the test's own FIFO
					require.NoError(t, err, "the missed reader is still in open, so a non-blocking writer can open")
					select {
					case err := <-opened:
						require.NoError(t, err)
					case <-time.After(time.Minute):
						require.FailNow(t, "a writer that stays did not free the reader either")
					}
					_ = f.Close()
				}
			}
			t.Logf("%s writer: %d of %d readers asleep in open missed it", w.name, missed, w.rounds)
			assert.Zero(t, missed)
		})
	}
}

// writeGo opens the FIFO the moment a reader is in its open (a non-blocking
// open succeeds only then), writes and closes at once.
func writeGo(t *testing.T, path string) {
	for {
		fd, err := syscall.Open(path, syscall.O_WRONLY|syscall.O_NONBLOCK, 0)
		if errors.Is(err, syscall.ENXIO) {
			time.Sleep(100 * time.Microsecond)
			continue
		}
		require.NoError(t, err)
		_, err = syscall.Write(fd, []byte("started\n"))
		require.NoError(t, err)
		require.NoError(t, syscall.Close(fd))
		return
	}
}

// writeSh is the hung test's command: a shell that opens, writes and
// closes, once the reader is in its open.
func writeSh(t *testing.T, path string) {
	time.Sleep(2 * time.Millisecond)
	require.NoError(t, exec.Command("sh", "-c", `echo started > "$0"`, path).Run()) // #nosec G204 -- fixed command
}
