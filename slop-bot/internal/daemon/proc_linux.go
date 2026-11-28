//go:build linux

package daemon

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strconv"
	"syscall"

	"golang.org/x/sys/unix"
)

// pidfdProcess holds a pidfd: it names one process for good, so a signal
// sent through it can't reach whoever reuses the pid.
type pidfdProcess struct{ fd int }

func pinChild(pid, parent int) (tuiProcess, error) {
	fd, err := unix.PidfdOpen(pid, 0)
	if err != nil {
		return nil, fmt.Errorf("%w: pid %d: %v", errNotTheTUI, pid, err)
	}
	p := &pidfdProcess{fd: fd}
	// The parent is read after the pidfd is open, and the process checked
	// still there after: so the pid was the pidfd's process when it was read.
	ppid, err := parentOf(pid)
	if err == nil && ppid != parent {
		err = fmt.Errorf("its parent is %d", ppid)
	}
	if err == nil && !p.alive() {
		err = errors.New("it has exited")
	}
	if err != nil {
		_ = p.close()
		return nil, fmt.Errorf("%w: pid %d: %v", errNotTheTUI, pid, err)
	}
	return p, nil
}

// parentOf reads pid's parent from /proc/<pid>/stat, whose second field
// (the command, in parentheses) may hold spaces and parentheses itself.
func parentOf(pid int) (int, error) {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)) // #nosec G304 -- a pid, formatted
	if err != nil {
		return 0, err
	}
	end := bytes.LastIndexByte(b, ')')
	if end < 0 {
		return 0, errors.New("unreadable /proc stat")
	}
	// After the command: state, then the parent's pid.
	fields := bytes.Fields(b[end+1:])
	if len(fields) < 2 {
		return 0, errors.New("unreadable /proc stat")
	}
	return strconv.Atoi(string(fields[1]))
}

func (p *pidfdProcess) signal(sig syscall.Signal) error {
	return unix.PidfdSendSignal(p.fd, sig, nil, 0)
}

func (p *pidfdProcess) alive() bool { return p.signal(0) == nil }

func (p *pidfdProcess) close() error { return unix.Close(p.fd) }
