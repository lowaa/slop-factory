package daemon

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestASecondLockIsRefusedWhileTheFirstIsHeld(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "daemon.lock")
	first, err := acquireLock(path)
	require.NoError(t, err)
	_, err = acquireLock(path)
	require.ErrorIs(t, err, ErrAlreadyRunning)
	require.NoError(t, first.release())
}

// A child forked just before the release shares the lock file until its
// exec closes it. The lock is free once released all the same: a daemon
// started next in the same process must get it. The dup stands in for the
// child's copy.
func TestAReleasedLockIsFreeWhileAChildStillSharesTheFile(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "daemon.lock")
	first, err := acquireLock(path)
	require.NoError(t, err)
	child, err := unix.Dup(int(first.f.Fd()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = unix.Close(child) })

	require.NoError(t, first.release())

	next, err := acquireLock(path)
	require.NoError(t, err, "the child's copy kept the lock")
	assert.NoError(t, next.release())
}
