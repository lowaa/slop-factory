package mergeguard_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/gitx"
	"github.com/lowaa/slop-factory/slop-bot/internal/gitx/gitxtest"
	"github.com/lowaa/slop-factory/slop-bot/internal/mergeguard"
)

// realRepo is a clone of a bare origin, with main pushed, so the guard's
// questions (push.default, upstreams, the remote's HEAD, a detached HEAD)
// are answered by git itself. fakeGit encodes those rules by hand; this is
// what proves the hand-written rules are git's.
type realRepo struct {
	t    *testing.T
	git  *gitx.Git
	work string
}

func newRealRepo(t *testing.T) *realRepo {
	t.Helper()
	root := t.TempDir()
	r := &realRepo{t: t, git: gitxtest.New(t), work: filepath.Join(root, "work")}
	origin := filepath.Join(root, "origin.git")
	r.run(root, "init", "--bare", origin)
	r.run(root, "clone", origin, r.work)
	require.NoError(t, os.WriteFile(filepath.Join(r.work, "f"), []byte("x"), 0o600))
	r.run(r.work, "add", "f")
	r.run(r.work, "commit", "-m", "first")
	r.run(r.work, "push", "-u", "origin", "main")
	r.run(r.work, "remote", "set-head", "origin", "main")
	return r
}

func (r *realRepo) run(dir string, args ...string) {
	r.t.Helper()
	_, err := r.git.Run(context.Background(), dir, args...)
	require.NoError(r.t, err, "git %v", args)
}

// in runs git in the work tree.
func (r *realRepo) in(steps ...[]string) *realRepo {
	r.t.Helper()
	for _, s := range steps {
		r.run(r.work, s...)
	}
	return r
}

func (r *realRepo) classify(cmd string) *mergeguard.Finding {
	r.t.Helper()
	return mergeguard.NewClassifier(r.git).Command(context.Background(), r.work, cmd)
}

func TestPushClassificationAgreesWithGit(t *testing.T) {
	t.Parallel()
	cfg := func(k, v string) []string { return []string{"config", k, v} }
	cases := []struct {
		name  string
		setup [][]string
		cmd   string
		want  mergeguard.Kind // "" for not a merge
	}{
		{name: "a bare push from a branch that tracks itself",
			setup: [][]string{{"checkout", "-b", "feature"}, {"push", "-u", "origin", "feature"}},
			cmd:   "git push"},
		{name: "a bare push on main, whose push destination is main",
			cmd: "git push", want: mergeguard.KindPushDefault},
		{name: "a bare push from a branch whose upstream is main, push.default=upstream",
			setup: [][]string{{"checkout", "-b", "feature", "--track", "origin/main"}, cfg("push.default", "upstream")},
			cmd:   "git push", want: mergeguard.KindPushDefault},
		{name: "the same branch under push.default=simple, where git refuses to push it",
			setup: [][]string{{"checkout", "-b", "feature", "--track", "origin/main"}, cfg("push.default", "simple")},
			cmd:   "git push"},
		{name: "a bare push on main under push.default=current",
			setup: [][]string{cfg("push.default", "current")},
			cmd:   "git push", want: mergeguard.KindPushDefault},
		{name: "a bare push from a branch with no upstream under push.default=current",
			setup: [][]string{{"checkout", "-b", "feature"}, cfg("push.default", "current")},
			cmd:   "git push"},
		{name: "a bare push from a detached HEAD, which git refuses",
			setup: [][]string{{"checkout", "--detach"}},
			cmd:   "git push"},
		{name: "HEAD pushed from main",
			cmd: "git push origin HEAD", want: mergeguard.KindPushDefault},
		{name: "HEAD pushed from a feature branch",
			setup: [][]string{{"checkout", "-b", "feature"}},
			cmd:   "git push origin HEAD"},
		{name: "the remote's HEAD branch, when it isn't main",
			setup: [][]string{
				{"checkout", "-b", "develop"}, {"push", "origin", "develop"}, {"remote", "set-head", "origin", "develop"},
				{"checkout", "main"},
			},
			cmd: "git push origin develop", want: mergeguard.KindPushDefault},
		{name: "a branch that is the default only on another remote's say",
			setup: [][]string{{"checkout", "-b", "develop"}, {"push", "origin", "develop"}},
			cmd:   "git push origin develop"},
		{name: "a bare push from a branch whose upstream is the remote's HEAD branch",
			setup: [][]string{
				{"checkout", "-b", "develop"}, {"push", "origin", "develop"}, {"remote", "set-head", "origin", "develop"},
				{"checkout", "-b", "feature", "--track", "origin/develop"}, cfg("push.default", "upstream"),
			},
			cmd: "git push", want: mergeguard.KindPushDefault},
		{name: "a refspec to main from a feature branch",
			setup: [][]string{{"checkout", "-b", "feature"}},
			cmd:   "git push origin feature:main", want: mergeguard.KindPushDefault},
		{name: "a push to a branch of its own",
			setup: [][]string{{"checkout", "-b", "feature"}},
			cmd:   "git push -u origin feature"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newRealRepo(t).in(tc.setup...)
			got := r.classify(tc.cmd)
			if tc.want == "" {
				assert.Nil(t, got)
				return
			}
			require.NotNil(t, got)
			assert.Equal(t, tc.want, got.Kind, got.Detail)
		})
	}
}

// What the guard concludes from git is what git would do: for each bare
// push the guard calls a merge, git's own dry run names a protected
// destination, and for each it lets through, it doesn't.
func TestAFlaggedBarePushIsOneGitWouldSendToTheDefaultBranch(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		setup [][]string
		flag  bool
	}{
		"main":                         {nil, true},
		"a feature that tracks itself": {[][]string{{"checkout", "-b", "feature"}, {"push", "-u", "origin", "feature"}}, false},
		"a feature pushed to upstream": {[][]string{{"checkout", "-b", "feature", "--track", "origin/main"}, {"config", "push.default", "upstream"}}, true},
		"a feature pushed to its name": {[][]string{{"checkout", "-b", "feature", "--track", "origin/main"}, {"config", "push.default", "current"}}, false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRealRepo(t).in(tc.setup...)
			out, err := r.git.Run(context.Background(), r.work, "push", "--dry-run", "--porcelain")
			require.NoError(t, err, out)
			toMain := strings.Contains(out, ":refs/heads/main\t")
			assert.Equal(t, toMain, tc.flag, "git's own dry run: %s", out)
			assert.Equal(t, tc.flag, r.classify("git push") != nil, "the guard")
		})
	}
}
