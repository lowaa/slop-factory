package session

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-review/internal/clirun"
	"github.com/lowaa/slop-factory/slop-review/internal/llm"
)

const validReviewJSON = `{"verdict":"approve","summary":"fine","findings":[]}`

type fakeCLIExecutor struct {
	req *clirun.Request
	res *clirun.Result
	err error
}

func (e *fakeCLIExecutor) Exec(_ context.Context, req *clirun.Request) (*clirun.Result, error) {
	e.req = req
	return e.res, e.err
}

func answering(json string) *fakeCLIExecutor {
	return &fakeCLIExecutor{res: &clirun.Result{JSON: []byte(json)}}
}

func cliSpec(tools ToolDispatcher) *Spec {
	return &Spec{RepoRoot: "/repo", SystemPrompt: "SYSTEM", UserPrompt: "USER", Tools: tools}
}

func newCLISession(v CLIVendor, exec CLIExecutor, spec *Spec) Session {
	return (&CLIFactory{Vendor: v, Exec: exec, Model: "want", ReasoningEffort: "high"}).New(spec)
}

// forEachCLI runs test against every vendor: what a CLI session does is
// the same whichever CLI it reviews with.
func forEachCLI(t *testing.T, test func(t *testing.T, v CLIVendor)) {
	t.Helper()
	for _, v := range []CLIVendor{CodexVendor{}, ClaudeVendor{}} {
		t.Run(v.Name(), func(t *testing.T) { test(t, v) })
	}
}

func TestCLISession_BuildsTheRequest(t *testing.T) {
	forEachCLI(t, func(t *testing.T, v CLIVendor) {
		exec := answering(validReviewJSON)
		_, err := newCLISession(v, exec, cliSpec(&stubDispatcher{})).Run(context.Background())
		require.NoError(t, err)

		assert.Equal(t, "/repo", exec.req.RepoRoot)
		assert.Equal(t, "want", exec.req.Model)
		assert.Equal(t, "high", exec.req.ReasoningEffort)
		assert.Equal(t, v.Schema(), exec.req.Schema)

		system := strings.Index(exec.req.Prompt, "SYSTEM")
		notes := strings.Index(exec.req.Prompt, "There is no record_finding")
		user := strings.Index(exec.req.Prompt, "USER")
		assert.True(t, system >= 0 && system < notes && notes < user, "prompt order was %q", exec.req.Prompt)
	})
}

func TestCLISession_ReturnsTheReview(t *testing.T) {
	forEachCLI(t, func(t *testing.T, v CLIVendor) {
		exec := answering(`{"verdict":"request_changes","summary":"bad","findings":[{"file":"a.go","line":0,"severity":"major","summary":"s","detail":"d"}]}`)
		r, err := newCLISession(v, exec, cliSpec(&stubDispatcher{})).Run(context.Background())
		require.NoError(t, err)

		assert.Equal(t, "request_changes", string(r.Verdict))
		require.Len(t, r.Findings, 1)
		assert.Equal(t, "a.go", r.Findings[0].File)
		assert.False(t, r.Incomplete)
	})
}

func TestCLISession_IncompleteWhenFilesUnseen(t *testing.T) {
	forEachCLI(t, func(t *testing.T, v CLIVendor) {
		r, err := newCLISession(v, answering(validReviewJSON), cliSpec(&stubDispatcher{unseen: []string{"big.go"}})).Run(context.Background())
		require.NoError(t, err)
		assert.True(t, r.Incomplete)
	})
}

func TestCLISession_AppendsDispatcherWarnings(t *testing.T) {
	forEachCLI(t, func(t *testing.T, v CLIVendor) {
		r, err := newCLISession(v, answering(validReviewJSON), cliSpec(&stubDispatcher{warnings: []string{"w1"}})).Run(context.Background())
		require.NoError(t, err)
		assert.Equal(t, []string{"w1"}, r.Warnings)
	})
}

func TestCLISession_WarnsWhenItRanAsSomethingElse(t *testing.T) {
	for name, tc := range map[string]struct {
		models []string
		effort string
		want   string // follows the vendor's name; empty for no warning
	}{
		"another model":  {models: []string{"other"}, want: "for model want, but it reported running other"},
		"several others": {models: []string{"other", "third"}, want: "for model want, but it reported running other, third"},
		"as asked":       {models: []string{"want"}, effort: "high"},
		"one of several": {models: []string{"other", "want"}},
		"another effort": {effort: "medium", want: "for reasoning effort high, but it reported running medium"},
		"not reported":   {},
	} {
		t.Run(name, func(t *testing.T) {
			forEachCLI(t, func(t *testing.T, v CLIVendor) {
				exec := answering(validReviewJSON)
				exec.res.Models, exec.res.Effort = tc.models, tc.effort
				s := newCLISession(v, exec, cliSpec(&stubDispatcher{}))
				r, err := s.Run(context.Background())
				require.NoError(t, err)

				assert.Equal(t, tc.effort, s.Stats().Effort)
				if tc.want == "" {
					assert.Empty(t, r.Warnings)
				} else {
					assert.Equal(t, []string{"asked " + v.Product() + " " + tc.want}, r.Warnings)
				}
			})
		})
	}
}

