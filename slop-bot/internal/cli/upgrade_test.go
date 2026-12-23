package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	servicekit "github.com/lowaa/go-service-kit"
	"github.com/lowaa/go-service-kit/servicekittest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/service/servicetest"
	"github.com/lowaa/slop-factory/slop-bot/internal/testexec"
	"github.com/lowaa/slop-factory/slop-bot/internal/upgrade/upgradetest"
	"github.com/lowaa/slop-factory/slop-bot/internal/version"
)

const (
	isActive  = "systemctl --user is-active slop-bot.service"
	stopUnit  = "systemctl --user stop slop-bot.service"
	startUnit = "systemctl --user start slop-bot.service"
)

// upgradeFixture is upgrade-build over a fixture repo, a binary standing in
// for slop-bot, and a fake systemd.
type upgradeFixture struct {
	h      *harness
	repo   *upgradetest.Repo
	target string
	runner *servicekittest.Runner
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
	u.runner.Answer(isActive, &servicekit.Result{Stdout: "active\n"})
	u.runner.Reset()
}

func (u *upgradeFixture) upgrade(t *testing.T, args ...string) int {
	t.Helper()
	return u.h.run(t, append([]string{"upgrade-build", "--repo", u.repo.URL}, args...)...)
}

func (u *upgradeFixture) prev() string { return u.target + ".prev" }

// assertRestarted checks the service was stopped, then started again.
func (u *upgradeFixture) assertRestarted(t *testing.T) {
	t.Helper()
	calls := u.runner.Calls()
	stop, start := slices.Index(calls, stopUnit), slices.Index(calls, startUnit)
	require.NotEqual(t, -1, stop, calls)
	assert.Greater(t, start, stop, calls)
}

// rollback is the rollback the last upgrade printed, as one shell command.
func rollback(t *testing.T, out string) string {
	t.Helper()
	_, after, ok := strings.Cut(out, "to roll back")
	require.True(t, ok, out)
	var cmd []string
	for _, line := range strings.Split(after, "\n")[1:] {
		if !strings.HasPrefix(line, "  ") {
			break
		}
		cmd = append(cmd, strings.TrimPrefix(line, "  "))
	}
	require.NotEmpty(t, cmd, out)
	return strings.Join(cmd, "\n")
}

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
	assert.True(t, strings.HasPrefix(rollback(t, out), "mv -f "+u.prev()+" "+u.target+" &&"), out)
	assert.NotContains(t, rollback(t, out), "service start", "there is no service to start")
	assert.Contains(t, out, "stop any slop-bot daemon using these databases before rolling back")
	assert.NotContains(t, u.runner.Calls(), stopUnit)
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
	assert.NotContains(t, u.runner.Calls(), stopUnit)
	assert.NoDirExists(t, filepath.Join(h.home, ".cache", "slop-bot", "src"))
}

// The dry run names each database it would copy, and copies none.
func TestUpgradeBuildDryRunReportsTheSnapshots(t *testing.T) {
	t.Parallel()
	f := newRollbackFixture(t)
	require.Equal(t, 0, f.u.upgrade(t, "--dry-run"), f.u.h.err.String())
	out := f.u.h.out.String()
	assert.Contains(t, out, "db:      "+f.state.path+", copied to "+f.state.path+".prev before the binary is replaced")
	assert.Contains(t, out, "db:      "+f.tickets.path+", copied to "+f.tickets.path+".prev")
	assert.NoFileExists(t, f.state.path+".prev")
	assert.NoFileExists(t, f.tickets.path+".prev")
}

// A service that won't stop is left as it was, binary and all.
func TestUpgradeBuildLeavesAServiceThatWontStop(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	u := newUpgradeFixture(t, h)
	u.installed(t)
	u.runner.Answer(stopUnit, &servicekit.Result{ExitCode: 1, Stderr: "stop failed"})

	assert.Equal(t, exitFailed, u.upgrade(t, "--now"))
	assert.Contains(t, h.err.String(), "stopping the service, so "+u.target+" is unchanged")
	assert.NotContains(t, u.runner.Calls(), startUnit)
	u.assertUntouched(t)
}

