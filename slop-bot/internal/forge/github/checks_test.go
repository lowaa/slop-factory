package github_test

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/testexec"
	"github.com/lowaa/slop-factory/slop-bot/internal/execx"
	"github.com/lowaa/slop-factory/slop-bot/internal/forge"
	"github.com/lowaa/slop-factory/slop-bot/internal/forge/github"
)

type ghRoute struct {
	match  string
	stdout string
	stderr string
	code   int
}

// newRoutedGH answers gh calls by the first route whose match appears in
// the arguments; an unmatched call fails like gh not knowing the endpoint.
func newRoutedGH(t *testing.T, routes ...ghRoute) *fakeGH {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "calls.log")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> " + shq(log) + "\n"
	for i, r := range routes {
		outFile := filepath.Join(dir, "stdout."+strconv.Itoa(i))
		errFile := filepath.Join(dir, "stderr."+strconv.Itoa(i))
		require.NoError(t, os.WriteFile(outFile, []byte(r.stdout), 0o600))
		require.NoError(t, os.WriteFile(errFile, []byte(r.stderr), 0o600))
		script += "if printf '%s' \"$*\" | grep -qF -- " + shq(r.match) + "; then\n" +
			"cat " + shq(outFile) + "\n" +
			"cat " + shq(errFile) + " >&2\n" +
			"exit " + strconv.Itoa(r.code) + "\n" +
			"fi\n"
	}
	script += "exit 1\n"
	bin := filepath.Join(dir, "gh")
	testexec.WriteScript(t, bin, script)
	return &fakeGH{gh: github.New(&github.Options{Runner: execx.Exec{}, Bin: bin}), log: log}
}

func TestChecks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	review := &forge.Review{URL: "https://github.com/o/r/pull/2", Number: 2, Head: "abc123", Base: "main"}

	t.Run("reads head check runs and ignores a stale commit", func(t *testing.T) {
		t.Parallel()
		output := `{"total_count":3,"check_runs":[
			{"name":"build","status":"completed","conclusion":"success","html_url":"https://github.com/o/r/runs/1","head_sha":"abc123"},
			{"name":"test","status":"in_progress","conclusion":null,"html_url":"https://github.com/o/r/runs/2","head_sha":"abc123"},
			{"name":"old","status":"completed","conclusion":"failure","html_url":"https://github.com/o/r/runs/3","head_sha":"def456"}
		]}`
		f := newFakeGH(t, output, "", 0)
		runs, err := f.gh.Checks(ctx, project, review)
		require.NoError(t, err)
		assert.Equal(t, []forge.CheckRun{
			{Name: "build", Status: "completed", Conclusion: "success", URL: "https://github.com/o/r/runs/1", Completed: true},
			{Name: "test", Status: "in_progress", URL: "https://github.com/o/r/runs/2", Completed: false},
		}, runs)
		assert.Equal(t, []string{"api repos/o/r/commits/abc123/check-runs?per_page=100"}, f.calls(t))
	})

	t.Run("no head commit is refused without asking gh", func(t *testing.T) {
		t.Parallel()
		f := newFakeGH(t, `{"check_runs":[]}`, "", 0)
		runs, err := f.gh.Checks(ctx, project, &forge.Review{URL: "https://github.com/o/r/pull/2"})
		require.Error(t, err)
		assert.Nil(t, runs)
		assert.Empty(t, f.calls(t))
	})

	t.Run("gh failure is returned", func(t *testing.T) {
		t.Parallel()
		f := newFakeGH(t, "", "HTTP 502", 1)
		runs, err := f.gh.Checks(ctx, project, review)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "HTTP 502")
		assert.Nil(t, runs)
	})

	t.Run("invalid json is returned", func(t *testing.T) {
		t.Parallel()
		f := newFakeGH(t, "not json", "", 0)
		runs, err := f.gh.Checks(ctx, project, review)
		require.Error(t, err)
		assert.Nil(t, runs)
	})
}

func TestRequiredChecks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("branch protection setting", func(t *testing.T) {
		t.Parallel()
		out := `{"contexts":["ci","lint"],"checks":[{"context":"ci"},{"context":"docs"}]}`
		f := newRoutedGH(t, ghRoute{match: "protection/required_status_checks", stdout: out})
		checks, configured, err := f.gh.RequiredChecks(ctx, project, "main")
		require.NoError(t, err)
		assert.True(t, configured)
		assert.Equal(t, []string{"ci", "lint", "docs"}, checks)
		assert.Equal(t, []string{"api repos/o/r/branches/main/protection/required_status_checks"}, f.calls(t))
	})

	t.Run("ruleset when branch protection has none", func(t *testing.T) {
		t.Parallel()
		rules := `[{"type":"pull_request","parameters":{}},{"type":"required_status_checks","parameters":{"required_status_checks":[{"context":"build"},{"context":"test"}]}}]`
		f := newRoutedGH(t,
			ghRoute{match: "protection/required_status_checks", stderr: "gh: Branch not protected (HTTP 404)", code: 1},
			ghRoute{match: "/rules/branches/", stdout: rules},
		)
		checks, configured, err := f.gh.RequiredChecks(ctx, project, "release/1")
		require.NoError(t, err)
		assert.True(t, configured)
		assert.Equal(t, []string{"build", "test"}, checks)
		assert.Equal(t, []string{
			"api repos/o/r/branches/release%2F1/protection/required_status_checks",
			"api repos/o/r/rules/branches/release%2F1",
		}, f.calls(t))
	})

	t.Run("neither setting", func(t *testing.T) {
		t.Parallel()
		f := newRoutedGH(t,
			ghRoute{match: "protection/required_status_checks", stderr: "gh: Branch not protected (HTTP 404)", code: 1},
			ghRoute{match: "/rules/branches/", stdout: "[]"},
		)
		checks, configured, err := f.gh.RequiredChecks(ctx, project, "main")
		require.NoError(t, err)
		assert.False(t, configured)
		assert.Empty(t, checks)
	})

	t.Run("ruleset without a required checks rule", func(t *testing.T) {
		t.Parallel()
		rules := `[{"type":"pull_request","parameters":{}}]`
		f := newRoutedGH(t,
			ghRoute{match: "protection/required_status_checks", stderr: "gh: Not Found (HTTP 404)", code: 1},
			ghRoute{match: "/rules/branches/", stdout: rules},
		)
		checks, configured, err := f.gh.RequiredChecks(ctx, project, "main")
		require.NoError(t, err)
		assert.False(t, configured)
		assert.Empty(t, checks)
	})

	t.Run("branch protection error is returned when rules also have none", func(t *testing.T) {
		t.Parallel()
		f := newRoutedGH(t,
			ghRoute{match: "protection/required_status_checks", stderr: "HTTP 502", code: 1},
			ghRoute{match: "/rules/branches/", stdout: "[]"},
		)
		checks, configured, err := f.gh.RequiredChecks(ctx, project, "main")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "HTTP 502")
		assert.False(t, configured)
		assert.Nil(t, checks)
	})

	t.Run("empty branch is none without asking gh", func(t *testing.T) {
		t.Parallel()
		f := newFakeGH(t, "", "", 0)
		checks, configured, err := f.gh.RequiredChecks(ctx, project, "  ")
		require.NoError(t, err)
		assert.False(t, configured)
		assert.Empty(t, checks)
		assert.Empty(t, f.calls(t))
	})
}