func TestCLISession_Errors(t *testing.T) {
	execErr := errors.New("the CLI fell over")
	forEachCLI(t, func(t *testing.T, v CLIVendor) {
		for name, tc := range map[string]struct {
			exec    *fakeCLIExecutor
			wantErr string
		}{
			"invalid json":     {answering(`not json`), "decode review"},
			"fails validation": {answering(`{"verdict":"maybe","summary":"x","findings":[]}`), "invalid review"},
			"executor error":   {&fakeCLIExecutor{err: execErr}, "the CLI fell over"},
		} {
			t.Run(name, func(t *testing.T) {
				_, err := newCLISession(v, tc.exec, cliSpec(&stubDispatcher{})).Run(context.Background())
				assert.ErrorContains(t, err, tc.wantErr)
				assert.ErrorContains(t, err, v.Name())
			})
		}
	})
}

// A usage limit is what a configured fallback exists for, so a CLI run
// that hit one must say so in the terms the orchestrator classifies by.
func TestCLISession_AUsageLimitIsReportedAsOne(t *testing.T) {
	limit := fmt.Errorf("codex %w: You've hit your usage limit", clirun.ErrUsageLimit)
	// The message carries the run's output, so the phrase alone proves nothing.
	other := errors.New("failed: exit status 1: the diff says You've hit your usage limit")
	forEachCLI(t, func(t *testing.T, v CLIVendor) {
		run := func(err error) error {
			_, e := newCLISession(v, &fakeCLIExecutor{err: err}, cliSpec(&stubDispatcher{})).Run(context.Background())
			return e
		}
		assert.ErrorIs(t, run(limit), llm.ErrUsageLimit)
		assert.NotErrorIs(t, run(other), llm.ErrUsageLimit)
		assert.ErrorIs(t, run(other), other)
	})
}

// fakeClock advances by step on every call, so durations are exact.
type fakeClock struct {
	now  time.Time
	step time.Duration
}

func (c *fakeClock) Now() time.Time {
	t := c.now
	c.now = c.now.Add(c.step)
	return t
}

func TestCLISession_Stats(t *testing.T) {
	forEachCLI(t, func(t *testing.T, v CLIVendor) {
		clock := &fakeClock{now: time.Unix(1000, 0), step: 7 * time.Second}
		s := (&CLIFactory{Vendor: v, Exec: answering(validReviewJSON), Now: clock.Now}).New(cliSpec(&stubDispatcher{unseen: []string{"a.go", "b.go"}}))
		assert.Zero(t, s.Stats().Duration, "no duration before Run")

		_, err := s.Run(context.Background())
		require.NoError(t, err)
		stats := s.Stats()
		assert.Equal(t, 7*time.Second, stats.Duration)
		assert.Equal(t, []string{"a.go", "b.go"}, stats.UnseenFiles)
	})
}

// The CLIs print one token total; it reaches the report as the session's
// usage rather than being dropped.
func TestCLISession_TokensBecomeTheSessionsUsage(t *testing.T) {
	for tokens, usage := range map[int]llm.Usage{
		1234: {Requests: 1, InputTokens: 1234},
		0:    {}, // no tokens reported, no usage claimed
	} {
		exec := answering(validReviewJSON)
		exec.res.Tokens = tokens
		// No clock given: the factory falls back to the real one.
		s := newCLISession(CodexVendor{}, exec, cliSpec(&stubDispatcher{}))
		_, err := s.Run(context.Background())
		require.NoError(t, err)
		assert.Equal(t, tokens, s.Stats().Tokens)
		assert.Equal(t, usage, s.Stats().Usage)
	}
}

func TestCLISession_ToolNotesFollowRunChecks(t *testing.T) {
	forEachCLI(t, func(t *testing.T, v CLIVendor) {
		for _, runChecks := range []bool{false, true} {
			exec := answering(validReviewJSON)
			_, err := (&CLIFactory{Vendor: v, Exec: exec, RunChecks: runChecks}).New(cliSpec(&stubDispatcher{})).Run(context.Background())
			require.NoError(t, err)

			assert.Equal(t, !runChecks, strings.Contains(exec.req.Prompt, "You cannot modify anything"), "RunChecks=%v", runChecks)
			assert.Equal(t, runChecks, strings.Contains(exec.req.Prompt, "A failing test is not a finding until you have run it on the base commit"), "RunChecks=%v", runChecks)
			assert.Equal(t, runChecks, strings.Contains(exec.req.Prompt, "git -C <repo> archive"), "RunChecks=%v", runChecks)
			assert.Equal(t, runChecks, strings.Contains(exec.req.Prompt, "base=$(mktemp -d)"), "a fresh dir per check, RunChecks=%v", runChecks)
			assert.NotContains(t, exec.req.Prompt, "slop-review-base", "a fixed path collides across parallel sessions")
			assert.Contains(t, exec.req.Prompt, "There is no record_finding")
		}
	})
}
