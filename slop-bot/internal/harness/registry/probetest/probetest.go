// Package probetest is a registry.Prober for the harnesses' own tests of
// their Probe: it answers their commands as told, and records the report.
package probetest

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness/registry"
)

// Row is one row a Probe reported. Level is Pass, Warn, Fail or Skip.
type Row struct {
	Level, Name, Detail, Fix string
}

// Row levels.
const (
	Pass = "pass"
	Warn = "warn"
	Fail = "fail"
	Skip = "skip"
)

// Answer is how one command of the harness's binary goes.
type Answer struct {
	Result registry.ProbeResult
	Err    error
	// Replies are what the command prints in turn, for one a Probe talks to
	// (ProbeCommand.Then and Done); Result's Stdout is then all it printed.
	Replies []string
}

// Prober implements registry.Prober.
type Prober struct {
	T *testing.T
	// Configured is the configured model.
	Configured string
	Environ    []string
	// Keys are the API keys agents get.
	Keys []string
	// Answers are by the command's arguments, joined by spaces. A command
	// without one fails the test.
	Answers map[string]*Answer

	Rows []Row
	// List is what Listed was given.
	List *registry.ModelList
	// Inputs are what each command was written, by its arguments.
	Inputs map[string][]string
}

var _ registry.Prober = (*Prober)(nil)

// Name implements registry.Prober.
func (p *Prober) Name() string { return "probed" }

// Model implements registry.Prober.
func (p *Prober) Model() string { return p.Configured }

// Env implements registry.Prober.
func (p *Prober) Env() []string { return p.Environ }

// Run implements registry.Prober.
func (p *Prober) Run(_ context.Context, cmd *registry.ProbeCommand) (*registry.ProbeResult, error) {
	p.T.Helper()
	args := strings.Join(cmd.Args, " ")
	a, ok := p.Answers[args]
	require.True(p.T, ok, "an unexpected command: %s", args)
	if a.Err != nil {
		return nil, a.Err
	}
	if p.Inputs == nil {
		p.Inputs = map[string][]string{}
	}
	if cmd.Input != "" {
		p.Inputs[args] = append(p.Inputs[args], cmd.Input)
	}
	res := a.Result
	for _, reply := range a.Replies {
		res.Stdout += reply
		if cmd.Done != nil && cmd.Done(res.Stdout) {
			break
		}
		if cmd.Then != nil {
			if in := cmd.Then(res.Stdout); in != "" {
				p.Inputs[args] = append(p.Inputs[args], in)
			}
		}
	}
	return &res, nil
}

// KeyOptIn implements registry.Prober.
func (p *Prober) KeyOptIn(envVar string) bool {
	for _, k := range p.Keys {
		if k == envVar {
			return true
		}
	}
	return false
}

// ServiceKeyFix implements registry.Prober.
func (p *Prober) ServiceKeyFix(envVar string) string { return "give the service " + envVar }

// Pass implements registry.Prober.
func (p *Prober) Pass(row, detail string) { p.add(Pass, row, detail, "") }

// Warn implements registry.Prober.
func (p *Prober) Warn(row, detail, fix string) { p.add(Warn, row, detail, fix) }

// Fail implements registry.Prober.
func (p *Prober) Fail(row, detail, fix string) { p.add(Fail, row, detail, fix) }

// Skip implements registry.Prober.
func (p *Prober) Skip(row, detail string) { p.add(Skip, row, detail, "") }

func (p *Prober) add(level, row, detail, fix string) {
	p.Rows = append(p.Rows, Row{Level: level, Name: row, Detail: detail, Fix: fix})
}

// Listed implements registry.Prober.
func (p *Prober) Listed(list *registry.ModelList) { p.List = list }

// Row is the named row, which must have been reported once.
func (p *Prober) Row(name string) Row {
	p.T.Helper()
	var found []Row
	for _, r := range p.Rows {
		if r.Name == name {
			found = append(found, r)
		}
	}
	require.Len(p.T, found, 1, "rows named %q in %v", name, p.Rows)
	return found[0]
}
