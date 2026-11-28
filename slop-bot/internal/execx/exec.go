package execx

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Result is what a command printed and how it exited.
type Result struct {
	Stdout   string
	Stderr   string
	ExitCode int
}

// Command is one command to run: a harness's --version, its sign-in
// status, a systemctl call.
type Command struct {
	// Path is the executable, as LookPath found it (or a bare name, which
	// the OS then looks up).
	Path string
	Args []string
	// Env, when set, is the command's whole environment: for a command, the
	// one the harness's agents would get, so an API key they don't get
	// can't make a sign-in check pass. Nil inherits the caller's own.
	Env []string
	// Input is written to stdin.
	Input string
	// Done, when set, keeps stdin open until it reports the output holds
	// the answer, and then ends the command. Codex's app-server exits at
	// EOF on stdin before it answers, so closing stdin after Input would
	// lose the reply.
	Done func(stdout string) bool
	// Then, when set with Done, answers the output as it arrives: after
	// each line, given stdout so far, it returns what to write next ("" for
	// nothing). A handshake whose next message must wait for a reply
	// (Codex's initialize) is written here, not batched into Input.
	Then func(stdout string) string
}

// Runner finds and runs commands. Tests substitute a fake, so nothing
// touches a real harness or service manager.
type Runner interface {
	LookPath(file string) (string, error)
	// Run runs c. A non-zero exit is a Result: `codex login status` and
	// `systemctl is-active` answer through it. The error is for a command
	// that couldn't run, or ran past its time or its context.
	Run(ctx context.Context, c *Command) (*Result, error)
}

// Exec runs commands for real, each in its own process group.
type Exec struct {
	// Timeout bounds each command, so one that hangs (waiting on a
	// network, or a prompt) can't hang its caller. Zero means no bound
	// beyond the context's.
	Timeout time.Duration
	// WaitDelay is how long a child a command left behind may hold its
	// output open after the command exits, before it is ended with the
	// command's group. Zero means defaultWaitDelay.
	WaitDelay time.Duration
	// GroupDelay is how long, once the group has been ended, its output may
	// stay open before it stops being read: only a child that left the
	// group can hold it that long. Zero means defaultGroupDelay.
	GroupDelay time.Duration
}

// LookPath is exec.LookPath.
func (Exec) LookPath(file string) (string, error) { return exec.LookPath(file) }

const (
	defaultWaitDelay  = 2 * time.Second
	defaultGroupDelay = 10 * time.Second
)

// proc is a started command and the pipes it is read through.
type proc struct {
	e              Exec
	cmd            *exec.Cmd
	c              *Command
	stdout, stderr *capture
	stdin          io.WriteCloser
}

// Run runs c, killing it at the timeout.
//
// Its output is read from pipes execx owns, not through exec.Cmd's
// copying: that is cut off at WaitDelay, and what the command wrote but the
// copy hadn't yet read (under load, all of it) would be lost. Read here, it
// is kept until the pipes close, as ending the group makes them (settle).
func (e Exec) Run(ctx context.Context, c *Command) (*Result, error) {
	if e.Timeout > 0 {
		var stop context.CancelFunc
		ctx, stop = context.WithTimeout(ctx, e.Timeout)
		defer stop()
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	p, err := e.start(ctx, c)
	if err != nil {
		return nil, err
	}
	defer p.close()
	if c.Done == nil {
		return p.runToExit(ctx)
	}
	return p.converse(ctx, cancel)
}

func (e Exec) start(ctx context.Context, c *Command) (*proc, error) {
	// #nosec G204 -- callers pass a binary they looked up or named themselves, with args they built
	cmd := exec.CommandContext(ctx, c.Path, c.Args...)
	inOwnGroup(cmd)
	cmd.Env = c.Env
	// Still exec's own bound on its stdin copy, which a child can block.
	cmd.WaitDelay = or(e.WaitDelay, defaultWaitDelay)
	p := &proc{e: e, cmd: cmd, c: c}
	var err error
	if p.stdout, err = newCapture(); err != nil {
		return nil, err
	}
	if p.stderr, err = newCapture(); err != nil {
		p.stdout.close()
		return nil, err
	}
	cmd.Stdout, cmd.Stderr = p.stdout.w, p.stderr.w
	if c.Done == nil {
		cmd.Stdin = strings.NewReader(c.Input)
	} else if p.stdin, err = cmd.StdinPipe(); err != nil {
		p.close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		p.close()
		return nil, fmt.Errorf("execx: running %s: %w", c.Path, err)
	}
	p.stdout.started()
	p.stderr.started()
	p.stderr.drain()
	return p, nil
}

func (p *proc) close() {
	p.stdout.close()
	p.stderr.close()
}

// runToExit reads the command's output until it exits.
func (p *proc) runToExit(ctx context.Context) (*Result, error) {
	p.stdout.drain()
	werr := p.cmd.Wait()
	p.settle()
	return p.result(ctx, &outcome{err: werr, stdout: p.stdout.buf.String(), stderr: p.stderr.buf.String()})
}

// converse feeds a command that keeps its stdin open until Done sees the
// answer, and ends it then by cancelling its context.
func (p *proc) converse(ctx context.Context, cancel context.CancelFunc) (*Result, error) {
	answered := make(chan struct{})
	p.stdout.drainLines(p.c.Done, &reply{then: p.c.Then, stdin: p.stdin}, answered)
	// A write error means it already exited; the drain then ends at EOF.
	_, _ = io.WriteString(p.stdin, p.c.Input)
	var werr error
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		werr = p.cmd.Wait()
	}()
	// Not only the end of stdout: a child can hold that open long after
	// the command has exited without answering.
	select {
	case <-answered:
	case <-p.stdout.done:
	case <-exited:
	case <-ctx.Done():
	}
	// drainLines closes answered before done, so after either this is final.
	done := false
	select {
	case <-answered:
		done = true
	default:
	}
	// Closing stdin ends a well-behaved server; cancelling kills one that
	// isn't. Wait reaps it on every path, and settle bounds what its
	// children hold, stdout too.
	_ = p.stdin.Close()
	if done {
		cancel()
	}
	<-exited
	p.settle()
	// An answer read after the command exited still counts; drainLines has
	// ended, so this is safe to read.
	done = done || p.stdout.answered
	return p.result(ctx, &outcome{err: werr, stdout: p.stdout.answer(), stderr: p.stderr.buf.String(), answered: done})
}

