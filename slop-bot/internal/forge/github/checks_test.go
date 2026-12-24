package github_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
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

func checkRunEntry(name, status, conclusion, htmlURL, headSHA string) string {
	conclusionJSON := "null"
	if conclusion != "" {
		conclusionJSON = strconv.Quote(conclusion)
	}
	return fmt.Sprintf(`{"name":%s,"status":%s,"conclusion":%s,"html_url":%s,"head_sha":%s}`,
		strconv.Quote(name), strconv.Quote(status), conclusionJSON, strconv.Quote(htmlURL), strconv.Quote(headSHA))
}

func checkRunsJSON(total int, entries ...string) string {
	return fmt.Sprintf(`{"total_count":%d,"check_runs":[%s]}`, total, strings.Join(entries, ","))
}

func statusEntry(context, state, targetURL, apiURL string) string {
	return fmt.Sprintf(`{"context":%s,"state":%s,"target_url":%s,"url":%s}`,
		strconv.Quote(context), strconv.Quote(state), strconv.Quote(targetURL), strconv.Quote(apiURL))
}

func statusesJSON(total int, entries ...string) string {
	return fmt.Sprintf(`{"total_count":%d,"statuses":[%s]}`, total, strings.Join(entries, ","))
}

func TestChecks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	review := &forge.Review{URL: "https://github.com/o/r/pull/2", Number: 2, Head: "abc123", Base: "main"}
	emptyStatuses := statusesJSON(0)

	t.Run("reads head check runs and commit statuses and ignores a stale commit", func(t *testing.T) {
		t.Parallel()
		runs := checkRunsJSON(3,
			checkRunEntry("build", "completed", "success", "https://github.com/o/r/runs/1", "abc123"),
			checkRunEntry("test", "in_progress", "", "https://github.com/o/r/runs/2", "abc123"),
			checkRunEntry("old", "completed", "failure", "https://github.com/o/r/runs/3", "def456"),
		)
		statuses := statusesJSON(2,
			statusEntry("ci/status", "success", "https://ci.example/1", "https://api.github.com/statuses/1"),
			statusEntry("pending", "pending", "", "https://api.github.com/statuses/2"),
		)
		f := newRoutedGH(t,
			ghRoute{match: "check-runs", stdout: runs},
			ghRoute{match: "/status", stdout: statuses},
		)
		got, err := f.gh.Checks(ctx, project, review)
		require.NoError(t, err)
		assert.Equal(t, []forge.CheckRun{
			{Name: "build", Status: "completed", Conclusion: "success", URL: "https://github.com/o/r/runs/1", Completed: true},
			{Name: "test", Status: "in_progress", URL: "https://github.com/o/r/runs/2", Completed: false},
			{Name: "ci/status", Status: "completed", Conclusion: "success", URL: "https://ci.example/1", Completed: true},
			{Name: "pending", Status: "in_progress", URL: "https://api.github.com/statuses/2", Completed: false},
		}, got)
		assert.Equal(t, []string{
			"api repos/o/r/commits/abc123/check-runs?per_page=100",
			"api repos/o/r/commits/abc123/status?per_page=100",
		}, f.calls(t))
	})

	t.Run("paginates every page of check runs", func(t *testing.T) {
		t.Parallel()
		entries := make([]string, 100)
		for i := range entries {
			entries[i] = checkRunEntry(fmt.Sprintf("run-%03d", i), "completed", "success", fmt.Sprintf("https://github.com/o/r/runs/%d", i), "abc123")
		}
		page1 := checkRunsJSON(101, entries...)
		page2 := checkRunsJSON(101, checkRunEntry("run-100", "completed", "success", "https://github.com/o/r/runs/100", "abc123"))
		f := newRoutedGH(t,
			ghRoute{match: "check-runs?per_page=100&page=2", stdout: page2},
			ghRoute{match: "check-runs", stdout: page1},
			ghRoute{match: "/status", stdout: emptyStatuses},
		)
		got, err := f.gh.Checks(ctx, project, review)
		require.NoError(t, err)
		require.Len(t, got, 101)
		assert.Equal(t, "run-000", got[0].Name)
		assert.Equal(t, "run-100", got[100].Name)
		assert.Equal(t, []string{
			"api repos/o/r/commits/abc123/check-runs?per_page=100",
			"api repos/o/r/commits/abc123/check-runs?per_page=100&page=2",
			"api repos/o/r/commits/abc123/status?per_page=100",
		}, f.calls(t))
	})

	t.Run("fails when total_count has check runs not returned", func(t *testing.T) {
		t.Parallel()
		page := checkRunsJSON(29,
			checkRunEntry("one", "completed", "success", "https://github.com/o/r/runs/1", "abc123"),
			checkRunEntry("two", "completed", "success", "https://github.com/o/r/runs/2", "abc123"),
			checkRunEntry("three", "completed", "success", "https://github.com/o/r/runs/3", "abc123"),
			checkRunEntry("four", "completed", "success", "https://github.com/o/r/runs/4", "abc123"),
			checkRunEntry("five", "completed", "success", "https://github.com/o/r/runs/5", "abc123"),
		)
		f := newRoutedGH(t,
			ghRoute{match: "check-runs", stdout: page},
			ghRoute{match: "/status", stdout: emptyStatuses},
		)
		got, err := f.gh.Checks(ctx, project, review)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "read 5 of 29 check runs for abc123")
		assert.Nil(t, got)
	})

	t.Run("paginates every page of commit statuses", func(t *testing.T) {
		t.Parallel()
		entries := make([]string, 100)
		for i := range entries {
			entries[i] = statusEntry(fmt.Sprintf("status-%03d", i), "success", fmt.Sprintf("https://ci.example/%d", i), "")
		}
		page1 := statusesJSON(101, entries...)
		page2 := statusesJSON(101, statusEntry("status-100", "success", "https://ci.example/100", ""))
		f := newRoutedGH(t,
			ghRoute{match: "check-runs", stdout: checkRunsJSON(0)},
			ghRoute{match: "status?per_page=100&page=2", stdout: page2},
			ghRoute{match: "/status", stdout: page1},
		)
		got, err := f.gh.Checks(ctx, project, review)
		require.NoError(t, err)
		require.Len(t, got, 101)
		assert.Equal(t, "status-000", got[0].Name)
		assert.Equal(t, "status-100", got[100].Name)
	})

	t.Run("fails when total_count has commit statuses not returned", func(t *testing.T) {
		t.Parallel()
		statuses := statusesJSON(29, statusEntry("ci", "success", "https://ci.example/1", "https://api.github.com/statuses/1"))
		f := newRoutedGH(t,
			ghRoute{match: "check-runs", stdout: checkRunsJSON(0)},
			ghRoute{match: "/status", stdout: statuses},
		)
		got, err := f.gh.Checks(ctx, project, review)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "read 1 of 29 commit statuses for abc123")
		assert.Nil(t, got)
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

	t.Run("status failure is returned", func(t *testing.T) {
		t.Parallel()
		f := newRoutedGH(t,
			ghRoute{match: "check-runs", stdout: checkRunsJSON(0)},
			ghRoute{match: "/status", stderr: "HTTP 502", code: 1},
		)
		runs, err := f.gh.Checks(ctx, project, review)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "HTTP 502")
		assert.Nil(t, runs)
	})

	t.Run("invalid status json is returned", func(t *testing.T) {
		t.Parallel()
		f := newRoutedGH(t,
			ghRoute{match: "check-runs", stdout: checkRunsJSON(0)},
			ghRoute{match: "/status", stdout: "not json"},
		)
		runs, err := f.gh.Checks(ctx, project, review)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "reading gh api status output")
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
	const notProtected = "gh: Branch not protected (HTTP 404)"
	const notFound = "gh: Not Found (HTTP 404)"
	const freePlan = "gh: Upgrade to GitHub Pro or make this repository public to enable this feature. (HTTP 403)"
	const noAdmin = "gh: Must have admin rights to Repository. (HTTP 403)"

	protectionRoute := func(stdout string) ghRoute {
		return ghRoute{match: "protection/required_status_checks", stdout: stdout}
	}
	rulesRoute := func(stdout string) ghRoute {
		return ghRoute{match: "/rules/branches/", stdout: stdout}
	}
	rulesWith := func(names ...string) string {
		entries := make([]string, len(names))
		for i, n := range names {
			entries[i] = fmt.Sprintf(`{"context":%s}`, strconv.Quote(n))
		}
		return fmt.Sprintf(`[{"type":"required_status_checks","parameters":{"required_status_checks":[%s]}}]`, strings.Join(entries, ","))
	}

	t.Run("branch protection and rulesets add up", func(t *testing.T) {
		t.Parallel()
		protection := `{"contexts":["ci","lint",""],"checks":[{"context":"ci"},{"context":"docs"}]}`
		f := newRoutedGH(t,
			protectionRoute(protection),
			rulesRoute(rulesWith("build", "ci", "")),
		)
		checks, configured, err := f.gh.RequiredChecks(ctx, project, "main")
		require.NoError(t, err)
		assert.True(t, configured)
		assert.Equal(t, []string{"ci", "lint", "docs", "build"}, checks)
		assert.Equal(t, []string{
			"api repos/o/r/branches/main/protection/required_status_checks",
			"api repos/o/r/rules/branches/main",
		}, f.calls(t))
	})

	t.Run("ruleset only when branch protection has none", func(t *testing.T) {
		t.Parallel()
		f := newRoutedGH(t,
			ghRoute{match: "protection/required_status_checks", stderr: notProtected, code: 1},
			rulesRoute(rulesWith("build", "test")),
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

	t.Run("branch protection only when ruleset has none", func(t *testing.T) {
		t.Parallel()
		f := newRoutedGH(t,
			protectionRoute(`{"contexts":["ci"]}`),
			rulesRoute(`[]`),
		)
		checks, configured, err := f.gh.RequiredChecks(ctx, project, "main")
		require.NoError(t, err)
		assert.True(t, configured)
		assert.Equal(t, []string{"ci"}, checks)
	})

	t.Run("neither setting", func(t *testing.T) {
		t.Parallel()
		f := newRoutedGH(t,
			ghRoute{match: "protection/required_status_checks", stderr: notProtected, code: 1},
			rulesRoute("[]"),
		)
		checks, configured, err := f.gh.RequiredChecks(ctx, project, "main")
		require.NoError(t, err)
		assert.False(t, configured)
		assert.Empty(t, checks)
	})

	t.Run("free plan 403 on both means no setting", func(t *testing.T) {
		t.Parallel()
		f := newRoutedGH(t,
			ghRoute{match: "protection/required_status_checks", stderr: freePlan, code: 1},
			ghRoute{match: "/rules/branches/", stderr: freePlan, code: 1},
		)
		checks, configured, err := f.gh.RequiredChecks(ctx, project, "main")
		require.NoError(t, err)
		assert.False(t, configured)
		assert.Empty(t, checks)
	})

	t.Run("token without admin 403 means no setting", func(t *testing.T) {
		t.Parallel()
		f := newRoutedGH(t,
			ghRoute{match: "protection/required_status_checks", stderr: noAdmin, code: 1},
			ghRoute{match: "/rules/branches/", stderr: "gh: Resource not accessible by integration (HTTP 403)", code: 1},
		)
		checks, configured, err := f.gh.RequiredChecks(ctx, project, "main")
		require.NoError(t, err)
		assert.False(t, configured)
		assert.Empty(t, checks)
	})

	t.Run("403 protection falls through to ruleset", func(t *testing.T) {
		t.Parallel()
		f := newRoutedGH(t,
			ghRoute{match: "protection/required_status_checks", stderr: freePlan, code: 1},
			rulesRoute(rulesWith("build")),
		)
		checks, configured, err := f.gh.RequiredChecks(ctx, project, "main")
		require.NoError(t, err)
		assert.True(t, configured)
		assert.Equal(t, []string{"build"}, checks)
	})

	t.Run("403 ruleset still leaves branch protection checks", func(t *testing.T) {
		t.Parallel()
		f := newRoutedGH(t,
			protectionRoute(`{"contexts":["ci"]}`),
			ghRoute{match: "/rules/branches/", stderr: freePlan, code: 1},
		)
		checks, configured, err := f.gh.RequiredChecks(ctx, project, "main")
		require.NoError(t, err)
		assert.True(t, configured)
		assert.Equal(t, []string{"ci"}, checks)
	})

	t.Run("branch name containing 404 is not not-found", func(t *testing.T) {
		t.Parallel()
		f := newRoutedGH(t,
			ghRoute{match: "protection/required_status_checks", stderr: "gh: branch fix-404 request failed (HTTP 502)", code: 1},
			rulesRoute("[]"),
		)
		checks, configured, err := f.gh.RequiredChecks(ctx, project, "fix-404")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "HTTP 502")
		assert.False(t, configured)
		assert.Nil(t, checks)
	})

	t.Run("ruleset error is returned", func(t *testing.T) {
		t.Parallel()
		f := newRoutedGH(t,
			ghRoute{match: "protection/required_status_checks", stderr: notProtected, code: 1},
			ghRoute{match: "/rules/branches/", stderr: "HTTP 502", code: 1},
		)
		checks, configured, err := f.gh.RequiredChecks(ctx, project, "main")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "HTTP 502")
		assert.False(t, configured)
		assert.Nil(t, checks)
	})

	t.Run("invalid branch protection json is returned", func(t *testing.T) {
		t.Parallel()
		f := newRoutedGH(t,
			protectionRoute("not json"),
			rulesRoute("[]"),
		)
		checks, configured, err := f.gh.RequiredChecks(ctx, project, "main")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "reading gh api required_status_checks output")
		assert.False(t, configured)
		assert.Nil(t, checks)
	})

	t.Run("invalid ruleset json is returned", func(t *testing.T) {
		t.Parallel()
		f := newRoutedGH(t,
			protectionRoute(`{"contexts":["ci"]}`),
			rulesRoute("not json"),
		)
		checks, configured, err := f.gh.RequiredChecks(ctx, project, "main")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "reading gh api rules output")
		assert.False(t, configured)
		assert.Nil(t, checks)
	})

	t.Run("ruleset without a required checks rule", func(t *testing.T) {
		t.Parallel()
		rules := `[{"type":"pull_request","parameters":{}}]`
		f := newRoutedGH(t,
			ghRoute{match: "protection/required_status_checks", stderr: notFound, code: 1},
			rulesRoute(rules),
		)
		checks, configured, err := f.gh.RequiredChecks(ctx, project, "main")
		require.NoError(t, err)
		assert.False(t, configured)
		assert.Empty(t, checks)
	})

	t.Run("branch protection error is returned", func(t *testing.T) {
		t.Parallel()
		f := newRoutedGH(t,
			ghRoute{match: "protection/required_status_checks", stderr: "HTTP 502", code: 1},
			rulesRoute("[]"),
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

func TestGHWhenBinIsMissing(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	gh := github.New(&github.Options{Runner: execx.Exec{}})
	got, err := gh.Checks(context.Background(), project, &forge.Review{URL: "https://github.com/o/r/pull/2", Head: "abc123"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "gh isn't installed")
	assert.Nil(t, got)
}
