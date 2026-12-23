package models

import (
	"errors"
	"os"
	"syscall"
)

// lock is a hold on a file that ends with the process, however it ends. The
// file itself stays: deleting it would let two holders each lock their own.
type lock struct{ f *os.File }

// acquire takes path's lock, shared or alone, or fails at once with busy.
func acquire(path string, alone bool, busy error) (*lock, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600) // #nosec G304 -- under the models' directory, by a checked name
	if err != nil {
		return nil, err
	}
	how := syscall.LOCK_SH
	if alone {
		how = syscall.LOCK_EX
	}
	if err := syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, busy
		}
		return nil, err
	}
	return &lock{f: f}, nil
}

func (l *lock) release() { _ = l.f.Close() }
