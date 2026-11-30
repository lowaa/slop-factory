package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/execx"
	"github.com/lowaa/slop-factory/slop-bot/internal/service/servicetest"
	"github.com/lowaa/slop-factory/slop-bot/internal/testexec"
	"github.com/lowaa/slop-factory/slop-bot/internal/upgrade/upgradetest"
	"github.com/lowaa/slop-factory/slop-bot/internal/version"
)

const (
	isActive    = "systemctl --user is-active slop-bot.service"
	restartUnit = "systemctl --user restart slop-bot.service"
)

// upgradeFixture is upgrade-build over a fixture repo, a binary standing in
// for slop-bot, and a fake systemd.
type upgradeFixture struct {
	h      *harness
	repo   *upgradetest.Repo
	target string
	runner *servicetest.Runner
}

func newUpgradeFixture(t *testing.T, h *harness) *upgradeFixture {
	t.Helper()
	// Resolved, as the paths upgrade-build reports are: on macOS the temp
	// dir is under /var, a symlink to /private/var.
	home, err := filepath.EvalSymlinks(h.home)
	require.NoError(t, err)
	u := &upgradeFixture{h: h, repo: upgradetest.New(t), target: filepath.Join(home, "bin", "slop-bot"),
		runner: servicetest.NewHealthyRunner("linux", os.Getuid())}
	require.NoError(t, os.MkdirAll(filepath.Dir(u.target), 0o700))
	testexec.WriteScript(t, u.target, "#!/bin/sh\necho old\n")
	h.deps.ServiceRunner = u.runner
	h.deps.FindBinary = func() (string, error) { return u.target, nil }
	h.deps.upgradeOptions = upgradetest.Options(t)
	return u
}

// installed installs the fake service running the target.
func (u *upgradeFixture) installed(t *testing.T) {
	t.Helper()
	require.Equal(t, 0, u.h.run(t, "service", "install", "--binary", u.target), u.h.err.String())
	u.runner.Answer(isActive, &execx.Result{Stdout: "active\n"})
	u.runner.Reset()
}

func (u *upgradeFixture) upgrade(t *testing.T, args ...string) int {
	t.Helper()
	return u.h.run(t, append([]string{"upgrade-build", "--repo", u.repo.URL}, args...)...)
}

func (u *upgradeFixture) prev() string { return u.target + ".prev" }

func runs(t *testing.T, path string, args ...string) string {
	t.Helper()
	out, err := exec.Command(path, args...).Output() // #nosec G204 -- the test's own binary
	require.NoError(t, err)
	return strings.TrimSpace(string(out))
}

func (u *upgradeFixture) assertUpgraded(t *testing.T) {
	t.Helper()
	assert.Equal(t, upgradetest.Tag, runs(t, u.target, "version"))
	assert.Equal(t, "old", runs(t, u.prev()))
}

func (u *upgradeFixture) assertUntouched(t *testing.T) {
	t.Helper()
	assert.Equal(t, "old", runs(t, u.target))
	assert.NoFileExists(t, u.prev())
}

func TestUpgradeBuildIsTheUsers(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	u := newUpgradeFixture(t, h)
	h.deps.Token = "agent-token"
	assert.Equal(t, exitNoPerm, u.upgrade(t))
	assert.Contains(t, h.err.String(), "upgrade-build is the user's command")
	u.assertUntouched(t)
	assert.Empty(t, u.runner.Calls())
}

func TestUpgradeBuildRefusesABadRefOrRepo(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	u := newUpgradeFixture(t, h)
	assert.Equal(t, exitUsage, u.upgrade(t, "--ref", "--upload-pack=touch /tmp/x"))
	assert.Equal(t, exitUsage, h.run(t, "upgrade-build", "--repo", "http://example.com/r.git"))
	u.assertUntouched(t)
}

// With no service, only the binary is replaced, and the output says how to
// put the old one back.
func TestUpgradeBuildWithoutAServiceReplacesTheBinary(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	u := newUpgradeFixture(t, h)
	require.Equal(t, 0, u.upgrade(t), h.err.String())
	u.assertUpgraded(t)
	out := h.out.String()
	assert.Contains(t, out, "restart: no: the service isn't installed")
	assert.Contains(t, out, "the old binary is "+u.prev())
	assert.Contains(t, out, "to roll back: mv -f "+u.prev()+" "+u.target)
	assert.NotContains(t, u.runner.Calls(), restartUnit)
}

