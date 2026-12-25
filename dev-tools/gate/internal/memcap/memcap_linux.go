package memcap

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// scopedEnv holds the pid of a gate that was started again in a scope. A
// scope keeps the pid, so one that leaks into another gate's environment
// says nothing.
const scopedEnv = "GATE_SCOPED"

const runtimeEnv = "XDG_RUNTIME_DIR"

const (
	controller = "memory"
	// probeFor is how long the user's systemd has to make a scope.
	probeFor = 10 * time.Second
)

// Host is where control groups are had from.
type Host struct {
	Root       string // where cgroup v2 is mounted
	Self       string // /proc/self/cgroup
	SystemdRun string
	// RuntimeDir is where the user's systemd listens. A login has it in the
	// environment, but cron and services don't.
	RuntimeDir string
	// Exec puts another program in this process's place.
	Exec func(path string, args, env []string) error
}

// System is this machine.
func System() *Host {
	return &Host{
		Root: "/sys/fs/cgroup", Self: "/proc/self/cgroup", SystemdRun: "systemd-run",
		RuntimeDir: fmt.Sprintf("/run/user/%d", os.Getuid()), Exec: syscall.Exec,
	}
}

const (
	// noExpansion keeps systemd-run's hands off the $ in a command. Before 254
	// it left a scope's alone, and didn't know the option.
	noExpansion = "--expand-environment=no"
	// sameSlice keeps the scope in the caller's slice, whose limits still hold.
	// It is from 246.
	sameSlice = "--slice-inherit"
)

// scoping is the command line that starts what follows it in a scope whose
// control groups are its own to divide, once it is known to work here.
func (h *Host) scoping() ([]string, error) {
	if _, err := os.Stat(filepath.Join(h.Root, "cgroup.controllers")); err != nil {
		return nil, errors.New("there is no cgroup v2")
	}
	if err := startsInGroup(); err != nil {
		return nil, fmt.Errorf("a process can't be started in a control group: %w", err)
	}
	var newer []string
	// A caller that isn't under the user's systemd, such as an ssh login, is in
	// none of its slices.
	if own, err := h.own(); err == nil && strings.Contains(own, "/user@") {
		newer = append(newer, sameSlice)
	}
	newer = append(newer, noExpansion)
	why := ""
	var args []string
	for known := len(newer); known >= 0; known-- {
		args = h.scopeArgs(newer[:known])
		if why = h.probe(args); !strings.Contains(why, "unrecognized option") {
			break
		}
	}
	if why != "" {
		return nil, fmt.Errorf("systemd can't make a scope with a memory limit: %s", why)
	}
	return args, nil
}

// startsInGroup is an error where the kernel, or a filter on its calls, won't
// start a process in a group. A kernel that would (5.7) gets as far as seeing
// that a plain directory isn't one.
func startsInGroup() error {
	dir, err := os.Open(os.TempDir())
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	cmd := exec.Command("true")
	cmd.SysProcAttr = &syscall.SysProcAttr{UseCgroupFD: true, CgroupFD: int(dir.Fd())}
	if err = cmd.Run(); errors.Is(err, syscall.EBADF) {
		return nil
	}
	return err
}

// scopeArgs is scoping's command line, with the options that not every
// systemd has.
func (h *Host) scopeArgs(newer []string) []string {
	args := slices.Concat([]string{
		h.SystemdRun, "--user", "--scope", "--quiet", "--collect",
		"--property=Delegate=yes", "--description=a gate run",
	}, newer, []string{"--"})
	if os.Getenv(runtimeEnv) == "" {
		// For systemd-run alone: the command's environment stays as it was.
		args = slices.Concat([]string{"env", runtimeEnv + "=" + h.RuntimeDir}, args, []string{"env", "-u", runtimeEnv})
	}
	return args
}

// probe is what is wrong with a scope made so, or "".
func (h *Host) probe(scoping []string) string {
	ctx, cancel := context.WithTimeout(context.Background(), probeFor)
	defer cancel()
	// The scope itself has to have the controller: a user's systemd may not
	// have been given it.
	args := append(slices.Clone(scoping), "sh", "-c",
		`grep -qw `+controller+` "$0$(sed -n 's/^0:://p' /proc/self/cgroup)/cgroup.controllers"`, h.Root)
	out, err := exec.CommandContext(ctx, args[0], args[1:]...).CombinedOutput() // #nosec G204 -- our own command line
	if err == nil {
		return ""
	}
	why, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	return cmp.Or(why, err.Error())
}