// Without a copy of the databases the binary isn't replaced, and the
// stopped service is started again on the old build.
func TestUpgradeBuildThatCannotCopyTheDatabasesStartsTheOldBuild(t *testing.T) {
	t.Parallel()
	f := newRollbackFixture(t)
	require.NoError(t, os.WriteFile(f.state.path, []byte("not a database, but long enough to have a header"), 0o600))
	f.u.installed(t)

	assert.Equal(t, exitFailed, f.u.upgrade(t, "--now"))
	assert.Contains(t, f.u.h.err.String(), "keeping a copy of the database to roll back to")
	assert.Contains(t, f.u.h.out.String(), "the service is running the old build again")
	f.u.assertRestarted(t)
	f.u.assertUntouched(t)
}

// An old build that won't start again either is reported with the cause
// of both.
func TestUpgradeBuildReportsAnOldBuildThatWontStartAgain(t *testing.T) {
	t.Parallel()
	f := newRollbackFixture(t)
	require.NoError(t, os.WriteFile(f.state.path, []byte("not a database, but long enough to have a header"), 0o600))
	f.u.installed(t)
	f.u.runner.Answer(startUnit, &servicekit.Result{ExitCode: 1, Stderr: "start failed"})

	assert.Equal(t, exitFailed, f.u.upgrade(t, "--now"))
	assert.Contains(t, f.u.h.err.String(), "keeping a copy of the database to roll back to")
	assert.Contains(t, f.u.h.err.String(), "starting the service again on the old build")
	f.u.assertUntouched(t)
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
	assert.NotContains(t, u.runner.Calls(), stopUnit)
}

func TestUpgradeBuildLeavesAStoppedServiceStopped(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	u := newUpgradeFixture(t, h)
	u.installed(t)
	u.runner.Answer(isActive, &servicekit.Result{ExitCode: 3, Stdout: "inactive\n"})
	require.Equal(t, 0, u.upgrade(t), h.err.String())
	u.assertUpgraded(t)
	assert.Contains(t, h.out.String(), "restart: no: the service isn't running (inactive)")
	assert.NotContains(t, u.runner.Calls(), stopUnit)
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
	assert.NotContains(t, u.runner.Calls(), stopUnit)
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
	u.assertRestarted(t)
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
	assert.NotContains(t, u.runner.Calls(), stopUnit)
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
	u.assertRestarted(t)
	out := h.out.String()
	assert.Contains(t, out, "restart: yes")
	assert.Contains(t, out, "daemon dev running")
	cmd := rollback(t, out)
	assert.True(t, strings.HasPrefix(cmd, u.prev()+" service stop &&\nmv -f "+u.prev()+" "+u.target+" &&"), cmd)
	assert.True(t, strings.HasSuffix(cmd, u.target+" service start"), cmd)
}

// A failed restart isn't rolled back by itself: it says so, and how.
func TestUpgradeBuildReportsAFailedRestart(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	u := newUpgradeFixture(t, h)
	u.installed(t)
	u.runner.Answer(startUnit, &servicekit.Result{ExitCode: 1, Stderr: "Job for slop-bot.service failed"})

	assert.Equal(t, exitFailed, u.upgrade(t, "--now"))
	assert.Contains(t, h.err.String(), "starting the service")
	assert.Contains(t, h.err.String(), "Job for slop-bot.service failed")
	assert.Contains(t, h.out.String(), "the start failed\nto roll back")
	assert.True(t, strings.HasPrefix(rollback(t, h.out.String()), u.prev()+" service stop &&\nmv -f "+u.prev()+" "+u.target))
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
	assert.True(t, strings.HasPrefix(rollback(t, h.out.String()), u.prev()+" service stop"))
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
	u.assertRestarted(t)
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
	u.assertRestarted(t)
}
