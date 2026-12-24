package github_test

import (
	"context"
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

const jsonFields = "number,url,state,headRefName,headRefOid,baseRefName,isCrossRepository,headRepositoryOwner"

const reviewFields = jsonFields + ",body,closingIssuesReferences"

var project = &forge.Project{Host: "github.com", Path: "o/r"}

// fakeGH is a gh that logs its arguments, one call per line, and answers
// with canned output.
type fakeGH struct {
	gh  *github.GitHub
	log string
}

func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func newFakeGH(t *testing.T, stdout, stderr string, code int) *fakeGH {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "calls.log")
	outFile := filepath.Join(dir, "stdout")
	errFile := filepath.Join(dir, "stderr")
	require.NoError(t, os.WriteFile(outFile, []byte(stdout), 0o600))
	require.NoError(t, os.WriteFile(errFile, []byte(stderr), 0o600))
	bin := filepath.Join(dir, "gh")
	testexec.WriteScript(t, bin, "#!/bin/sh\n"+
		"printf '%s\\n' \"$*\" >> "+shq(log)+"\n"+
		"cat "+shq(outFile)+"\n"+
		"cat "+shq(errFile)+" >&2\n"+
		"exit "+strconv.Itoa(code)+"\n")
	return &fakeGH{gh: github.New(&github.Options{Runner: execx.Exec{}, Bin: bin}), log: log}
}

