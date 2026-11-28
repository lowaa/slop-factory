package daemon

import (
	"fmt"
	"os"
	"syscall"
)

// tuiProcess is an attach's TUI as the daemon may signal it at a hang-up.
// It is pinned when the CLI reports it: the pid must be the reporting CLI's
// own child, and is then held by something a recycled pid can't match (a
// pidfd on Linux, the start time on macOS), so the signal can only reach
// the process that was reported.
type tuiProcess interface {
	signal(sig syscall.Signal) error
	// alive reports whether the pinned process is still there.
	alive() bool
	close() error
}

// pinTUI pins pid, which parent (the CLI, by the kernel's word) reports as
// its TUI.
func pinTUI(pid, parent int) (tuiProcess, error) {
	if pid <= 1 || parent <= 1 || pid == os.Getpid() {
		return nil, fmt.Errorf("%w: pid %d", errNotTheTUI, pid)
	}
	return pinChild(pid, parent)
}
