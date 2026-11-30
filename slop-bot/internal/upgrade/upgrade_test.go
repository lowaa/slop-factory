package upgrade_test

import (
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/execx"
	"github.com/lowaa/slop-factory/slop-bot/internal/testexec"
	"github.com/lowaa/slop-factory/slop-bot/internal/upgrade"
	"github.com/lowaa/slop-factory/slop-bot/internal/upgrade/upgradetest"
)

// fixture is a Builder over a fixture repo, with a binary to replace.
type fixture struct {
	t      *testing.T
	repo   *upgradetest.Repo
	b      *upgrade.Builder
	cache  string
	target string
}

const oldBinary = "#!/bin/sh\necho old\n"

func newFixture(t *testing.T) *fixture {
	t.Helper()
	// Resolved, as the paths upgrade reports are: on macOS the temp dir is
	// under /var, a symlink to /private/var.
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	f := &fixture{t: t, repo: upgradetest.New(t), cache: filepath.Join(root, "cache", "slop-bot"),
		target: filepath.Join(root, "bin", "app")}
	require.NoError(t, os.MkdirAll(filepath.Dir(f.target), 0o755))
	testexec.WriteScript(t, f.target, oldBinary)
	o := &upgrade.Options{Runner: execx.Exec{}, Dir: f.cache, UID: os.Getuid(), Logger: slog.New(slog.DiscardHandler)}
	upgradetest.Options(t)(o)
	f.b, err = upgrade.New(o)
	require.NoError(t, err)
	return f
}

func (f *fixture) ctx() context.Context { return context.Background() }

// upgrade runs the whole of one upgrade, as the CLI does, up to the step
// that fails.
func (f *fixture) upgrade(ref string) (*upgrade.Checkout, *upgrade.Replaced, error) {
	f.t.Helper()
	_, err := f.b.Preflight(f.ctx())
	require.NoError(f.t, err)
	stage, err := upgrade.NewStage(f.target, f.b.BinaryName())
	require.NoError(f.t, err)
	defer func() { assert.NoError(f.t, stage.Close()) }()
	co, err := f.b.Checkout(f.ctx(), f.repo.URL, ref)
	if err != nil {
		return nil, nil, err
	}
	if _, err := f.b.Build(f.ctx(), co, stage); err != nil {
		return co, nil, err
	}
	rep, err := stage.Install()
	return co, rep, err
}

// output is what the binary at path prints for args.
func output(t *testing.T, path string, args ...string) string {
	t.Helper()
	out, err := exec.Command(path, args...).Output() // #nosec G204 -- the test's own binary
	require.NoError(t, err)
	return strings.TrimSpace(string(out))
}

// besides lists what is in dir other than names: a stage left behind.
func besides(t *testing.T, dir string, names ...string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	var rest []string
	for _, e := range entries {
		if !strings.Contains(strings.Join(names, "\x00")+"\x00", e.Name()+"\x00") {
			rest = append(rest, e.Name())
		}
	}
	return rest
}

func TestUpgradeBuildsTheRefAndKeepsTheOldBinary(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	co, rep, err := f.upgrade("main")
	require.NoError(t, err)

	assert.Equal(t, upgradetest.Tag, co.Version, "stamped with describe, which finds the fetched tag")
	assert.Equal(t, upgradetest.Tag, output(t, f.target, "version"))
	assert.Equal(t, "two", output(t, f.target), "built against the workspace's own lib and libs/two")
	assert.Equal(t, f.target+".prev", rep.Prev)
	assert.Equal(t, "old", output(t, rep.Prev))
	assert.Empty(t, besides(t, filepath.Dir(f.target), "app", "app.prev"), "no stage is left behind")

	info, err := os.Stat(f.target)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), info.Mode().Perm(), "the old binary's mode")
}