func (f *fakeGH) calls(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile(f.log)
	if os.IsNotExist(err) {
		return nil
	}
	require.NoError(t, err)
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func TestDetect(t *testing.T) {
	t.Parallel()
	g := github.New(&github.Options{Runner: execx.Exec{}})
	assert.Equal(t, "github", g.Name())
	for _, host := range []string{"github.com", "ssh.github.com"} {
		t.Run(host, func(t *testing.T) {
			t.Parallel()
			p, ok := g.Detect(&forge.Remote{Host: host, Path: "o/r"})
			require.True(t, ok)
			assert.Equal(t, &forge.Project{Host: "github.com", Path: "o/r"}, p)
		})
	}
	t.Run("other host", func(t *testing.T) {
		t.Parallel()
		p, ok := g.Detect(&forge.Remote{Host: "gitlab.com", Path: "o/r"})
		assert.False(t, ok)
		assert.Nil(t, p)
	})
}

const (
	openPR   = `{"number":2,"url":"https://github.com/o/r/pull/2","state":"OPEN","headRefName":"feat","headRefOid":"abc123","baseRefName":"main","isCrossRepository":false,"headRepositoryOwner":{"login":"o"}}`
	mergedPR = `{"number":3,"url":"https://github.com/o/r/pull/3","state":"MERGED","headRefName":"feat","headRefOid":"abc123","baseRefName":"main","isCrossRepository":false,"headRepositoryOwner":{"login":"o"}}`
	closedPR = `{"number":1,"url":"https://github.com/o/r/pull/1","state":"CLOSED","headRefName":"feat","headRefOid":"abc123","baseRefName":"main","isCrossRepository":false,"headRepositoryOwner":{"login":"o"}}`
	forkPR   = `{"number":9,"url":"https://github.com/o/r/pull/9","state":"OPEN","headRefName":"feat","headRefOid":"abc123","baseRefName":"main","isCrossRepository":true,"headRepositoryOwner":{"login":"fork"}}`
)

func TestFindReview(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("gh arguments", func(t *testing.T) {
		t.Parallel()
		f := newFakeGH(t, "[]", "", 0)
		_, err := f.gh.FindReview(ctx, project, "feat")
		require.NoError(t, err)
		assert.Equal(t, []string{"pr list --repo github.com/o/r --head feat --state all --limit 20 --json " + jsonFields}, f.calls(t))
	})

	t.Run("prefers open over a newer merged", func(t *testing.T) {
		t.Parallel()
		f := newFakeGH(t, "["+mergedPR+","+openPR+","+closedPR+"]", "", 0)
		r, err := f.gh.FindReview(ctx, project, "feat")
		require.NoError(t, err)
		assert.Equal(t, &forge.Review{URL: "https://github.com/o/r/pull/2", Number: 2, State: forge.StateOpen, Branch: "feat", Head: "abc123", Base: "main", Project: "o/r"}, r)
	})

	t.Run("none open returns the newest merged", func(t *testing.T) {
		t.Parallel()
		f := newFakeGH(t, "["+mergedPR+","+closedPR+"]", "", 0)
		r, err := f.gh.FindReview(ctx, project, "feat")
		require.NoError(t, err)
		require.NotNil(t, r)
		assert.Equal(t, 3, r.Number)
		assert.Equal(t, forge.StateMerged, r.State)
	})

	t.Run("none open returns the newest closed", func(t *testing.T) {
		t.Parallel()
		f := newFakeGH(t, "["+closedPR+","+mergedPR+"]", "", 0)
		r, err := f.gh.FindReview(ctx, project, "feat")
		require.NoError(t, err)
		require.NotNil(t, r)
		assert.Equal(t, 1, r.Number)
		assert.Equal(t, forge.StateClosed, r.State)
	})

	t.Run("skips cross-repository", func(t *testing.T) {
		t.Parallel()
		f := newFakeGH(t, "["+forkPR+","+mergedPR+"]", "", 0)
		r, err := f.gh.FindReview(ctx, project, "feat")
		require.NoError(t, err)
		require.NotNil(t, r)
		assert.Equal(t, 3, r.Number)
	})

	t.Run("only a fork's is none", func(t *testing.T) {
		t.Parallel()
		f := newFakeGH(t, "["+forkPR+"]", "", 0)
		r, err := f.gh.FindReview(ctx, project, "feat")
		require.NoError(t, err)
		assert.Nil(t, r)
	})

	t.Run("no pull requests", func(t *testing.T) {
		t.Parallel()
		f := newFakeGH(t, "[]", "", 0)
		r, err := f.gh.FindReview(ctx, project, "feat")
		require.NoError(t, err)
		assert.Nil(t, r)
	})

	t.Run("gh fails", func(t *testing.T) {
		t.Parallel()
		f := newFakeGH(t, "", "gh: not logged in", 1)
		r, err := f.gh.FindReview(ctx, project, "feat")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "gh: not logged in")
		assert.Nil(t, r)
	})

	t.Run("invalid json", func(t *testing.T) {
		t.Parallel()
		f := newFakeGH(t, "not json", "", 0)
		r, err := f.gh.FindReview(ctx, project, "feat")
		require.Error(t, err)
		assert.Nil(t, r)
	})

	t.Run("empty branch is refused without asking gh", func(t *testing.T) {
		t.Parallel()
		f := newFakeGH(t, "[]", "", 0)
		r, err := f.gh.FindReview(ctx, project, "")
		require.ErrorIs(t, err, forge.ErrEmptyBranch)
		assert.Nil(t, r)
		assert.Empty(t, f.calls(t), "gh must not be called")
	})

	t.Run("whitespace branch is refused without asking gh", func(t *testing.T) {
		t.Parallel()
		f := newFakeGH(t, "[]", "", 0)
		r, err := f.gh.FindReview(ctx, project, "  ")
		require.ErrorIs(t, err, forge.ErrEmptyBranch)
		assert.Nil(t, r)
		assert.Empty(t, f.calls(t), "gh must not be called")
	})

	t.Run("gh missing", func(t *testing.T) {
		t.Parallel()
		g := github.New(&github.Options{Runner: execx.Exec{}, Bin: filepath.Join(t.TempDir(), "no-gh")})
		r, err := g.FindReview(ctx, project, "feat")
		require.Error(t, err)
		assert.Nil(t, r)
	})
}

