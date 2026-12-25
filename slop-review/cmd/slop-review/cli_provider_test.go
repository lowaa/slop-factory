package main

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-review/internal/providers"
)

// fakeClaudeCLI is a claude that is logged in (or not) and answers every
// run with result, exiting 1 on an error result as the real one does.
func fakeClaudeCLI(t *testing.T, loggedIn bool, result string) *providers.Factory {
	t.Helper()
	path := filepath.Join(t.TempDir(), "claude")
	status := `{"loggedIn":false}`
	if loggedIn {
		status = `{"loggedIn":true}`
	}
	exit := "0"
	if strings.Contains(result, `"is_error":true`) {
		exit = "1"
	}
	script := "#!/bin/sh\n[ \"$1 $2\" = \"auth status\" ] && { printf '%s' '" + status + "'; exit 0; }\ncat >/dev/null\nprintf '%s' '" + result + "'\nexit " + exit + "\n"
	require.NoError(t, os.WriteFile(path, []byte(script), 0o755))
	// A fake claude runs no sandbox, so needs none of its tools (CI's image
	// has neither bubblewrap nor socat).
	return &providers.Factory{ClaudeCommand: path, ClaudeSandboxTools: []string{}}
}

const claudeReviewResult = `{"is_error":false,"subtype":"success","result":"","structured_output":{"verdict":"approve","summary":"fine","findings":[]},"modelUsage":{"claude-sonnet-5-5":{"inputTokens":100,"outputTokens":20}}}`

const claudeUsageLimitResult = `{"is_error":true,"subtype":"success","result":"You have hit your usage limit"}`

const claudeFallingBackOn = `{"revision":9,"primary":{"provider":"claude","model":"","reasoning_effort":""},
	"fallback":{"provider":"openrouter","model":"central-model","reasoning_effort":""},"fallback_on":[%s]}`

func TestRun_AClaudeRouteReviewsThroughItsCLIAndReportsItsTokens(t *testing.T) {
	rs, recorder := setUpCentral(t)
	t.Setenv("SLOP_REVIEW_BASE_URL", "")
	t.Setenv("SLOP_REVIEW_MODEL", "")

	got, _ := runJSON(t, []string{"--provider=claude"}, fakeClaudeCLI(t, true, claudeReviewResult))
	assert.Empty(t, recorder.all(), "no chat-completions request: Claude Code ran the loop")
	require.Len(t, got.Sessions, 1)
	assert.Equal(t, "claude", got.Sessions[0].Provider)
	assert.Equal(t, int64(120), got.Sessions[0].InputTokens)
	assert.Equal(t, "approve", string(got.Review.Verdict))
	assert.Contains(t, strings.Join(got.Review.Warnings, "\n"), "secret-shaped files")

	run := rs.all()[0].run
	require.NoError(t, run.Validate())
	assert.Equal(t, int64(120), run.Sessions[0].InputTokens)
	assert.Equal(t, got.Review.Warnings, run.Warnings, "the report carries the secrets warning too")
}

// Settings only the managed loop acts on have no effect on a CLI provider:
// the review says so, in the output and in what gets reported, without
// failing the run.
func TestRun_CLIProviderWarnsThatManagedLoopOnlySettingsDidNothing(t *testing.T) {
	rs, _ := setUpCentral(t)
	t.Setenv("SLOP_REVIEW_BASE_URL", "")
	t.Setenv("SLOP_REVIEW_MODEL", "")

	got, _ := runJSON(t, []string{
		"--provider=claude",
		"--max-turns=5",
		"--tool-output-cap-bytes=1024",
		"--context-budget-bytes=3000000",
	}, fakeClaudeCLI(t, true, claudeReviewResult))
	assert.Equal(t, "approve", string(got.Review.Verdict), "the warning does not fail the run")

	warnings := strings.Join(got.Review.Warnings, "\n")
	for _, flag := range []string{"--max-turns", "--tool-output-cap-bytes", "--context-budget-bytes"} {
		assert.Contains(t, warnings, flag+" (SLOP_REVIEW_")
		assert.Contains(t, warnings, flag)
	}
	assert.Contains(t, warnings, "has no effect on provider \"claude\"")
	assert.Contains(t, warnings, "secret-shaped files")

	require.Len(t, rs.all(), 1)
	assert.Equal(t, got.Review.Warnings, rs.all()[0].run.Warnings, "the report carries the ignored-setting warnings too")
}