// Only what the build needs is checked out, the set read from the
// checkout's own go.mod files: other/, in go.work but needed by nothing,
// isn't, and the build still works.
func TestTheCheckoutIsSparseAndBlobless(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	co, _, err := f.upgrade("main")
	require.NoError(t, err)

	assert.Equal(t, []string{"app", "lib", "libs/two"}, co.Modules)
	src := f.b.Source()
	assert.DirExists(t, filepath.Join(src, "libs", "two"))
	assert.NoDirExists(t, filepath.Join(src, "other"))
	assert.FileExists(t, filepath.Join(src, "go.work"), "cone mode keeps the root's files")
	work, err := os.ReadFile(filepath.Join(src, upgrade.WorkFile)) // #nosec G304 -- the test's checkout
	require.NoError(t, err)
	assert.NotContains(t, string(work), "./other")
	assert.Contains(t, string(work), "./libs/two")
	assert.Equal(t, "true", gitOut(t, src, "config", "remote.origin.promisor"), "a partial clone")
	assert.Empty(t, gitOut(t, src, "status", "--porcelain", "--untracked-files=no"))

	info, err := os.Stat(f.cache)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), info.Mode().Perm())
}

// A later run fetches into the same checkout, and the binary it replaces
// becomes the new .prev.
func TestASecondUpgradeFetchesIntoTheSameCheckout(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	_, _, err := f.upgrade("main")
	require.NoError(t, err)

	commit := f.repo.Commit("two", map[string]string{"libs/two/two.go": "package two\n\nconst Y = \"three\"\n"})
	f.repo.Push()
	co, rep, err := f.upgrade("main")
	require.NoError(t, err)

	assert.Equal(t, commit, co.Commit)
	assert.Equal(t, upgradetest.Tag+"-1-g"+commit[:7], co.Version)
	assert.Equal(t, co.Version, output(t, f.target, "version"))
	assert.Equal(t, "three", output(t, f.target))
	assert.Equal(t, upgradetest.Tag, output(t, rep.Prev, "version"))

	// A tag made since the clone reaches describe, on a commit of its own.
	f.repo.Commit("three", map[string]string{"README.md": "tagged\n"})
	f.repo.Tag("release@2")
	f.repo.Push()
	f.repo.Commit("four", map[string]string{"README.md": "after\n"})
	f.repo.Push()
	co, _, err = f.upgrade("main")
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(co.Version, "release@2-1-g"), co.Version)
}

func TestUpgradeBuildsABranchTagOrCommit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	first := f.repo.Commit("on a branch", map[string]string{"libs/two/two.go": "package two\n\nconst Y = \"branch\"\n"})
	f.repo.Branch("feature")
	f.repo.Push()

	_, _, err := f.upgrade("feature")
	require.NoError(t, err)
	assert.Equal(t, "branch", output(t, f.target))
	_, _, err = f.upgrade(upgradetest.Tag)
	require.NoError(t, err)
	assert.Equal(t, "two", output(t, f.target))
	co, _, err := f.upgrade(first)
	require.NoError(t, err)
	assert.Equal(t, first, co.Commit)
	assert.Equal(t, "branch", output(t, f.target))
}

// The checkout follows the repo it is given: its later blob fetches, and
// its tags, which describe reads.
func TestAnotherRepoRepointsTheCheckout(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	_, _, err := f.upgrade("main")
	require.NoError(t, err)

	other := upgradetest.New(t)
	other.Commit("elsewhere", map[string]string{"libs/two/two.go": "package two\n\nconst Y = \"elsewhere\"\n"})
	// Its tag of the same name is on another commit than the first repo's.
	other.Retag(upgradetest.Tag)
	other.Push()
	f.repo = other
	co, _, err := f.upgrade("main")
	require.NoError(t, err)
	assert.Equal(t, "elsewhere", output(t, f.target))
	assert.Equal(t, other.URL, gitOut(t, f.b.Source(), "remote", "get-url", "origin"))
	// Its own tag of the same name, not the first repo's.
	assert.Equal(t, upgradetest.Tag, co.Version)
}

