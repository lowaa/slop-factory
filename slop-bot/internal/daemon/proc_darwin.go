//go:build darwin

package daemon

import (
	"fmt"
	"math"
	"syscall"

	"golang.org/x/sys/unix"
)

// startedProcess is a pid and the time its process started: macOS has no
// pidfd, but a process that reuses the pid started later.
type startedProcess struct {
	pid     int
	started unix.Timeval
}

func asPid(pid int) (int32, bool) {
	if pid < 0 || pid > math.MaxInt32 {
		return 0, false
	}
	return int32(pid), true
}

func pinChild(pid, parent int) (tuiProcess, error) {
	kpid, ok := asPid(pid)
	if !ok {
		return nil, fmt.Errorf("%w: pid %d is out of range", errNotTheTUI, pid)
	}
	k, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || k.Proc.P_pid != kpid {
		return nil, fmt.Errorf("%w: pid %d: no such process", errNotTheTUI, pid)
	}
	if int(k.Eproc.Ppid) != parent {
		return nil, fmt.Errorf("%w: pid %d: its parent is %d", errNotTheTUI, pid, k.Eproc.Ppid)
	}
	return &startedProcess{pid: pid, started: k.Proc.P_starttime}, nil
}

// same reports whether pid is still the process pinned.
func (p *startedProcess) same() bool {
	pid, ok := asPid(p.pid)
	if !ok {
		return false
	}
	k, err := unix.SysctlKinfoProc("kern.proc.pid", p.pid)
	return err == nil && k.Proc.P_pid == pid && k.Proc.P_starttime == p.started
}

// signal checks the pid is still the pinned process, then signals it. A
// window remains between the two: macOS has no pidfd, nor any call that
// signals a process by more than its pid. What it closes is the old one,
// from the report to the hang-up; for the pid to be reused inside the gap,
// the TUI would have to exit and the kernel hand out its pid again between
// two system calls.
func (p *startedProcess) signal(sig syscall.Signal) error {
	if !p.same() {
		return syscall.ESRCH
	}
	return syscall.Kill(p.pid, sig)
}

func (p *startedProcess) alive() bool { return p.signal(0) == nil }

func (p *startedProcess) close() error { return nil }
