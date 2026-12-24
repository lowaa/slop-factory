package upgrade_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/doctor/doctortest"
	"github.com/lowaa/slop-factory/slop-bot/internal/execx"
	"github.com/lowaa/slop-factory/slop-bot/internal/upgrade"
)

// fakeGit answers `git --version` with what the test gives it.
type fakeGit struct {
	version string
	err     error
	calls   [][]string
}

func (g *fakeGit) Run(_ context.Context, _ string, args ...string) (string, error) {
	g.calls = append(g.calls, args)
	return g.version, g.err
}

// goAt is a runner whose PATH finds go at path, or no go when path is "".
type goAt struct {
	*doctortest.Commands
	path string
}

func (g goAt) LookPath(string) (string, error) {
	if g.path == "" {
		return "", exec.ErrNotFound
	}
	return g.path, nil
}

// Run refuses any go but the one LookPath found: the fake it wraps matches
// commands by base name.
func (g goAt) Run(ctx context.Context, c *execx.Command) (*execx.Result, error) {
	if c.Path != g.path {
		return nil, fmt.Errorf("ran %s, not %s", c.Path, g.path)
	}
	return g.Commands.Run(ctx, c)
}

const fakeGo = "/opt/go/bin/go"

// goAnswering is a runner whose go answers `env GOVERSION` with res.
func goAnswering(res *execx.Result) goAt {
	r := doctortest.NewCommands()
	r.Answer("go -C / env GOVERSION", res)
	return goAt{Commands: r, path: fakeGo}
}

func newBuilder(t *testing.T, git upgrade.Git, runner execx.Runner) *upgrade.Builder {
	t.Helper()
	b, err := upgrade.New(&upgrade.Options{Git: git, Runner: runner, Dir: t.TempDir(), Layout: upgrade.SlopBot(),
		Logger: slog.New(slog.DiscardHandler)})
	require.NoError(t, err)
	return b
}

func TestPreflightReportsTheTools(t *testing.T) {
	t.Parallel()
	tools, err := newBuilder(t, &fakeGit{version: "git version 2.55.0\n"},
		goAnswering(&execx.Result{Stdout: "go1.27.4\n"})).Preflight(context.Background())
	require.NoError(t, err)
	assert.Equal(t, fakeGo, tools.Go)
	assert.Equal(t, "2.55.0", tools.GitVersion)
	assert.Equal(t, "1.27.4", tools.GoVersion)
}

func TestPreflightRefusesMissingOrOldTools(t *testing.T) {
	t.Parallel()
	goOK := goAnswering(&execx.Result{Stdout: "go1.27.4\n"})
	goFails := goAnswering(&execx.Result{ExitCode: 1, Stderr: "go: broken"})
	for _, tc := range []struct {
		name   string
		git    *fakeGit
		runner execx.Runner
		want   string
	}{
		{"git missing", &fakeGit{err: errors.New("git binary not found")}, goOK, "git binary not found"},
		{"git too old", &fakeGit{version: "git version 2.35.1\n"}, goOK, "git 2.35.1 is too old"},
		{"git unreadable", &fakeGit{version: "who knows\n"}, goOK, `can't read git's version from "who knows"`},
		{"go missing", &fakeGit{version: "git version 2.55.0\n"}, goAt{Commands: doctortest.NewCommands()}, "go isn't on PATH"},
		{"go relative", &fakeGit{version: "git version 2.55.0\n"}, goAt{Commands: doctortest.NewCommands(), path: "bin/go"},
			"not an absolute path"},
		{"go failing", &fakeGit{version: "git version 2.55.0\n"}, goFails, "go: broken"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := newBuilder(t, tc.git, tc.runner).Preflight(context.Background())
			assert.ErrorContains(t, err, tc.want)
		})
	}
}

func TestNewNeedsItsDependencies(t *testing.T) {
	t.Parallel()
	_, err := upgrade.New(&upgrade.Options{Dir: "relative"})
	assert.Error(t, err)
	_, err = upgrade.New(nil)
	assert.Error(t, err)
}

func TestCheckRef(t *testing.T) {
	t.Parallel()
	for _, ok := range []string{"main", "v1.2.3", "feature/x", "0123456789abcdef0123456789abcdef01234567"} {
		assert.NoError(t, upgrade.CheckRef(ok), ok)
	}
	for _, bad := range []string{"", "-main", "--upload-pack=x", "+main", "main:refs/heads/x", "a b", "x*", "x\n", "x^{}"} {
		assert.Error(t, upgrade.CheckRef(bad), bad)
	}
}

func TestCheckRepo(t *testing.T) {
	t.Parallel()
	for _, ok := range []string{
		upgrade.DefaultRepo, "ssh://git@github.com/lowaa/slop-factory.git",
		"git@github.com:lowaa/slop-factory.git", "file:///srv/mirror.git", "https://user@example.com/r.git",
	} {
		assert.NoError(t, upgrade.CheckRepo(ok), ok)
	}
	for _, bad := range []string{
		"", "-uhack", "http://example.com/r.git", "git://example.com/r.git", "ext::sh -c touch% /tmp/x",
		"/srv/mirror.git", "https://user:token@example.com/r.git", "https://example.com/r\n.git",
	} {
		assert.Error(t, upgrade.CheckRepo(bad), bad)
	}
}

// The password isn't echoed back in any refusal.
func TestCheckRepoDoesNotPrintAPassword(t *testing.T) {
	t.Parallel()
	for _, repo := range []string{
		"https://user:hunter2@example.com/r.git", "http://user:hunter2@example.com/r.git",
		"-https://user:hunter2@example.com", "https://user:hunter2@example.com/%zz", "https://user:hunter2@exa\nmple.com",
	} {
		err := upgrade.CheckRepo(repo)
		require.Error(t, err, repo)
		assert.NotContains(t, err.Error(), "hunter2", repo)
	}
}

func TestGitEnvHoldsGitToTheAllowedProtocols(t *testing.T) {
	t.Parallel()
	got := upgrade.GitEnv([]string{"HOME=/h", "GIT_ALLOW_PROTOCOL=ext:git"})
	assert.Equal(t, []string{"HOME=/h", "GIT_ALLOW_PROTOCOL=https:ssh:file"}, got)
}
