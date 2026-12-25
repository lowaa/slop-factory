package proc

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/lowaa/slop-factory/dev-tools/gate/internal/memcap"
)

// rawPriority is what getpriority(2) returns for a niceness of 0: the system
// call counts down from it, so that no answer is negative.
const rawPriority = 20

// attributes puts the command in a process group of its own, and in its
// control group from its first instruction, and ends it if gate dies without
// a chance to.
func attributes(group *memcap.Group) *syscall.SysProcAttr {
	attr := &syscall.SysProcAttr{Setsid: true, Pdeathsig: syscall.SIGTERM}
	if group != nil {
		attr.UseCgroupFD, attr.CgroupFD = true, int(group.Dir.Fd())
	}
	return attr
}

// lowerPriority makes the calling thread, and what it starts, nicer.
func lowerPriority() {
	if raw, err := syscall.Getpriority(syscall.PRIO_PROCESS, 0); err == nil {
		_ = syscall.Setpriority(syscall.PRIO_PROCESS, 0, rawPriority-raw+lowerBy)
	}
}

// TreeGB is the memory a process and its descendants have resident.
func TreeGB(root int) float64 {
	stats, _ := filepath.Glob("/proc/[0-9]*/stat")
	children, pages := map[int][]int{}, map[int]int{}
	for _, path := range stats {
		data, err := os.ReadFile(path) // #nosec G304 -- under /proc
		if err != nil {
			continue // it has ended
		}
		pid, _ := strconv.Atoi(filepath.Base(filepath.Dir(path)))
		parent, resident, ok := parseStat(data)
		if !ok {
			continue
		}
		children[parent] = append(children[parent], pid)
		pages[pid] = resident
	}
	total := 0
	for todo := []int{root}; len(todo) > 0; {
		pid := todo[0]
		todo = append(todo[1:], children[pid]...)
		total += pages[pid]
	}
	return float64(total) * float64(os.Getpagesize()) / (1 << 30)
}

// parseStat is the parent and the resident pages in a /proc/<pid>/stat. They
// are counted from the last ")", as the command name before it can hold
// anything.
func parseStat(data []byte) (parent, resident int, ok bool) {
	const parentAt, residentAt = 1, 21
	fields := strings.Fields(string(data[bytes.LastIndexByte(data, ')')+1:]))
	if len(fields) <= residentAt {
		return 0, 0, false
	}
	parent, err := strconv.Atoi(fields[parentAt])
	if err != nil {
		return 0, 0, false
	}
	resident, err = strconv.Atoi(fields[residentAt])
	return parent, resident, err == nil
}

// MachineGB is the machine's memory, or 0 where it can't be told.
func MachineGB() float64 {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	for line := range strings.Lines(string(data)) {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "MemTotal:" {
			kb, _ := strconv.ParseFloat(fields[1], 64)
			return kb / (1 << 20)
		}
	}
	return 0
}