// A CLI fallback that runs gets the ignored-setting warning for itself,
// while the managed primary that asked for the setting does not.
func TestRun_ACLIFallbackWarnsThatManagedLoopOnlySettingsDidNothing(t *testing.T) {
	rs, _ := setUpCentral(t)
	llm := failingLLMServer(http.StatusPaymentRequired, `{"error":{"message":"Insufficient credits","code":402}}`)
	t.Cleanup(llm.Close)
	t.Setenv("SLOP_REVIEW_BASE_URL", llm.URL)
	t.Setenv("SLOP_REVIEW_PROVIDER", "openrouter")
	t.Setenv("OPENROUTER_API_KEY", "test-key")
	t.Setenv("SLOP_REVIEW_MODEL", "")
	t.Setenv("SLOP_REVIEW_FALLBACK_PROVIDER", "claude")
	t.Setenv("SLOP_REVIEW_FALLBACK_ON", "credits")
	t.Setenv("SLOP_REVIEW_MAX_TURNS", "5")

	got, _ := runJSON(t, nil, fakeClaudeCLI(t, true, claudeReviewResult))
	require.NotNil(t, got.Meta.FellBack)
	assert.Equal(t, "claude", got.Meta.FellBack.To)

	warnings := strings.Join(got.Review.Warnings, "\n")
	assert.Contains(t, warnings, "--max-turns")
	assert.Contains(t, warnings, "has no effect on provider \"claude\"")
	assert.NotContains(t, warnings, "has no effect on provider \"openrouter\"")

	require.Len(t, rs.all(), 1)
	assert.Equal(t, got.Review.Warnings, rs.all()[0].run.Warnings)
}

// claude may read a secret file itself, but nothing slop-review sends is
// unredacted on its account: a fallback session redoing the work never sees
// the file, and the report is not marked as made with --allow-secrets,
// which the report server would refuse to store.
func TestRun_AClaudePrimaryLeavesTheFallbackRedactedAndTheRunStorable(t *testing.T) {
	rs, recorder := setUpCentral(t)
	rs.setProviderConfig(http.StatusOK, sprintfClasses(`"usage_limit"`))
	repo := os.Getenv("SLOP_REVIEW_REPO_ROOT")
	writeFile(t, repo, ".env", "API_KEY=top-secret-value\n")
	runGit(t, repo, "add", ".env")
	runGit(t, repo, "commit", "-m", "add env")

	got, _ := runJSON(t, nil, fakeClaudeCLI(t, true, claudeUsageLimitResult))
	require.NotNil(t, got.Meta.FellBack)
	require.NotEmpty(t, recorder.all())
	for _, req := range recorder.all() {
		for _, m := range req.Messages {
			assert.NotContains(t, m.Content, "top-secret-value", "the fallback was sent the secret file")
		}
	}
	run := rs.all()[0].run
	assert.False(t, run.Config.AllowSecrets)
	assert.Contains(t, strings.Join(got.Review.Warnings, "\n"), "secret-shaped files")
}

// Falling back works the same with a CLI primary: a usage limit hit
// mid-review redoes the session on the fallback.
func TestRun_ACLISessionThatHitsAUsageLimitIsRedoneOnTheFallback(t *testing.T) {
	rs, recorder := setUpCentral(t)
	rs.setProviderConfig(http.StatusOK, sprintfClasses(`"usage_limit"`))

	got, _ := runJSON(t, nil, fakeClaudeCLI(t, true, claudeUsageLimitResult))
	require.NotEmpty(t, recorder.all())
	assert.Equal(t, "central-model", recorder.all()[0].Model)
	require.NotNil(t, got.Meta.FellBack)
	assert.Equal(t, "usage_limit", got.Meta.FellBack.Class)
	assert.Equal(t, "claude", got.Meta.Provider)
	assert.Equal(t, "openrouter", got.Sessions[0].Provider)
	require.NoError(t, rs.all()[0].run.Validate())
}

// A claude that is not logged in can't start: under a config that falls
// back on auth the whole run goes to the fallback, never to another
// provider on its own.
func TestRun_AClaudeThatIsNotLoggedInFallsBackOnlyWhenConfiguredTo(t *testing.T) {
	rs, recorder := setUpCentral(t)
	rs.setProviderConfig(http.StatusOK, sprintfClasses(`"auth"`))
	got, _ := runJSON(t, nil, fakeClaudeCLI(t, false, claudeReviewResult))
	require.NotNil(t, got.Meta.FellBack)
	assert.Equal(t, "auth", got.Meta.FellBack.Class)
	assert.Equal(t, "openrouter", got.Sessions[0].Provider)
	assert.NotEmpty(t, recorder.all())

	rs.setProviderConfig(http.StatusOK, sprintfClasses(`"usage_limit"`))
	err := runWith(nil, os.Stdout, os.Stderr, fakeClaudeCLI(t, false, claudeReviewResult))
	require.ErrorContains(t, err, "claude auth login")
}

func sprintfClasses(classes string) string { return fmt.Sprintf(claudeFallingBackOn, classes) }