// Available is an error that says why runs can't be limited here, or nil.
func (h *Host) Available() error {
	_, err := h.scoping()
	return err
}

// Enter is the scope this process has to itself. Where it has none yet it is
// started again in one, with the same pid, and doesn't return. A nil scope is
// a machine that can't limit runs; an error is one that should have.
func (h *Host) Enter() (*Scope, error) {
	pid := strconv.Itoa(os.Getpid())
	scoped := os.Getenv(scopedEnv) == pid
	_ = os.Unsetenv(scopedEnv) // it isn't the command's business
	if scoped {
		return h.divide()
	}
	scoping, err := h.scoping()
	if err != nil {
		return nil, nil // --status says why
	}
	return nil, h.restart(scoping, pid)
}

func (h *Host) restart(scoping []string, pid string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if _, err = os.Stat(self); err != nil {
		return err // replaced since it started
	}
	args := slices.Concat(scoping, []string{self}, os.Args[1:])
	path, err := exec.LookPath(args[0])
	if err != nil {
		return err
	}
	return h.Exec(path, args, append(os.Environ(), scopedEnv+"="+pid))
}

// own is this process's control group, or "" where it has none of version 2.
func (h *Host) own() (string, error) {
	data, err := os.ReadFile(h.Self)
	if err != nil {
		return "", err
	}
	for line := range strings.Lines(string(data)) {
		if path, ok := strings.CutPrefix(line, "0::"); ok {
			return strings.TrimSpace(path), nil
		}
	}
	return "", nil
}

// divide moves this process into a part of its scope, so that the run's part
// can have a limit of its own: a group with processes in it can't pass
// controllers on.
func (h *Host) divide() (*Scope, error) {
	own, err := h.own()
	if err != nil {
		return nil, err
	}
	if !strings.HasSuffix(own, ".scope") {
		return nil, fmt.Errorf("%q isn't a scope", own)
	}
	s := &Scope{Dir: filepath.Join(h.Root, own)}
	gate := filepath.Join(s.Dir, "gate")
	if err := os.MkdirAll(gate, 0o750); err != nil {
		return nil, err
	}
	if err := write(gate, "cgroup.procs", strconv.Itoa(os.Getpid())); err != nil {
		return nil, err
	}
	return s, write(s.Dir, "cgroup.subtree_control", "+"+controller)
}

// Limit makes the group for a run that may have gb of memory. Past that all
// of it is killed at once.
func (s *Scope) Limit(gb float64) (*Group, error) {
	dir := filepath.Join(s.Dir, "run")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, err
	}
	for _, set := range [][2]string{
		{"memory.max", strconv.FormatInt(int64(math.Ceil(gb*(1<<30))), 10)},
		// Swap would only put the end off, and slow everyone down until then.
		{"memory.swap.max", "0"},
		{"memory.oom.group", "1"},
	} {
		err := write(dir, set[0], set[1])
		// A kernel without swap accounting has no such file.
		if err != nil && (set[0] != "memory.swap.max" || !errors.Is(err, os.ErrNotExist)) {
			return nil, err
		}
	}
	f, err := os.Open(dir) // #nosec G304 -- the group just made
	if err != nil {
		return nil, err
	}
	return &Group{Dir: f}, nil
}

// Exceeded is whether the run went past its own limit. A limit further in,
// such as one a test sets, isn't its own, and nor is the machine's.
func (g *Group) Exceeded() bool {
	data, err := os.ReadFile(filepath.Join(g.Dir.Name(), "memory.events.local"))
	if err != nil {
		return false
	}
	for line := range strings.Lines(string(data)) {
		if fields := strings.Fields(line); len(fields) == 2 && fields[0] == "oom" {
			return fields[1] != "0"
		}
	}
	return false
}

// write sets one of a group's files, which the kernel made.
func write(dir, name, value string) error {
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY, 0) // #nosec G304 -- under the scope
	if err != nil {
		return err
	}
	_, err = f.WriteString(value)
	return errors.Join(err, f.Close())
}