func TestAFailedBuildLeavesTheBinaryAsItWas(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.repo.Commit("broken", map[string]string{"app/cmd/app/main.go": "package main\n\nfunc main() {\n"})
	f.repo.Push()

	_, _, err := f.upgrade("main")
	require.ErrorContains(t, err, "the build failed, so "+f.target+" is unchanged")
	assertUntouched(t, f)
}

// A binary that builds but doesn't answer as the version it was stamped
// with (the source doesn't stamp where Layout says) never replaces the old.
func TestABinaryThatDoesNotAnswerItsVersionLeavesTheBinaryAsItWas(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.repo.Commit("unstamped", map[string]string{
		"app/cmd/app/main.go": strings.Replace(upgradetest.Main, "var value", "var other", 1) + "\nvar value = \"\"\n" +
			"func init() { value = \"liar\" }\n",
	})
	f.repo.Push()

	_, _, err := f.upgrade("main")
	require.ErrorContains(t, err, `answering "liar", not "dev-1-g`)
	require.ErrorContains(t, err, f.target+" is unchanged")
	assertUntouched(t, f)
}

// A source that needs a newer Go than there is (none to download, here) is
// refused before the build, and says what it needs.
func TestASourceNeedingANewerGoLeavesTheBinaryAsItWas(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.repo.Commit("newer go", map[string]string{"go.work": "go 1.99\n\nuse (\n\t./app\n\t./lib\n\t./libs/two\n)\n"})
	f.repo.Push()

	_, _, err := f.upgrade("main")
	require.ErrorIs(t, err, upgrade.ErrGoTooOld)
	assert.ErrorContains(t, err, "needs go 1.99 or later")
	assertUntouched(t, f)
}

func TestAnUnknownRefIsAFetchError(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	_, _, err := f.upgrade("no-such-branch")
	require.ErrorContains(t, err, "fetching no-such-branch from "+f.repo.URL)
	assertUntouched(t, f)
}

func assertUntouched(t *testing.T, f *fixture) {
	t.Helper()
	assert.Equal(t, "old", output(t, f.target))
	assert.NoFileExists(t, f.target+".prev")
	assert.Empty(t, besides(t, filepath.Dir(f.target), "app"), "the stage is removed")
}

// A symlinked binary (a ~/bin link, Homebrew's) keeps its link: the file it
// points at is replaced, and the stage is made beside that.
func TestASymlinkedBinaryIsReplacedWhereItPoints(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	link := filepath.Join(t.TempDir(), "app")
	require.NoError(t, os.Symlink(f.target, link))
	stage, err := upgrade.NewStage(link, "app")
	require.NoError(t, err)
	defer func() { _ = stage.Close() }()
	real, err := filepath.EvalSymlinks(f.target)
	require.NoError(t, err)
	assert.Equal(t, real, stage.Target)

	_, err = f.b.Preflight(f.ctx())
	require.NoError(t, err)
	co, err := f.b.Checkout(f.ctx(), f.repo.URL, "main")
	require.NoError(t, err)
	_, err = f.b.Build(f.ctx(), co, stage)
	require.NoError(t, err)
	_, err = stage.Install()
	require.NoError(t, err)

	got, err := os.Readlink(link)
	require.NoError(t, err)
	assert.Equal(t, f.target, got, "still a link")
	assert.Equal(t, upgradetest.Tag, output(t, link, "version"))
}

func TestNewStageRefusesWhatItCannotReplace(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	plain := filepath.Join(dir, "plain")
	require.NoError(t, os.WriteFile(plain, []byte("x"), 0o600))
	for name, path := range map[string]string{
		"missing":        filepath.Join(dir, "missing"),
		"not executable": plain,
		"a directory":    dir,
	} {
		_, err := upgrade.NewStage(path, "app")
		assert.Error(t, err, name)
	}
	assert.Equal(t, []string{"plain"}, besides(t, dir), "no stage made")
}