func TestUpgradeBuildDryRunChangesNothing(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	u := newUpgradeFixture(t, h)
	u.installed(t)
	require.Equal(t, 0, u.upgrade(t, "--dry-run", "--now"), h.err.String())
	u.assertUntouched(t)
	out := h.out.String()
	assert.Contains(t, out, "binary:  "+u.target)
	assert.Contains(t, out, "restart: yes")
	assert.NotContains(t, out, "fetching")
	assert.NotContains(t, u.runner.Calls(), restartUnit)
	assert.NoDirExists(t, filepath.Join(h.home, ".cache", "slop-bot", "src"))
}

// The default binary is the one the installed service runs, whatever this
// executable is.
func TestUpgradeBuildReplacesTheServicesBinary(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	u := newUpgradeFixture(t, h)
	u.installed(t)
	h.deps.FindBinary = func() (string, error) { return "/nowhere/slop-bot", nil }
	require.Equal(t, 0, u.upgrade(t, "--no-restart"), h.err.String())
	u.assertUpgraded(t)
	assert.Contains(t, h.out.String(), "restart: no: --no-restart")
	assert.Contains(t, h.out.String(), "slop-bot service restart")
	assert.NotContains(t, u.runner.Calls(), restartUnit)
}

func TestUpgradeBuildLeavesAStoppedServiceStopped(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	u := newUpgradeFixture(t, h)
	u.installed(t)
	u.runner.Answer(isActive, &execx.Result{ExitCode: 3, Stdout: "inactive\n"})
	require.Equal(t, 0, u.upgrade(t), h.err.String())
	u.assertUpgraded(t)
	assert.Contains(t, h.out.String(), "restart: no: the service isn't running (inactive)")
	assert.NotContains(t, u.runner.Calls(), restartUnit)
}

func TestUpgradeBuildRefusesABinaryItCannotReplace(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	u := newUpgradeFixture(t, h)
	plain := filepath.Join(h.home, "plain")
	require.NoError(t, os.WriteFile(plain, []byte("x"), 0o600))
	assert.Equal(t, exitFailed, u.upgrade(t, "--binary", plain))
	assert.Contains(t, h.err.String(), "isn't an executable file")
	assert.NoDirExists(t, filepath.Join(h.home, ".cache", "slop-bot", "src"), "refused before fetching")
}

// A second upgrade-build while one runs is refused rather than sharing the
// checkout.
func TestUpgradeBuildRunsOneAtATime(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	u := newUpgradeFixture(t, h)
	p, err := (&app{deps: h.deps}).paths()
	require.NoError(t, err)
	b, err := (&app{deps: h.deps}).newUpgrader(p)
	require.NoError(t, err)
	held, err := b.Lock()
	require.NoError(t, err)
	t.Cleanup(func() { _ = held.Close() })

	assert.Equal(t, exitFailed, u.upgrade(t))
	assert.Contains(t, h.err.String(), "another upgrade-build is running")
	u.assertUntouched(t)
}

// A hard link to the service's binary is a different path: replacing it
// leaves the service's on the old build, so restarting would be pointless.
func TestUpgradeBuildOfAHardLinkLeavesTheService(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	u := newUpgradeFixture(t, h)
	u.installed(t)
	link := filepath.Join(h.home, "linked-slop-bot")
	require.NoError(t, os.Link(u.target, link))
	require.Equal(t, 0, u.upgrade(t, "--binary", link), h.err.String())
	assert.Contains(t, h.out.String(), "restart: no: the service runs "+u.target+", not this binary")
	assert.NotContains(t, u.runner.Calls(), restartUnit)
	assert.Equal(t, "old", runs(t, u.target))
}

// A symlink to the service's binary is the same path: it is replaced, and
// the service restarted onto it.
func TestUpgradeBuildThroughASymlinkRestartsTheService(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	u := newUpgradeFixture(t, h)
	startDaemon(t, h)
	u.installed(t)
	link := filepath.Join(h.home, "symlinked-slop-bot")
	require.NoError(t, os.Symlink(u.target, link))
	require.Equal(t, 0, u.upgrade(t, "--binary", link), h.err.String())
	u.assertUpgraded(t)
	assert.Contains(t, u.runner.Calls(), restartUnit)
}

// A binary the service doesn't run is replaced, and the service left be.
func TestUpgradeBuildOfAnotherBinaryLeavesTheService(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	u := newUpgradeFixture(t, h)
	u.installed(t)
	other := filepath.Join(h.home, "other-slop-bot")
	testexec.WriteScript(t, other, "#!/bin/sh\necho other\n")
	require.Equal(t, 0, u.upgrade(t, "--binary", other), h.err.String())
	assert.Equal(t, upgradetest.Tag, runs(t, other, "version"))
	assert.Contains(t, h.out.String(), "restart: no: the service runs "+u.target+", not this binary")
	assert.NotContains(t, u.runner.Calls(), restartUnit)
	u.assertUntouched(t)
}

