package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"golang.org/x/sys/unix"

	"github.com/lowaa/slop-factory/go-clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
)

// ErrAlreadyRunning means another daemon holds the lock.
var ErrAlreadyRunning = errors.New("daemon: another slop-bot daemon is already running")

const (
	// DefaultLockWait is how long a start waits for the lock. A lock held
	// for a moment isn't another daemon: a process forked by a parallel
	// test holds the fd it inherited until it execs, and under a
	// supervisor's restart the old daemon may still be exiting.
	DefaultLockWait = 5 * time.Second
	lockRetryEvery  = 100 * time.Millisecond
	lockName        = "daemon.lock"
)

// lockPaths are the locks a daemon holds: one in the runtime dir, beside
// the socket, and one beside each database. Daemons with different runtime
// dirs (a login shell's and the service's) would otherwise both run on the
// same state.
func lockPaths(p *paths.Paths) []string {
	out := []string{p.LockFile()}
	for _, db := range []string{p.StateDB(), p.TicketsDB()} {
		if l := filepath.Join(filepath.Dir(db), lockName); !slices.Contains(out, l) {
			out = append(out, l)
		}
	}
	return out
}

type lockOptions struct {
	Paths []string
	// Wait is how long to wait for a held lock; 0 is DefaultLockWait, and
	// less than 0 doesn't wait.
	Wait  time.Duration
	Clock clock.Clock
}

// lockSet is exclusive flocks on lock files. The kernel drops them when the
// process dies, so a crashed daemon never leaves a stale lock.
type lockSet struct{ files []*os.File }

// acquireLocks takes every lock, in order, or none.
func acquireLocks(ctx context.Context, o *lockOptions) (*lockSet, error) {
	wait := o.Wait
	if wait == 0 {
		wait = DefaultLockWait
	}
	// The wait is counted in retries, not read off the clock's Now: a
	// clock that only says one time still waits a bounded while.
	retries := max(int(wait/lockRetryEvery), 0)
	clk := clock.Or(o.Clock)
	s := &lockSet{}
	for _, path := range o.Paths {
		f, err := lockWaiting(ctx, clk, path, &retries)
		if err != nil {
			return nil, errors.Join(err, s.release())
		}
		s.files = append(s.files, f)
	}
	return s, nil
}

// lockWaiting takes path's lock, retrying while retries last; it spends
// them, so a set of locks shares one bound.
func lockWaiting(ctx context.Context, clk clock.Clock, path string, retries *int) (*os.File, error) {
	for {
		f, err := tryLock(path)
		if !errors.Is(err, ErrAlreadyRunning) || *retries <= 0 {
			return f, err
		}
		*retries--
		select {
		case <-ctx.Done():
			return nil, err
		case <-clk.After(lockRetryEvery):
		}
	}
}

func tryLock(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600) // #nosec G304 -- the lock path comes from paths.Resolve, not from input
	if err != nil {
		return nil, fmt.Errorf("daemon: opening %s: %w", path, err)
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, fmt.Errorf("%w (lock %s)", ErrAlreadyRunning, path)
		}
		return nil, fmt.Errorf("daemon: locking %s: %w", path, err)
	}
	if err := f.Truncate(0); err == nil {
		_, _ = fmt.Fprintf(f, "%d\n", os.Getpid())
	}
	return f, nil
}

func (s *lockSet) release() error {
	// Each is unlocked before it is closed, as closing drops a flock only
	// once no other descriptor shares the file: a child forked a moment
	// before holds one until its exec closes it (the file is
	// close-on-exec), and a daemon started in the same process right after
	// would wait out the child (lockWaiting) or, past its retries, be
	// refused. The files stay: removing one would race a second daemon
	// that already opened it.
	var errs []error
	for i := len(s.files) - 1; i >= 0; i-- {
		f := s.files[i]
		if err := unix.Flock(int(f.Fd()), unix.LOCK_UN); err != nil {
			errs = append(errs, fmt.Errorf("daemon: unlocking %s: %w", f.Name(), err))
		}
		errs = append(errs, f.Close())
	}
	s.files = nil
	return errors.Join(errs...)
}
