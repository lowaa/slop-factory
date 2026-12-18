// Package servicetest has a fake execx.Runner, so tests drive a Manager
// without touching the real systemd or launchd.
package servicetest

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/lowaa/slop-factory/slop-bot/internal/execx"
	"github.com/lowaa/slop-factory/slop-bot/internal/platform"
)

// Runner records every command and answers with what the test set. A
// command with no answer is an error, so a command the test didn't expect
// fails the code that ran it, not only a later look at the call list.
type Runner struct {
	mu      sync.Mutex
	calls   []string
	answers map[string]answer
	// okPrefixes are command prefixes that succeed with no output, for
	// commands whose tail (a path under the test's temp dir) isn't known up
	// front. An exact answer wins.
	okPrefixes []string
	// OnRun, when set, is told each command line as it runs, for a test to
	// look at what else is so at that moment.
	OnRun func(cmdline string)
}

type answer struct {
	res *execx.Result
	err error
}

// NewRunner returns an empty fake.
func NewRunner() *Runner { return &Runner{answers: map[string]answer{}} }

// Answer sets what the command line (name and args, space-joined) returns.
func (r *Runner) Answer(cmdline string, res *execx.Result) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.answers[cmdline] = answer{res: res}
}

// NewHealthyRunner is a fake whose service manager is up and does what it
// is asked: the commands an install, start, stop and uninstall issue for
// goos and uid succeed with no output. A test about one failing answers it
// itself, and any other command is an error.
func NewHealthyRunner(goos platform.OS, uid int) *Runner {
	r := NewRunner()
	r.AnswerHealthy(goos, uid)
	return r
}

// AnswerHealthy adds NewHealthyRunner's answers for goos and uid, for a
// test that changes the uid after it made its runner.
func (r *Runner) AnswerHealthy(goos platform.OS, uid int) {
	if goos == platform.Darwin {
		domain := fmt.Sprintf("gui/%d", uid)
		r.AnswerOK("launchctl print "+domain, "launchctl print-disabled "+domain)
		for _, c := range []string{"enable", "bootout", "kickstart", "kickstart -k", "print"} {
			r.AnswerOK("launchctl " + c + " " + domain + "/dev.slop-bot.daemon")
		}
		r.AnswerOKPrefix("launchctl bootstrap " + domain + " ")
		return
	}
	r.AnswerOK(fmt.Sprintf("loginctl show-user %d -p Linger", uid), "systemctl --user show-environment", "systemctl --user daemon-reload")
	for _, c := range []string{"enable", "restart", "start", "stop", "is-active", "is-enabled", "disable --now"} {
		r.AnswerOK("systemctl --user " + c + " slop-bot.service")
	}
}

// AnswerOK makes each command line succeed with no output.
func (r *Runner) AnswerOK(cmdlines ...string) {
	for _, c := range cmdlines {
		r.Answer(c, &execx.Result{})
	}
}

// AnswerOKPrefix makes any command line starting with a prefix succeed with
// no output.
func (r *Runner) AnswerOKPrefix(prefixes ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.okPrefixes = append(r.okPrefixes, prefixes...)
}

// Fail makes the command line fail to run at all.
func (r *Runner) Fail(cmdline string, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.answers[cmdline] = answer{err: err}
}

// Run records the call and returns its answer.
func (r *Runner) Run(_ context.Context, c *execx.Command) (*execx.Result, error) {
	cmdline := strings.Join(append([]string{c.Path}, c.Args...), " ")
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, cmdline)
	if r.OnRun != nil {
		r.OnRun(cmdline)
	}
	a, ok := r.answers[cmdline]
	if !ok && slices.ContainsFunc(r.okPrefixes, func(p string) bool { return strings.HasPrefix(cmdline, p) }) {
		return &execx.Result{}, nil
	}
	if !ok {
		return nil, fmt.Errorf("servicetest: no answer for %q", cmdline)
	}
	if a.err != nil {
		return nil, a.err
	}
	res := *a.res
	return &res, nil
}

// LookPath finds every command: the fake has no PATH to search.
func (r *Runner) LookPath(file string) (string, error) { return file, nil }

// Calls returns the command lines run so far, in order.
func (r *Runner) Calls() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.calls...)
}

// Reset forgets the calls, keeping the answers.
func (r *Runner) Reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = nil
}
