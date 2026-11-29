package upgrade_test

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/execx"
	"github.com/lowaa/slop-factory/slop-bot/internal/upgrade"
	"github.com/lowaa/slop-factory/slop-bot/internal/upgrade/upgradetest"
)

var errInjected = errors.New("injected")

// failingGit is the real git, but fails the first command whose argv
// starts with fail: the error the real one would give there, injected.
type failingGit struct {
	upgrade.Git
	fail []string
}

func (g *failingGit) Run(ctx context.Context, dir string, args ...string) (string, error) {
	if len(args) >= len(g.fail) && slices.Equal(args[:len(g.fail)], g.fail) {
		return "", errInjected
	}
	return g.Git.Run(ctx, dir, args...)
}

// failingGo is the real runner, but fails the go command whose argv (past
// -C <dir>) starts with fail, run in the checkout rather than outside it.
type failingGo struct {
	execx.Exec
	fail []string
}

func (r failingGo) Run(ctx context.Context, c *execx.Command) (*execx.Result, error) {
	a := c.Args
	if filepath.Base(c.Path) == "go" && len(a) >= 2+len(r.fail) && slices.Equal(a[2:2+len(r.fail)], r.fail) &&
		(a[1] != "/" || r.fail[0] != "env") {
		return nil, errInjected
	}
	return r.Exec.Run(ctx, c)
}

// Each step's failure stops the upgrade with that failure, before the
// binary is touched.
func TestAFailingStepLeavesTheBinaryAsItWas(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		git  []string
		gos  []string
		// first, when set, runs a whole upgrade first, so the failure is
		// in a checkout that already exists.
		first bool
	}{
		{name: "clone", git: []string{"clone"}},
		{name: "sparse checkout of the clone", git: []string{"sparse-checkout"}},
		{name: "origin", git: []string{"remote", "get-url"}},
		{name: "cloning afresh for another repo", git: []string{"clone"}, first: true},
		{name: "fetch", git: []string{"fetch"}},
		{name: "resolving the ref", git: []string{"rev-parse"}},
		{name: "checkout", git: []string{"checkout"}},
		{name: "clean", git: []string{"clean"}},
		{name: "describe", git: []string{"describe"}},
		{name: "reading go.work", gos: []string{"work", "edit", "-json"}},
		{name: "reading go.mod", gos: []string{"mod", "edit"}},
		{name: "trimming the workspace", gos: []string{"work", "edit", "-dropuse=./other"}},
		{name: "the go the source picks", gos: []string{"env", "GOVERSION"}},
		{name: "build", gos: []string{"build"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			if tc.first {
				_, _, err := f.upgrade("main")
				require.NoError(t, err)
				// Rolled back, as a person would: a rename, since writing
				// over a binary just run can meet ETXTBSY.
				require.NoError(t, os.Rename(f.target+".prev", f.target))
				// Another repo, so the checkout is cloned afresh.
				f.repo = upgradetest.New(t)
			}
			o := &upgrade.Options{Runner: execx.Exec{}, Dir: f.cache, UID: os.Getuid(), Logger: slog.New(slog.DiscardHandler)}
			upgradetest.Options(t)(o)
			if tc.git != nil {
				o.Git = &failingGit{Git: o.Git, fail: tc.git}
			}
			if tc.gos != nil {
				o.Runner = failingGo{fail: tc.gos}
			}
			var err error
			f.b, err = upgrade.New(o)
			require.NoError(t, err)

			_, _, err = f.upgrade("main")
			require.ErrorIs(t, err, errInjected)
			assertUntouched(t, f)
		})
	}
}

// The layout's assumptions about the source are checked, not trusted.
func TestASourceNotLaidOutAsExpectedIsRefused(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		files map[string]string
		want  string
	}{
		"no app in go.work": {
			files: map[string]string{"go.work": "go 1.22\n\nuse ./lib\n"},
			want:  "the repo's go.work doesn't use app",
		},
		"app module path elsewhere": {
			files: map[string]string{"app/go.mod": "module example.com/fx/elsewhere\n\ngo 1.22\n"},
			want:  "doesn't end in /app",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.repo.Commit(name, tc.files)
			f.repo.Push()
			_, _, err := f.upgrade("main")
			require.ErrorContains(t, err, tc.want)
			assertUntouched(t, f)
		})
	}
}

func TestASourceWithoutAGoWorkIsRefused(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.repo.Remove("go.work")
	f.repo.Push()
	_, _, err := f.upgrade("main")
	require.ErrorContains(t, err, "no go.work at its root")
	assertUntouched(t, f)
}

// A symlinked cache dir could point anywhere, someone else's dir included.
func TestASymlinkedCacheDirIsRefused(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	require.NoError(t, os.MkdirAll(filepath.Dir(f.cache), 0o700))
	require.NoError(t, os.Symlink(t.TempDir(), f.cache))
	_, err := f.b.Lock()
	require.ErrorContains(t, err, "isn't a directory")
	_, err = f.b.Checkout(f.ctx(), f.repo.URL, "main")
	require.ErrorContains(t, err, "isn't a directory")
}

// A symlinked checkout is refused, not followed: the checkout's clean
// would remove whatever the link's target holds that its repo doesn't.
func TestASymlinkedCheckoutIsRefused(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	_, _, err := f.upgrade("main")
	require.NoError(t, err)
	elsewhere := filepath.Join(t.TempDir(), "checkout")
	require.NoError(t, os.Rename(f.b.Source(), elsewhere))
	require.NoError(t, os.Symlink(elsewhere, f.b.Source()))
	keep := filepath.Join(elsewhere, "untracked")
	require.NoError(t, os.WriteFile(keep, nil, 0o600))

	_, err = f.b.Checkout(f.ctx(), f.repo.URL, "main")
	require.ErrorContains(t, err, "isn't a directory")
	assert.FileExists(t, keep, "the link's target is left alone")
}

// Checkout checks its arguments itself, not only the CLI.
func TestCheckoutRefusesABadRefOrRepo(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	_, err := f.b.Checkout(f.ctx(), "http://example.com/r.git", "main")
	require.Error(t, err)
	_, err = f.b.Checkout(f.ctx(), f.repo.URL, "-x")
	require.Error(t, err)
	assert.NoDirExists(t, f.cache, "nothing made")
}
