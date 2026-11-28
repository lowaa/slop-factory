package fake

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
)

// socketRoot is the directory this process's controller sockets live in.
// The path is short (a socket path has a length limit that a test's own
// temp dir can exceed), and it is one directory per process under a
// per-user parent, so the directories a killed test binary leaves behind
// are found by their pid and removed by the next run, instead of piling up
// in the temp dir for ever.
var socketRoot = sync.OnceValues(func() (string, error) {
	parent := filepath.Join(os.TempDir(), fmt.Sprintf("fakectl-%d", os.Getuid()))
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return "", err
	}
	sweepSocketRoots(parent, os.Getpid(), processExists)
	mine := filepath.Join(parent, strconv.Itoa(os.Getpid()))
	if err := os.MkdirAll(mine, 0o700); err != nil {
		return "", err
	}
	return mine, nil
})

// sweepSocketRoots removes the per-process directories in parent whose
// process is gone. Other live test binaries (a package's tests run in
// parallel with its siblings') keep theirs.
func sweepSocketRoots(parent string, self int, alive func(pid int) bool) {
	entries, err := os.ReadDir(parent)
	if err != nil {
		return
	}
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == self || alive(pid) {
			continue
		}
		_ = os.RemoveAll(filepath.Join(parent, e.Name()))
	}
}

// processExists reports whether pid is a live process. EPERM means it is,
// and another user's.
func processExists(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || !errors.Is(err, syscall.ESRCH)
}