func TestReviewNotThisProject(t *testing.T) {
	t.Parallel()
	tests := map[string]string{
		"another host":     "https://gitlab.com/o/r/pull/3",
		"another project":  "https://github.com/o/other/pull/3",
		"a prefix project": "https://github.com/o/r2/pull/3",
		"not a pull url":   "https://github.com/o/r/issues/3",
		"no number":        "https://github.com/o/r/pull/",
		"non-numeric":      "https://github.com/o/r/pull/abc",
		"zero":             "https://github.com/o/r/pull/0",
		"negative":         "https://github.com/o/r/pull/-4",
		"http scheme":      "http://github.com/o/r/pull/3",
		"empty":            "",
	}
	for name, raw := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFakeGH(t, "{}", "", 0)
			r, err := f.gh.Review(context.Background(), project, raw)
			require.ErrorIs(t, err, forge.ErrNotThisProject)
			assert.Nil(t, r)
			assert.Empty(t, f.calls(t), "gh must not be called")
		})
	}
}

func TestReview(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("case-insensitive match", func(t *testing.T) {
		t.Parallel()
		f := newFakeGH(t, openPR, "", 0)
		r, err := f.gh.Review(ctx, project, "https://GitHub.com/O/R/pull/2")
		require.NoError(t, err)
		assert.Equal(t, 2, r.Number)
		assert.Equal(t, forge.StateOpen, r.State)
	})

	t.Run("suffix after the number", func(t *testing.T) {
		t.Parallel()
		f := newFakeGH(t, openPR, "", 0)
		_, err := f.gh.Review(ctx, project, "https://github.com/o/r/pull/34/files")
		require.NoError(t, err)
		assert.Equal(t, []string{"pr view 34 --repo github.com/o/r --json " + reviewFields}, f.calls(t))
	})

	t.Run("body and closing issues", func(t *testing.T) {
		t.Parallel()
		pr := `{"number":2,"url":"https://github.com/o/r/pull/2","state":"OPEN","headRefName":"feat","headRefOid":"abc123","baseRefName":"main","isCrossRepository":false,"headRepositoryOwner":{"login":"o"},"body":"Part of #34 — do not close #34","closingIssuesReferences":[{"number":34,"repository":{"name":"r","owner":{"login":"o"}}}]}`
		f := newFakeGH(t, pr, "", 0)
		r, err := f.gh.Review(ctx, project, "https://github.com/o/r/pull/2")
		require.NoError(t, err)
		assert.Equal(t, "Part of #34 — do not close #34", r.Body)
		assert.Equal(t, []forge.IssueRef{{Project: "o/r", Number: 34}}, r.ClosingIssuesReferences)
		assert.Equal(t, "o/r", r.Project)
	})

	t.Run("not found", func(t *testing.T) {
		t.Parallel()
		f := newFakeGH(t, "", "GraphQL: Could not resolve to a PullRequest with the number of 99.", 1)
		r, err := f.gh.Review(ctx, project, "https://github.com/o/r/pull/99")
		require.ErrorIs(t, err, forge.ErrNotFound)
		assert.Nil(t, r)
	})

	t.Run("other gh failure", func(t *testing.T) {
		t.Parallel()
		f := newFakeGH(t, "", "HTTP 502", 1)
		_, err := f.gh.Review(ctx, project, "https://github.com/o/r/pull/99")
		require.Error(t, err)
		assert.NotErrorIs(t, err, forge.ErrNotFound)
		assert.NotErrorIs(t, err, forge.ErrNotThisProject)
		assert.Contains(t, err.Error(), "HTTP 502")
	})

	t.Run("invalid json", func(t *testing.T) {
		t.Parallel()
		f := newFakeGH(t, "nope", "", 0)
		_, err := f.gh.Review(ctx, project, "https://github.com/o/r/pull/2")
		require.Error(t, err)
	})

	t.Run("cross-repository branch is qualified", func(t *testing.T) {
		t.Parallel()
		f := newFakeGH(t, forkPR, "", 0)
		r, err := f.gh.Review(ctx, project, "https://github.com/o/r/pull/9")
		require.NoError(t, err)
		assert.Equal(t, "fork:feat", r.Branch)
	})
}
