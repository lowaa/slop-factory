package daemon

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// A child forked just before the release shares the lock file until its
// exec closes it. The lock is free once released all the same: a daemon
// started next in the same process gets it without waiting the child out.
// The dup stands in for the child's copy.
func TestAReleasedLockIsFreeWhileAChildStillSharesTheFile(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "daemon.lock")
	now := &lockOptions{Paths: []string{path}, Wait: -1}
	first, err := acquireLocks(context.Background(), now)
	require.NoError(t, err)
	child, err := unix.Dup(int(first.files[0].Fd()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = unix.Close(child) })

	require.NoError(t, first.release())

	next, err := acquireLocks(context.Background(), now)
	require.NoError(t, err, "the child's copy kept the lock")
	assert.NoError(t, next.release())
}
