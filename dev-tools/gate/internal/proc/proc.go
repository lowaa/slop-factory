// Package proc runs a command as a process tree that can be measured and
// stopped as one.
package proc

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/lowaa/slop-factory/dev-tools/gate/internal/memcap"
)

// Exit codes that aren't the command's own.
const (
	TimedOut   = 124
	NotStarted = 127
	signalled  = 128
)

const (
	// lowerBy is how much nicer than gate itself the command is, so that the
	// machine stays usable.
	lowerBy = 5
	// goneEvery is how often stop looks whether the tree is gone.
	goneEvery = 20 * time.Millisecond
)

// Signalled is the exit code of a run ended by sig.
func Signalled(sig os.Signal) int {
	if s, ok := sig.(syscall.Signal); ok {
		return signalled + int(s)
	}
	return signalled
}

// Runner is a command to run, and when to stop it.
type Runner struct {
	Command []string
	Env     []string
	In      *os.File
	Out     *os.File
	Err     *os.File
	// Limit is how long it may run.
	Limit time.Duration
	// Grace is how long it has to end once it is told to stop.
	Grace time.Duration
	// Measure is the memory in GB of a process and its descendants, taken
	// every MeasureEvery.
	Measure      func(pid int) float64
	MeasureEvery time.Duration
	// Stop ends the run when a signal arrives on it.
	Stop <-chan os.Signal
	// Group is the control group to start it in, or nil.
	Group *memcap.Group
	// Warn is where gate's own messages go.
	Warn io.Writer
}

// Outcome is how the run went.
type Outcome struct {
	Code     int
	TimedOut bool
	// OutOfMemory is whether it was killed for going past its group's limit.
	OutOfMemory bool
	PeakGB      float64
	CPU         time.Duration
}

// child is the started command.
type child struct {
	cmd  *exec.Cmd
	done chan struct{} // closed once it has been waited for
}

// Run runs the command to its end.
func (r *Runner) Run() *Outcome {
	c, err := r.start()
	if err != nil {
		_, _ = fmt.Fprintf(r.Warn, "gate: %v\n", err)
		return &Outcome{Code: NotStarted}
	}
	o := &Outcome{}
	deadline := time.NewTimer(r.Limit)
	defer deadline.Stop()
	measure := time.NewTicker(r.MeasureEvery)
	defer measure.Stop()
	for running := true; running; {
		select {
		case <-c.done:
			o.Code = exitCode(c.cmd.ProcessState)
			o.OutOfMemory = r.Group != nil && o.Code == Signalled(syscall.SIGKILL) && r.Group.Exceeded()
			running = false
		case <-measure.C:
			o.PeakGB = max(o.PeakGB, r.Measure(c.cmd.Process.Pid))
		case <-deadline.C:
			_, _ = fmt.Fprintf(r.Warn, "gate: stopped after %g min: %s\n", r.Limit.Minutes(), strings.Join(r.Command, " "))
			c.stop(r.Grace)
			o.Code, o.TimedOut, running = TimedOut, true, false
		case sig := <-r.Stop:
			c.stop(r.Grace)
			o.Code, running = Signalled(sig), false
		}
	}
	// Its own and every child's it waited for.
	o.CPU = c.cmd.ProcessState.UserTime() + c.cmd.ProcessState.SystemTime()
	return o
}

func (r *Runner) start() (*child, error) {
	c := &child{cmd: exec.Command(r.Command[0], r.Command[1:]...), done: make(chan struct{})} // #nosec G204 -- running a command is what gate is for
	c.cmd.Env, c.cmd.Stdin, c.cmd.Stdout, c.cmd.Stderr = r.Env, r.In, r.Out, r.Err
	c.cmd.SysProcAttr = attributes(r.Group)
	started := make(chan error)
	go func() {
		// The kernel ties two things to the thread that starts a process: the
		// priority it inherits, and the death that signals it. So the thread
		// is this run's own, lives until it ends, and then goes with it.
		runtime.LockOSThread()
		lowerPriority()
		err := c.cmd.Start()
		started <- err
		if err == nil {
			_ = c.cmd.Wait() // its ProcessState says how it went
			close(c.done)
		}
	}()
	return c, <-started
}

// stop ends the whole tree: asks, then kills what is left after the grace.
func (c *child) stop(grace time.Duration) {
	group := -c.cmd.Process.Pid
	_ = syscall.Kill(group, syscall.SIGTERM)
	late := time.NewTimer(grace)
	defer late.Stop()
	look := time.NewTicker(goneEvery)
	defer look.Stop()
	for {
		select {
		case <-look.C:
			if errors.Is(syscall.Kill(group, 0), syscall.ESRCH) {
				<-c.done
				return
			}
		case <-late.C:
			_ = syscall.Kill(group, syscall.SIGKILL)
			<-c.done
			return
		}
	}
}

func exitCode(state *os.ProcessState) int {
	if status, ok := state.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return Signalled(status.Signal())
	}
	return state.ExitCode()
}
