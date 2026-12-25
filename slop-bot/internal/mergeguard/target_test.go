package mergeguard_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/mergeguard"
)

func TestParsePR(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]mergeguard.PR{
		"https://github.com/o/app/pull/3":                         {Host: "github.com", Project: "o/app", Number: 3},
		"https://GitHub.com/O/App/pull/3/files":                   {Host: "github.com", Project: "o/app", Number: 3},
		"https://gitlab.example/group/sub/app/-/merge_requests/5": {Host: "gitlab.example", Project: "group/sub/app", Number: 5},
		"https://github.com/o/pull/pull/7":                        {Host: "github.com", Project: "o/pull", Number: 7},
		"https://codeberg.org/o/app/pulls/8":                      {Host: "codeberg.org", Project: "o/app", Number: 8},
	} {
		got, ok := mergeguard.ParsePR(raw)
		assert.True(t, ok, raw)
		assert.Equal(t, want, got, raw)
	}
	for _, raw := range []string{"", "3", "o/app/pull/3", "https://github.com/o/app", "https://github.com/app/pull/3", "https://github.com/o/app/pull/x",
		"https://github.com/o/app/pull", "https://github.com/o/app/pull/0"} {
		_, ok := mergeguard.ParsePR(raw)
		assert.False(t, ok, raw)
	}
}

// With no git to ask (an offline hook that found none), a merge that names
// its pull request by number has no project to hold it to.
func TestATargetWithNoGitToAsk(t *testing.T) {
	t.Parallel()
	f := mergeguard.NewClassifier(nil).Command(t.Context(), "/wt", "gh pr merge 3")
	require.NotNil(t, f)
	require.Len(t, f.Targets, 1)
	assert.Contains(t, f.Targets[0].Unknown, "no origin to tell it by")
	f = mergeguard.NewClassifier(nil).Command(t.Context(), "/wt", "gh pr merge https://github.com/o/app/pull/3")
	require.Len(t, f.Targets, 1)
	assert.Equal(t, "https://github.com/o/app/pull/3", f.Targets[0].URL, "a URL needs none")
}

// What a command says it merges, read as the tool reads it: gh's -m is
// --merge, a switch, and glab's takes a message; -R's value may be
// attached; a host is part of a pull request's identity; and a variable
// that redirects the tool, or a computed merge anywhere in the command,
// leaves the pull request unknown.
func TestTheTargetsACommandMerges(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		cmd  string
		want []mergeguard.Target
	}{
		{"gh pr merge -m -R o/app 9", []mergeguard.Target{{Host: "github.com", Project: "o/app", Number: 9}}},
		{"gh pr merge -m 9 -R o/app", []mergeguard.Target{{Host: "github.com", Project: "o/app", Number: 9}}},
		{"glab mr merge -m 9 -R o/app 4", []mergeguard.Target{{Host: "gitlab.com", Project: "o/app", Number: 4}}},
		{"gh pr merge -R=o/lib 3", []mergeguard.Target{{Host: "github.com", Project: "o/lib", Number: 3}}},
		{"gh pr merge -Ro/lib 3", []mergeguard.Target{{Host: "github.com", Project: "o/lib", Number: 3}}},
		{"gh pr merge -R ghe.example/o/app 3", []mergeguard.Target{{Host: "ghe.example", Project: "o/app", Number: 3}}},
		{"glab mr merge -R group/sub/app 4", []mergeguard.Target{{Host: "gitlab.com", Project: "group/sub/app", Number: 4}}},
		{"gh pr merge -R o/app 0", []mergeguard.Target{{Host: "github.com", Project: "o/app", Branch: "0"}}},
		{"gh api -X PUT repos/o/app/pulls/0/merge", []mergeguard.Target{{Unknown: "the pull request it merges is computed"}}},
		{"curl -X PUT /repos/o/app/pulls/3/merge", []mergeguard.Target{{Unknown: "it names no host"}}},
		{"gh api -X PUT repos/o/app/pulls/3/merge", []mergeguard.Target{{Host: "github.com", Project: "o/app", Number: 3}}},
		{"gh api --hostname ghe.example -X PUT repos/o/app/pulls/3/merge", []mergeguard.Target{{Host: "ghe.example", Project: "o/app", Number: 3}}},
		{"curl -X PUT https://api.github.com/repos/o/app/pulls/3/merge", []mergeguard.Target{{Host: "github.com", Project: "o/app", Number: 3}}},
		{"curl -X PUT https://ghe.example/api/v3/repos/o/app/pulls/3/merge", []mergeguard.Target{{Host: "ghe.example", Project: "o/app", Number: 3}}},
		{"curl -X PUT https://api.github.com/repos/o/app/pulls/3/merge https://api.github.com/repos/o/app/pulls/9/merge",
			[]mergeguard.Target{{Host: "github.com", Project: "o/app", Number: 3}, {Host: "github.com", Project: "o/app", Number: 9}}},
		{"GH_REPO=o/lib gh pr merge -R o/app 3", []mergeguard.Target{{Unknown: "the command sets GH_REPO, which can send it to another repository than the guard sees"}}},
		{"export GH_HOST=ghe.example; gh api -X PUT repos/o/app/pulls/3/merge", []mergeguard.Target{{Unknown: "the command sets GH_HOST, which can send it to another host than the guard sees"}}},
		{"GH_REPO=o/lib gh pr merge https://github.com/o/app/pull/3", []mergeguard.Target{{URL: "https://github.com/o/app/pull/3"}}},
		{"gh api -X PUT repos/o/app/pulls/$N/merge", []mergeguard.Target{{Unknown: "gh api's endpoint is computed"}}},
		{"gh pr merge https://github.com/o/app/pull/3 && gh api -X PUT repos/o/app/pulls/$N/merge",
			[]mergeguard.Target{{URL: "https://github.com/o/app/pull/3"}, {Unknown: "gh api's endpoint is computed"}}},
	} {
		f := mergeguard.NewClassifier(nil).Command(t.Context(), "/wt", tc.cmd)
		require.NotNil(t, f, tc.cmd)
		got := make([]mergeguard.Target, 0, len(f.Targets))
		for _, tg := range f.Targets {
			got = append(got, *tg)
		}
		assert.Equal(t, tc.want, got, tc.cmd)
	}
}

// glab api talks to the host of the clone it runs in, which needn't be
// gitlab.com.
func TestGlabAPIMergesOnItsClonesHost(t *testing.T) {
	t.Parallel()
	g := onBranch(ownBranch, "")
	g.answers["/wt: remote get-url origin"] = "https://gitlab.example/o/app.git"
	f := mergeguard.NewClassifier(g).Command(t.Context(), "/wt", "glab api -X PUT projects/o%2Fapp/merge_requests/4/merge")
	require.NotNil(t, f)
	require.Len(t, f.Targets, 1)
	assert.Equal(t, mergeguard.Target{Host: "gitlab.example", Project: "o/app", Number: 4}, *f.Targets[0])
}

func TestAnOriginOnGitHubsSSHPortIsGitHub(t *testing.T) {
	t.Parallel()
	g := onBranch(ownBranch, "")
	g.answers["/wt: remote get-url origin"] = "ssh://git@ssh.github.com:443/o/app.git"
	f := mergeguard.NewClassifier(g).Command(t.Context(), "/wt", "gh pr merge 3")
	require.NotNil(t, f)
	require.Len(t, f.Targets, 1)
	assert.Equal(t, mergeguard.Target{Host: "github.com", Project: "o/app", Number: 3}, *f.Targets[0])
}