func TestOneUpgradeAtATime(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	held, err := f.b.Lock()
	require.NoError(t, err)
	_, err = f.b.Lock()
	require.ErrorIs(t, err, upgrade.ErrLocked)
	require.NoError(t, held.Close())
	again, err := f.b.Lock()
	require.NoError(t, err)
	require.NoError(t, again.Close())
}

// Anyone who can write to the cache dir could change the source between
// the fetch and the build.
func TestACacheDirOthersCanWriteToIsRefused(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	require.NoError(t, os.MkdirAll(f.cache, 0o700))
	require.NoError(t, os.Chmod(f.cache, 0o777)) // #nosec G302 -- the insecure mode is what the test checks
	_, err := f.b.Checkout(f.ctx(), f.repo.URL, "main")
	require.ErrorContains(t, err, "writable by others")
	_, err = f.b.Lock()
	require.ErrorContains(t, err, "writable by others")
}

func TestACacheDirOwnedBySomeoneElseIsRefused(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	o := &upgrade.Options{Runner: execx.Exec{}, Dir: f.cache, UID: os.Getuid() + 1, Logger: slog.New(slog.DiscardHandler)}
	upgradetest.Options(t)(o)
	b, err := upgrade.New(o)
	require.NoError(t, err)
	_, err = b.Checkout(f.ctx(), f.repo.URL, "main")
	require.ErrorContains(t, err, "isn't owned by you")
}

// What isn't the commit's never reaches the build: an edit to a tracked
// file is undone, and an untracked file removed.
func TestTheBuildIsOfTheCommitAlone(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	_, _, err := f.upgrade("main")
	require.NoError(t, err)
	src := f.b.Source()
	require.NoError(t, os.WriteFile(filepath.Join(src, "libs", "two", "two.go"),
		[]byte("package two\n\nconst Y = \"edited\"\n"), 0o600))
	// A second definition of Y: built in, it breaks the build.
	require.NoError(t, os.WriteFile(filepath.Join(src, "libs", "two", "stray.go"),
		[]byte("package two\n\nconst Y = \"stray\"\n"), 0o600))

	co, _, err := f.upgrade("main")
	require.NoError(t, err)
	assert.Equal(t, upgradetest.Tag, co.Version, "not dirty")
	assert.Equal(t, "two", output(t, f.target))
	assert.NoFileExists(t, filepath.Join(src, "libs", "two", "stray.go"))
}

// A cache dir reached through a symlinked parent (macOS's /var is
// /private/var, so every temp dir is) still builds: go resolves the
// directory it builds in, so the workspace file must name it resolved too.
func TestACacheDirUnderASymlinkedParentBuilds(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	link := filepath.Join(t.TempDir(), "linked-cache")
	require.NoError(t, os.Symlink(filepath.Dir(filepath.Dir(f.cache)), link))
	o := &upgrade.Options{Runner: execx.Exec{}, Dir: filepath.Join(link, "cache", "slop-bot"), UID: os.Getuid(),
		Logger: slog.New(slog.DiscardHandler)}
	upgradetest.Options(t)(o)
	var err error
	f.b, err = upgrade.New(o)
	require.NoError(t, err)

	_, _, err = f.upgrade("main")
	require.NoError(t, err)
	assert.Equal(t, upgradetest.Tag, output(t, f.target, "version"))
}

// A checkout dir without a .git (a clone that was cut short before
// slop-bot renamed its clones into place) is cloned again.
func TestADirectoryThatIsNotACheckoutIsClonedAgain(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	require.NoError(t, os.MkdirAll(filepath.Join(f.b.Source(), "junk"), 0o700))
	_, _, err := f.upgrade("main")
	require.NoError(t, err)
	assert.NoDirExists(t, filepath.Join(f.b.Source(), "junk"))
}

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := upgradetest.Git(t).Run(context.Background(), dir, args...)
	require.NoError(t, err)
	return strings.TrimSpace(out)
}
