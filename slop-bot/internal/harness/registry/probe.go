package registry

import (
	"context"
	"fmt"
	"strings"
)

// Probe is doctor's check of one configured harness once its binary is
// found: its sign-in and its model, each by the cheapest check that spends
// no model tokens. It reports through p.
type Probe func(ctx context.Context, p Prober)

// Prober is what doctor gives a Probe: the harness as configured, a way to
// run its binary as an agent would, and the report's rows.
type Prober interface {
	// Name is the harness's name.
	Name() string
	// Model is the configured model, "" for none.
	Model() string
	// Env is the environment the harness's agents get: its API keys only
	// with the opt-in. A probe run with more could pass on a key no agent
	// will have.
	Env() []string
	// Run runs the harness's binary in Env.
	Run(ctx context.Context, cmd *ProbeCommand) (*ProbeResult, error)
	// KeyOptIn says agents get the named API key: opted in, and set here.
	KeyOptIn(envVar string) bool
	// ServiceKeyFix says how to give slop-bot's service the named key too.
	ServiceKeyFix(envVar string) string
	// Pass, Warn, Fail and Skip add a row to the harness's report.
	Pass(row, detail string)
	Warn(row, detail, fix string)
	Fail(row, detail, fix string)
	Skip(row, detail string)
	// Listed checks Model against the harness's model list.
	Listed(list *ModelList)
}

// ProbeCommand is one run of the harness's binary. Input, Done and Then
// hold a conversation with it, as doctor's own commands do.
type ProbeCommand struct {
	Args []string
	// Input is written to stdin first.
	Input string
	// Done, given stdout so far, says the probe has what it needs: the
	// process is then stopped.
	Done func(stdout string) bool
	// Then, given stdout so far, is further input to write, "" for none.
	Then func(stdout string) string
}

// ProbeResult is how a probe's run ended.
type ProbeResult struct {
	Stdout, Stderr string
	ExitCode       int
}

// ModelList is a harness's model list: its default where it names one,
// and whether it is only the first page.
type ModelList struct {
	IDs     []string
	Default string
	Partial bool
}

// FirstLine trims a command's output to its first line: a report row is
// one line.
func FirstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return s
}

// ErrText describes a probe that failed to run or exited non-zero.
func ErrText(err error, res *ProbeResult) string {
	if err != nil {
		return err.Error()
	}
	if msg := FirstLine(res.Stderr); msg != "" {
		return fmt.Sprintf("exited %d: %s", res.ExitCode, msg)
	}
	return fmt.Sprintf("exited %d", res.ExitCode)
}
