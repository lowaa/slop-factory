package agents

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
)

// A store write with no caller's context to bound it (a TUI driver's
// Pointer) is bounded on the injected clock, so a hung write can't hang its
// caller; and the write that compensates for one that timed out gets a
// deadline of its own, not the spent one. Stop's cancel of the manager's
// context doesn't cut either short.
func TestEachStoreWriteHasItsOwnDeadline(t *testing.T) {
	t.Parallel()
	clk := clock.NewFake(time.Unix(0, 0))
	cfg := &config.Config{}
	m := newManager(&Options{Config: cfg, Concurrency: cfg, Clock: clk})
	m.cancelBase()
	entered := make(chan struct{})
	timedOut := make(chan error, 1)
	go func() {
		timedOut <- m.storeWrite(func(ctx context.Context) error {
			close(entered)
			<-ctx.Done()
			return ctx.Err()
		})
	}()
	<-entered
	clk.Advance(storeWriteTimeout)
	require.ErrorIs(t, <-timedOut, context.DeadlineExceeded, "bounded")

	err := m.storeWrite(func(ctx context.Context) error { return ctx.Err() })
	assert.NoError(t, err, "the next write has time of its own")
}