// The whole of it: the service is restarted onto the new binary, and the
// command returns once the daemon answers as the new build.
func TestUpgradeBuildRestartsTheServiceOntoTheNewBuild(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	u := newUpgradeFixture(t, h)
	startDaemon(t, h)
	u.installed(t)
	require.Equal(t, upgradetest.Tag, version.String(), "the test daemon answers as the fixture's first build")

	require.Equal(t, 0, u.upgrade(t), h.err.String())
	u.assertUpgraded(t)
	assert.Contains(t, u.runner.Calls(), restartUnit)
	out := h.out.String()
	assert.Contains(t, out, "restart: yes")
	assert.Contains(t, out, "daemon dev running")
	assert.Contains(t, out, "to roll back: mv -f "+u.prev()+" "+u.target+" && slop-bot service restart")
}

// A failed restart isn't rolled back by itself: it says so, and how.
func TestUpgradeBuildReportsAFailedRestart(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	u := newUpgradeFixture(t, h)
	u.installed(t)
	u.runner.Answer(restartUnit, &execx.Result{ExitCode: 1, Stderr: "Job for slop-bot.service failed"})

	assert.Equal(t, exitFailed, u.upgrade(t, "--now"))
	assert.Contains(t, h.err.String(), "restarting the service")
	assert.Contains(t, h.err.String(), "Job for slop-bot.service failed")
	assert.Contains(t, h.out.String(), "the restart failed; to roll back: mv -f "+u.prev()+" "+u.target)
	u.assertUpgraded(t)
}

// A daemon that doesn't come back as the new build is reported, with the
// rollback, once the wait is up.
func TestUpgradeBuildReportsADaemonThatDoesNotComeBack(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	u := newUpgradeFixture(t, h)
	u.installed(t)
	h.deps.healthWait = time.Nanosecond

	assert.Equal(t, exitUnavailable, u.upgrade(t, "--now"))
	assert.Contains(t, h.err.String(), "can't reach the slop-bot daemon")
	assert.Contains(t, h.out.String(), "the daemon didn't come back as dev")
	assert.Contains(t, h.out.String(), "to roll back: mv -f "+u.prev())
	u.assertUpgraded(t)
}

// Without the daemon to ask, it can't know what a restart would
// interrupt, so it asks for --now before changing anything.
func TestUpgradeBuildWithoutADaemonToAskNeedsNow(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	u := newUpgradeFixture(t, h)
	u.installed(t)
	assert.Equal(t, exitUnavailable, u.upgrade(t))
	assert.Contains(t, h.err.String(), "can't tell whether agents are in a turn")
	assert.Contains(t, h.err.String(), "--now")
	u.assertUntouched(t)
}

// An old daemon still answering after the restart is not the new build:
// it is waited out, and reported once the wait is up.
func TestUpgradeBuildWaitsForTheNewBuildNotTheOld(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	u := newUpgradeFixture(t, h)
	startDaemon(t, h)
	u.installed(t)
	commit := u.repo.Commit("newer", map[string]string{"README.md": "newer\n"})
	u.repo.Push()
	h.deps.healthWait = time.Nanosecond

	assert.Equal(t, exitFailed, u.upgrade(t))
	assert.Contains(t, h.err.String(), "the daemon answers as dev, not dev-1-g"+commit[:7])
	assert.Contains(t, u.runner.Calls(), restartUnit)
}

// A restart would interrupt an agent in its turn: refused, unless --now,
// before anything is built.
func TestUpgradeBuildWaitsForAgentsInATurn(t *testing.T) {
	t.Parallel()
	e := newE2E(t)
	u := newUpgradeFixture(t, e.h)
	u.installed(t)
	_, agent := e.working("busy")

	assert.Equal(t, exitFailed, u.upgrade(t))
	assert.Contains(t, e.h.err.String(), "a restart would interrupt agent "+agent)
	assert.Contains(t, e.h.err.String(), "--now")
	u.assertUntouched(t)

	require.Equal(t, 0, u.upgrade(t, "--now"), e.h.err.String())
	assert.Contains(t, e.h.out.String(), "--now: interrupting agent "+agent)
	u.assertUpgraded(t)
	assert.Contains(t, u.runner.Calls(), restartUnit)
}
