package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/lowaa/slop-factory/slop-review/internal/clirun"
	"github.com/lowaa/slop-factory/slop-review/internal/llm"
	"github.com/lowaa/slop-factory/slop-review/internal/review"
)

// CLIExecutor runs one prompt through a vendor's CLI. *clirun.Runner
// satisfies this; tests fake it.
type CLIExecutor interface {
	Exec(ctx context.Context, req *clirun.Request) (*clirun.Result, error)
}

// CLIVendor is what a session has to know about the CLI it reviews with.
type CLIVendor interface {
	// Name is the CLI's, for errors; Product is what its vendor calls it,
	// for people.
	Name() string
	Product() string
	// ToolNotes maps what the persona prompts say onto what the CLI can
	// actually do. The personas are written for SlopReviewManagedSession's
	// tools; restating them here keeps one persona library for all.
	ToolNotes(repoRoot string) string
	// Schema is the review's JSON Schema in the form the CLI accepts.
	Schema() []byte
	// RanModel reports whether want is what a run reported running.
	RanModel(reported []string, want string) bool
}

// CLISession is a Session whose agent loop is the CLI's: one run reviews
// the whole part, with the CLI's own tools, and its answer is the review.
//
// It never calls Spec.Tools, so the dispatcher's secret redaction does not
// apply to what the CLI reads (the review warns of that), and Unseen stays
// what it was when the session started: the files the prompt did not
// inline. The CLI may well have read them itself, but nothing here can show
// it did, so a review that relied on it is reported Incomplete rather than
// assumed whole.
type CLISession struct {
	vendor          CLIVendor
	exec            CLIExecutor
	model           string
	reasoningEffort string
	runChecks       bool
	spec            *Spec
	now             func() time.Time

	startedAt time.Time
	ran       bool
	effort    string
	tokens    int
}

func (s *CLISession) Run(ctx context.Context) (review.Review, error) {
	s.startedAt = s.now()
	s.ran = true
	name := s.vendor.Name()
	res, err := s.exec.Exec(ctx, &clirun.Request{
		RepoRoot:        s.spec.RepoRoot,
		Prompt:          s.spec.SystemPrompt + "\n" + s.vendor.ToolNotes(s.spec.RepoRoot) + checkNotes(s.runChecks) + "\n" + s.spec.UserPrompt,
		Schema:          s.vendor.Schema(),
		Model:           s.model,
		ReasoningEffort: s.reasoningEffort,
	})
	if err != nil {
		return review.Review{}, cliErr(name, err)
	}
	s.effort = res.Effort
	s.tokens = res.Tokens

	var r review.Review
	if err := json.Unmarshal(res.JSON, &r); err != nil {
		return review.Review{}, fmt.Errorf("session: %s: decode review: %w", name, err)
	}
	if err := r.Validate(); err != nil {
		return review.Review{}, fmt.Errorf("session: %s: invalid review: %w", name, err)
	}
	r.Warnings = append(r.Warnings, s.spec.Tools.Warnings()...)
	r.Warnings = append(r.Warnings, s.mismatches(res)...)
	r.Incomplete = len(s.spec.Tools.Unseen()) > 0
	return r, nil
}

// mismatches warns of a run that says it used another model or effort than
// it was asked for. One that doesn't say can't be said to have.
func (s *CLISession) mismatches(res *clirun.Result) []string {
	var warnings []string
	if s.model != "" && len(res.Models) > 0 && !s.vendor.RanModel(res.Models, s.model) {
		warnings = append(warnings, fmt.Sprintf("asked %s for model %s, but it reported running %s", s.vendor.Product(), s.model, strings.Join(res.Models, ", ")))
	}
	if s.reasoningEffort != "" && res.Effort != "" && res.Effort != s.reasoningEffort {
		warnings = append(warnings, fmt.Sprintf("asked %s for reasoning effort %s, but it reported running %s", s.vendor.Product(), s.reasoningEffort, res.Effort))
	}
	return warnings
}

// Stats has no turns or elisions to report: those happen inside the CLI.
func (s *CLISession) Stats() Stats {
	stats := Stats{UnseenFiles: s.spec.Tools.Unseen(), Effort: s.effort, Tokens: s.tokens, Usage: cliUsage(s.tokens)}
	if s.ran {
		stats.Duration = s.now().Sub(s.startedAt)
	}
	return stats
}

// CLIFactory makes CLISessions sharing one executor.
type CLIFactory struct {
	Vendor          CLIVendor
	Exec            CLIExecutor
	Model           string
	ReasoningEffort string
	// RunChecks must match what Exec's sandbox allows: it only changes
	// what the prompt tells the model it may do.
	RunChecks bool
	// Now nil means time.Now.
	Now func() time.Time
}

func (f *CLIFactory) New(spec *Spec) Session {
	now := f.Now
	if now == nil {
		now = time.Now
	}
	return &CLISession{vendor: f.Vendor, exec: f.Exec, model: f.Model, reasoningEffort: f.ReasoningEffort, runChecks: f.RunChecks, spec: spec, now: now}
}

// mustMarshalSchema is for the vendors' schemas, which are built from
// literals.
func mustMarshalSchema(schema map[string]any) []byte {
	b, err := json.Marshal(schema)
	if err != nil {
		panic(fmt.Sprintf("session: review schema: %v", err))
	}
	return b
}

// cliUsage is what a CLI session reports as its usage: the CLI prints one
// token total for the whole run and no split, so it is counted as one
// request's input -- the report's token fields then carry the session's
// size, and a subscription's session is not priced from a split we don't
// have.
func cliUsage(tokens int) llm.Usage {
	if tokens <= 0 {
		return llm.Usage{}
	}
	return llm.Usage{Requests: 1, InputTokens: int64(tokens)}
}

// cliErr wraps err from a CLI run for the caller, recognising the one
// failure a configured fallback exists for: a plan's usage limit. Only the
// runner's typed error counts, never the message: it can carry the run's
// output, which may quote code that is about usage limits.
func cliErr(who string, err error) error {
	if errors.Is(err, clirun.ErrUsageLimit) {
		return fmt.Errorf("session: %s: %w: %w", who, llm.ErrUsageLimit, err)
	}
	return fmt.Errorf("session: %s: %w", who, err)
}
