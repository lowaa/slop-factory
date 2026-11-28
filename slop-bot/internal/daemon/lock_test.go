package daemon

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/go-clock"
)

// A lock held for a moment (a parallel fork that inherited the fd, until it
// execs; a restart's old process still exiting) is waited for, not taken
// for another daemon.
func TestALockHeldBrieflyIsWaitedFor(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "daemon.lock")
	held, err := acquireLocks(context.Background(), &lockOptions{Paths: []string{path}, Wait: -1})
	require.NoError(t, err)

	clk := clock.NewFake(time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC))
	got := make(chan error, 1)
	go func() {
		l, err := acquireLocks(context.Background(), &lockOptions{Paths: []string{path}, Wait: time.Minute, Clock: clk})
		if err == nil {
			err = l.release()
		}
		got <- err
	}()
	// The second start waiting on the clock has seen the lock held.
	blocked := make(chan struct{})
	go func() { clk.BlockUntil(1); close(blocked) }()
	select {
	case err := <-got:
		require.FailNow(t, "the second start didn't wait", "%v", err)
	case <-blocked:
	}
	require.NoError(t, held.release())
	clk.Advance(lockRetryEvery)
	assert.NoError(t, <-got)
}

func TestALockHeldPastTheWaitIsAnotherDaemon(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "daemon.lock")
	held, err := acquireLocks(context.Background(), &lockOptions{Paths: []string{path}, Wait: -1})
	require.NoError(t, err)
	t.Cleanup(func() { _ = held.release() })

	clk := clock.NewFake(time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC))
	got := make(chan error, 1)
	go func() {
		_, err := acquireLocks(context.Background(), &lockOptions{Paths: []string{path}, Wait: 2 * lockRetryEvery, Clock: clk})
		got <- err
	}()
	for range 2 {
		clk.BlockUntil(1)
		clk.Advance(lockRetryEvery)
	}
	assert.ErrorIs(t, <-got, ErrAlreadyRunning)
}

// The databases are locked where they are, not only in the runtime dir: two
// daemons with different runtime dirs (a login shell's and the service's)
// would otherwise both run on the same state.
func TestEveryLockMustBeHeld(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	runtime, data := filepath.Join(dir, "run", "daemon.lock"), filepath.Join(dir, "state", "daemon.lock")
	other, err := acquireLocks(context.Background(), &lockOptions{Paths: []string{data}, Wait: -1})
	require.NoError(t, err)
	t.Cleanup(func() { _ = other.release() })

	_, err = acquireLocks(context.Background(), &lockOptions{Paths: []string{runtime, data}, Wait: -1})
	require.ErrorIs(t, err, ErrAlreadyRunning)
	// What it took before the refusal it gave back. It may take a retry:
	// a parallel test's fork holds the fds it inherited until it execs.
	mine, err := acquireLocks(context.Background(), &lockOptions{Paths: []string{runtime}})
	require.NoError(t, err)
	assert.NoError(t, mine.release())
}

// A different runtime dir is no way round the lock on the databases.
func TestASecondDaemonOnTheSameDatabasesIsRefused(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	run(t, newDaemon(t, p), p)

	other := testPaths(t)
	other.State, other.Data = p.State, p.Data
	d := newDaemon(t, other)
	d.opts.LockWait = -1
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- d.Run(ctx) }()
	select {
	case err := <-done:
		assert.ErrorIs(t, err, ErrAlreadyRunning)
	case <-d.Ready():
		cancel()
		assert.NoError(t, <-done)
		assert.Fail(t, "a second daemon ran on the same databases")
	}
}
