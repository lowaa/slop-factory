// Package clirun is what running a review through a vendor's CLI takes,
// whichever vendor it is: one process group per run, a scratch directory
// kept when the run fails, a login check, and errors that say what went
// wrong. What a CLI may do, and how it answers, is its own package's
// (claudecli, codexcli), behind CLI.
package clirun

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// These read on from the CLI's name: "codex is not logged in".
var (
	// ErrNotLoggedIn is returned by CheckLogin when the CLI has no
	// credentials.
	ErrNotLoggedIn = errors.New("is not logged in")
	// ErrUnavailable is returned when the executable can't be run at all.
	ErrUnavailable = errors.New("is not installed or not runnable")
	// ErrUsageLimit is returned when the CLI reports its plan's usage
	// limit, which is what a configured fallback is for.
	ErrUsageLimit = errors.New("hit its usage limit")
)

// killedOutputDelay bounds the wait for a killed run's output to close.
const killedOutputDelay = 5 * time.Second

// Request is one prompt to run.
type Request struct {
	// RepoRoot is the repository under review.
	RepoRoot string
	Prompt   string
	// Schema is the JSON Schema the answer must match, in the form the CLI
	// accepts.
	Schema []byte
	// Model and ReasoningEffort are left to the CLI's defaults when empty.
	Model           string
	ReasoningEffort string
}

// Result is what a run answered, and what it says it ran as: an alias, a
// config profile or a provider-side default can make that differ from what
// was asked for.
type Result struct {
	// JSON is the answer, held to the request's Schema by the CLI.
	JSON []byte
	// Models and Effort are empty when the CLI doesn't report them.
	Models []string
	Effort string
	// Tokens is the run's total; zero when the CLI printed none.
	Tokens int
}

// Invocation is how a CLI is started for one request. The prompt is not
// part of it: it always goes on stdin, because it carries a whole diff,
// which can exceed the OS's argument length limit.
type Invocation struct {
	Args []string
	Dir  string
	// MergeOutput puts stderr into Stdout in the order it was written, for
	// a CLI whose transcript is spread over both.
	MergeOutput bool
}

// Output is what a finished run left behind.
type Output struct {
	Stdout, Stderr []byte
	// Err is how the process ended; nil for a zero exit.
	Err error
	// Scratch is the run's scratch directory, as passed to Prepare.
	Scratch string
}

// CLI is one vendor's command line.
type CLI interface {
	// Name is the executable's usual name, which errors and files carry.
	Name() string
	// Env is the environment every invocation gets.
	Env() []string
	// LoginStatusArgs asks the CLI about its login; LoggedIn reads the
	// answer of one that exited zero. LoginHint says how to log in.
	LoginStatusArgs() []string
	LoggedIn(stdout []byte) bool
	LoginHint() string
	// Prepare turns req into an invocation. scratch is a directory made
	// for this run, for whatever files it needs.
	Prepare(req *Request, scratch string) (*Invocation, error)
	// Decode reads a finished run's answer, or the reason it has none.
	Decode(out *Output) (*Result, error)
}

type Options struct {
	// Command is the executable; tests point it at a fake. Defaults to the
	// CLI's name.
	Command string
	// Timeout bounds one Exec. Zero means only ctx bounds it.
	Timeout time.Duration
}

// Runner runs prompts through a CLI.
type Runner struct {
	cli     CLI
	command string
	timeout time.Duration
	logger  *slog.Logger
}

func New(cli CLI, opts *Options, logHandler slog.Handler) *Runner {
	command := opts.Command
	if command == "" {
		command = cli.Name()
	}
	return &Runner{cli: cli, command: command, timeout: opts.Timeout, logger: slog.New(logHandler)}
}

// CheckLogin fails unless the CLI reports a login, so a missing one fails
// the review before any session starts rather than once per session.
func (r *Runner) CheckLogin(ctx context.Context) error {
	out := r.run(ctx, &Invocation{Args: r.cli.LoginStatusArgs()}, "")
	var exitErr *exec.ExitError
	// Neither a check that was stopped nor one that never ran is evidence
	// about the login.
	if ctx.Err() != nil {
		return fmt.Errorf("clirun: %s login check stopped: %w", r.cli.Name(), ctx.Err())
	}
	if out.Err != nil && !errors.As(out.Err, &exitErr) {
		return fmt.Errorf("%s %w: %w", r.cli.Name(), ErrUnavailable, out.Err)
	}
	if out.Err != nil || !r.cli.LoggedIn(out.Stdout) {
		said := strings.TrimSpace(string(out.Stdout) + string(out.Stderr))
		return fmt.Errorf("%s %w: %s; %s", r.cli.Name(), ErrNotLoggedIn, said, r.cli.LoginHint())
	}
	return nil
}

// Exec runs req to completion. The run's scratch directory (its files and
// output) is removed on success and kept when the CLI failed, because that
// output is the only way to tell "it could not check X" from "it never
// tried".
func (r *Runner) Exec(ctx context.Context, req *Request) (*Result, error) {
	name := r.cli.Name()
	if _, err := exec.LookPath(r.command); err != nil {
		return nil, fmt.Errorf("%s %w: %w", name, ErrUnavailable, err)
	}
	if r.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, r.timeout)
		defer cancel()
	}

	scratch, err := os.MkdirTemp("", "slop-review-"+name+"-*")
	if err != nil {
		return nil, fmt.Errorf("clirun: %s scratch dir: %w", name, err)
	}
	keep := false
	defer func() {
		if keep {
			r.logger.Warn(name+" run failed; its files were kept", "dir", scratch)
			return
		}
		_ = os.RemoveAll(scratch)
	}()
	inv, err := r.cli.Prepare(req, scratch)
	if err != nil {
		return nil, err
	}

	out := r.run(ctx, inv, req.Prompt)
	out.Scratch = scratch
	res, err := r.cli.Decode(out)
	if err != nil {
		keep = true
		_ = os.WriteFile(filepath.Join(scratch, name+".stdout"), out.Stdout, 0o600)
		_ = os.WriteFile(filepath.Join(scratch, name+".stderr"), out.Stderr, 0o600)
		return nil, err
	}
	return res, nil
}

// run runs one invocation in a process group of its own.
func (r *Runner) run(ctx context.Context, inv *Invocation, stdin string) *Output {
	cmd := exec.CommandContext(ctx, r.command, inv.Args...) // #nosec G204 -- the command is the reviewer's own choice of CLI, and no shell reads the arguments
	cmd.Dir = inv.Dir
	cmd.Env = r.cli.Env()
	cmd.Stdin = strings.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if inv.MergeOutput {
		cmd.Stderr = &stdout
	}
	// The CLIs run their tools as child processes; killing only the CLI on
	// cancellation would orphan whatever command it was in the middle of.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = killedOutputDelay

	err := cmd.Run()
	return &Output{Stdout: stdout.Bytes(), Stderr: stderr.Bytes(), Err: err}
}

// Tail is the last n bytes of s, which is where a CLI says what went wrong.
func Tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "..." + s[len(s)-n:]
}