// settle waits, once the command has exited, for its outputs to close. A
// child still holding them gets WaitDelay, and is then ended with the
// command's group; what it wrote is kept, because the pipes close once the
// group has gone. One that ignores the end, or left the group, can hold
// them past that, so after GroupDelay the group is killed and they are
// closed, and only that child's unread output is lost.
func (p *proc) settle() {
	caps := []*capture{p.stdout, p.stderr}
	if drained(or(p.e.WaitDelay, defaultWaitDelay), caps) {
		return
	}
	endGroup(p.cmd)
	if drained(or(p.e.GroupDelay, defaultGroupDelay), caps) {
		return
	}
	killGroup(p.cmd)
	for _, c := range caps {
		_ = c.r.Close()
		<-c.done
	}
}

// drained says whether every capture reached its end within d.
func drained(d time.Duration, caps []*capture) bool {
	bound := time.NewTimer(d)
	defer bound.Stop()
	for _, c := range caps {
		select {
		case <-c.done:
		case <-bound.C:
			return false
		}
	}
	return true
}

func or(d, def time.Duration) time.Duration {
	if d == 0 {
		return def
	}
	return d
}

// capture is one of a command's output streams, on a pipe of its own.
type capture struct {
	r, w *os.File
	buf  bytes.Buffer
	// done closes once drain has read to the end; buf is then complete.
	done chan struct{}
	// ans is the output up to the answer, once drainLines saw one.
	ans      string
	answered bool
}

func newCapture() (*capture, error) {
	r, w, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("execx: making a pipe: %w", err)
	}
	return &capture{r: r, w: w, done: make(chan struct{})}, nil
}

// started drops execx's copy of the write end, which the command now has:
// the pipe then ends when the command and its children have closed it.
func (c *capture) started() { _ = c.w.Close() }

func (c *capture) drain() {
	go func() {
		defer close(c.done)
		_, _ = io.Copy(&c.buf, c.r)
	}()
}

// reply writes Then's answer to each line into the command's stdin.
type reply struct {
	then  func(stdout string) string
	stdin io.Writer
}

func (r *reply) to(stdout string) {
	if r.then == nil {
		return
	}
	if more := r.then(stdout); more != "" {
		// A write error means it already exited; the drain then ends at EOF.
		_, _ = io.WriteString(r.stdin, more)
	}
}

// drainLines reads lines into buf until isAnswer reports buf holds the
// answer, keeps that as the output and closes answered, then reads on to
// the end, discarding the rest. Each line short of the answer is replied
// to.
func (c *capture) drainLines(isAnswer func(stdout string) bool, r *reply, answered chan<- struct{}) {
	go func() {
		defer close(c.done)
		sc := bufio.NewScanner(c.r)
		sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
		for sc.Scan() {
			c.buf.Write(sc.Bytes())
			c.buf.WriteByte('\n')
			if isAnswer(c.buf.String()) {
				c.ans = c.buf.String()
				c.answered = true
				close(answered)
				break
			}
			r.to(c.buf.String())
		}
		_, _ = io.Copy(io.Discard, c.r)
	}()
}

// answer is the output up to the answer, or all of it without one. Read it
// once done is closed.
func (c *capture) answer() string {
	if c.answered {
		return c.ans
	}
	return c.buf.String()
}

func (c *capture) close() {
	_ = c.r.Close()
	_ = c.w.Close()
}

// outcome is how a command ended: Run's or Wait's error, what it printed,
// and whether Done saw the answer before it was ended.
type outcome struct {
	err            error
	stdout, stderr string
	answered       bool
}

func (p *proc) result(ctx context.Context, o *outcome) (*Result, error) {
	res := &Result{Stdout: o.stdout, Stderr: o.stderr}
	err := o.err
	if errors.Is(err, exec.ErrWaitDelay) {
		// It exited 0, but left a child holding its stdin: that child is
		// ended with its group, and the exit counts.
		endGroup(p.cmd)
		err = nil
	}
	if o.answered {
		// Killed after it answered: the answer is what counts.
		return res, nil
	}
	// A command killed by its context exits -1; that is no answer, so it
	// mustn't read as a state.
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, fmt.Errorf("execx: %s %s: %w", p.c.Path, strings.Join(p.c.Args, " "), ctxErr)
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		res.ExitCode = exitErr.ExitCode()
		return res, nil
	}
	if err != nil {
		return nil, fmt.Errorf("execx: running %s: %w", p.c.Path, err)
	}
	return res, nil
}
