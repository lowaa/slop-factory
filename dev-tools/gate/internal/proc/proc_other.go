//go:build !linux

package proc

import (
	"syscall"

	"github.com/lowaa/slop-factory/dev-tools/gate/internal/memcap"
)

// attributes puts the command in a group of its own. Only Linux can also end
// it when gate is killed outright.
func attributes(*memcap.Group) *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}

// lowerPriority makes gate, and what it starts, nicer.
func lowerPriority() {
	if nice, err := syscall.Getpriority(syscall.PRIO_PROCESS, 0); err == nil {
		_ = syscall.Setpriority(syscall.PRIO_PROCESS, 0, nice+lowerBy)
	}
}

// TreeGB isn't known without /proc, so runs keep the default memory.
func TreeGB(int) float64 { return 0 }

// MachineGB isn't known without /proc, so the memory budget is the config's.
func MachineGB() float64 { return 0 }
