//go:build unix

package upgrade

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// ErrLocked means another upgrade-build holds the checkout.
var ErrLocked = errors.New("upgrade: another upgrade-build is running")

// Lock is the hold one run has on the checkout: two at once would fetch
// and check out over each other. The kernel drops it when the process
// dies, so a killed run leaves no stale lock.
type Lock struct{ f *os.File }

// Lock takes the checkout's lock, or fails at once with ErrLocked.
func (b *Builder) Lock() (*Lock, error) {
	if err := b.privateDir(); err != nil {
		return nil, err
	}
	path := filepath.Join(b.dir, "upgrade.lock")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600) // #nosec G304 -- under the cache dir
	if err != nil {
		return nil, fmt.Errorf("upgrade: %w", err)
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, fmt.Errorf("%w (lock %s)", ErrLocked, path)
		}
		return nil, fmt.Errorf("upgrade: locking %s: %w", path, err)
	}
	return &Lock{f: f}, nil
}

// Close releases the lock. It unlocks before closing: a child forked a
// moment before holds the descriptor until its exec closes it.
func (l *Lock) Close() error {
	return errors.Join(unix.Flock(int(l.f.Fd()), unix.LOCK_UN), l.f.Close())
}
