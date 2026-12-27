package rpctest

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/testwait"
)

func fifos(t *testing.T) (in, out string) {
	t.Helper()
	dir := t.TempDir()
	in, out = filepath.Join(dir, "in"), filepath.Join(dir, "out")
	require.NoError(t, syscall.Mkfifo(in, 0o600))
	require.NoError(t, syscall.Mkfifo(out, 0o600))
	return in, out
}

// A start that failed has no relay to open the fifos' other ends: the
// fixture says why it failed, rather than wait for one.
func TestAStartThatFailedIsWhyTheFIFOsNeverOpened(t *testing.T) {
	t.Parallel()
	in, out := fifos(t)
	broken := errors.New("no such harness")
	s := &started{done: make(chan struct{}), err: broken}
	close(s.done)
	_, _, err := openFIFOs(context.Background(), s, in, out)
	require.ErrorIs(t, err, broken)
	assert.ErrorContains(t, err, "never opened its fifos")
}

// A relay that stalls between its two opens holds the fixture only as long
// as its context, whether or not the start has returned.
func TestARelayThatStallsIsGivenUpWithTheContext(t *testing.T) {
	t.Parallel()
	for name, returned := range map[string]bool{"start under way": false, "start returned": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			in, out := fifos(t)
			s := &started{done: make(chan struct{})}
			if returned {
				close(s.done)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			go func() {
				w, err := os.OpenFile(in, os.O_WRONLY, 0) // #nosec G304 -- the test's own fifo
				if assert.NoError(t, err) {
					_ = w.Close()
				}
				cancel()
			}()
			_, _, err := openFIFOs(ctx, s, in, out)
			require.ErrorIs(t, err, context.Canceled)
		})
	}
}

func TestAFIFOThatCantBeOpenedIsSaidAtOnce(t *testing.T) {
	t.Parallel()
	for name, missing := range map[string]func(in, out string) string{
		"in":  func(in, _ string) string { return in },
		"out": func(_, out string) string { return out },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			in, out := fifos(t)
			require.NoError(t, os.Remove(missing(in, out)))
			_, _, err := openFIFOs(t.Context(), &started{done: make(chan struct{})}, in, out)
			require.ErrorIs(t, err, os.ErrNotExist)
		})
	}
}

// The fixture opens in again once the relay reads out: an in that went
// meanwhile fails it, and leaves out with no writer.
func TestAnInThatGoesBeforeTheRelayIsThereIsSaid(t *testing.T) {
	t.Parallel()
	in, out := fifos(t)
	left := make(chan error, 1)
	go func() {
		// It waits for the fixture's hold of in.
		w, err := os.OpenFile(in, os.O_WRONLY, 0) // #nosec G304 -- the test's own fifo
		if err == nil {
			err = errors.Join(w.Close(), os.Remove(in))
		}
		// The relay's end, which reads to the end of the fixture's.
		_, rerr := os.ReadFile(out) // #nosec G304 -- the test's own fifo
		left <- errors.Join(err, rerr)
	}()
	_, _, err := openFIFOs(testwait.Context(t, "the relay's end of out"), &started{done: make(chan struct{})}, in, out)
	require.ErrorIs(t, err, os.ErrNotExist)
	require.NoError(t, <-left)
}
