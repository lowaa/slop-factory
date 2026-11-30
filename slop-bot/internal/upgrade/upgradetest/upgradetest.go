// Package upgradetest is a repo for upgrade-build to fetch and build in
// tests: a bare git repo, served over file://, holding a tiny Go workspace
// laid out as slop-factory is. It needs git and go, and no network.
package upgradetest

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/gitx"
	"github.com/lowaa/slop-factory/slop-bot/internal/gitx/gitxtest"
	"github.com/lowaa/slop-factory/slop-bot/internal/upgrade"
)

// Tag is the annotated tag on the first commit: describe gives it there,
// and tag-N-g<sha> after. "dev" is what an unstamped slop-bot calls
// itself, so a test daemon answers as the first commit's build.
const Tag = "dev"

// Main is the app's main package at the first commit: it answers `version`
// with the stamped value, and is otherwise a program that uses the
// workspace's other modules.
const Main = `package main

import (
	"fmt"
	"os"

	"example.com/fx/lib"
)

var value = "unstamped"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "version" {
		fmt.Println(value)
		return
	}
	fmt.Println(lib.X)
}
`

// Repo is the fixture. The app (app/) requires lib/, which requires
// libs/two/; other/ is in go.work but needed by nothing, so a build that
// only works with it checked out fails. The app also requires a module
// whose path looks like the repo's but isn't in the workspace (its go.mod
// replaces it with a directory of its own), so it isn't one to check out.
type Repo struct {
	t    testing.TB
	git  *gitx.Git
	work string
	// URL is the bare repo, as file://.
	URL string
}

// New makes the repo with its first commit, tagged Tag.
func New(t testing.TB) *Repo {
	t.Helper()
	root := t.TempDir()
	r := &Repo{t: t, git: gitxtest.New(t), work: filepath.Join(root, "work")}
	require.NoError(t, os.MkdirAll(r.work, 0o700))
	r.run(r.work, "init", "--quiet", "--initial-branch=main")
	r.Commit("one", map[string]string{
		"go.work": "go 1.22\n\nuse (\n\t./app\n\t./lib\n\t./libs/two\n\t./other\n)\n",
		"app/go.mod": "module example.com/fx/app\n\ngo 1.22\n\nrequire (\n\texample.com/fx/lib v0.0.0\n" +
			"\texample.com/fx/vendored v0.0.0\n)\n\nreplace example.com/fx/vendored => ./vendored\n",
		"app/vendored/go.mod": "module example.com/fx/vendored\n\ngo 1.22\n",
		"app/vendored/v.go":   "package vendored\n",
		"app/cmd/app/main.go": Main,
		"lib/go.mod":          "module example.com/fx/lib\n\ngo 1.22\n\nrequire example.com/fx/libs/two v0.0.0\n",
		"lib/lib.go":          "package lib\n\nimport \"example.com/fx/libs/two\"\n\nconst X = two.Y\n",
		"libs/two/go.mod":     "module example.com/fx/libs/two\n\ngo 1.22\n",
		"libs/two/two.go":     "package two\n\nconst Y = \"two\"\n",
		"other/go.mod":        "module example.com/fx/other\n\ngo 1.22\n",
		"other/other.go":      "package other\n",
		"README.md":           "a fixture\n",
	})
	r.Tag(Tag)
	bare := filepath.Join(root, "bare.git")
	r.run(root, "clone", "--quiet", "--bare", r.work, bare)
	// What GitHub allows, so the checkout really is blobless.
	r.run(bare, "config", "uploadpack.allowFilter", "true")
	r.run(r.work, "remote", "add", "origin", bare)
	r.URL = "file://" + bare
	return r
}

// Commit writes files (path to content, "" deleting it) and commits them,
// and returns the commit.
func (r *Repo) Commit(msg string, files map[string]string) string {
	r.t.Helper()
	for name, content := range files {
		path := filepath.Join(r.work, filepath.FromSlash(name))
		require.NoError(r.t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(r.t, os.WriteFile(path, []byte(content), 0o600))
	}
	r.run(r.work, "add", "--all")
	r.run(r.work, "commit", "--quiet", "--message", msg)
	return strings.TrimSpace(r.run(r.work, "rev-parse", "HEAD"))
}

// Remove deletes a file and commits that.
func (r *Repo) Remove(name string) {
	r.t.Helper()
	r.run(r.work, "rm", "--quiet", "--", name)
	r.run(r.work, "commit", "--quiet", "--message", "remove "+name)
}

// Tag puts an annotated tag on the current commit; Push sends it.
func (r *Repo) Tag(name string) {
	r.t.Helper()
	r.run(r.work, "tag", "--annotate", "--message", name, name)
}

// Retag moves an annotated tag to the current commit; Push sends it.
func (r *Repo) Retag(name string) {
	r.t.Helper()
	r.run(r.work, "tag", "--force", "--annotate", "--message", name, name)
}

// Push pushes main and the tags to the bare repo, a moved tag included.
func (r *Repo) Push() {
	r.t.Helper()
	r.run(r.work, "push", "--quiet", "--force", "--tags", "origin", "main")
}

// Branch pushes the current commit as branch.
func (r *Repo) Branch(branch string) {
	r.t.Helper()
	r.run(r.work, "push", "--quiet", "origin", "HEAD:refs/heads/"+branch)
}

func (r *Repo) run(dir string, args ...string) string {
	r.t.Helper()
	out, err := r.git.Run(context.Background(), dir, args...)
	require.NoError(r.t, err)
	return out
}

// Layout is the fixture's app.
func Layout() *upgrade.Layout {
	return &upgrade.Layout{AppDir: "app", Main: "./cmd/app", Binary: "app", VersionVar: "main.value"}
}

// Git is a git with the test's own config, held to the protocols
// upgrade-build allows.
func Git(t testing.TB) *gitx.Git {
	t.Helper()
	g, err := gitx.New(&gitx.Options{Bin: "git", Env: upgrade.GitEnv(gitxtest.Env(t)),
		Logger: slog.New(slog.DiscardHandler)})
	require.NoError(t, err)
	return g
}

// goEnvSet are the variables GoEnv sets itself, whatever the test's
// environment says: what go reads that would make a build differ between
// a laptop and CI.
var goEnvSet = map[string]string{
	// The go on PATH, never one fetched: the fixture asks for an old Go.
	"GOTOOLCHAIN": "local",
	// Nothing from the network: the fixture needs no module.
	"GOPROXY": "off", "GOSUMDB": "off",
	"GOFLAGS": "",
	// No go env file (go env -w) to set any of the above behind the test.
	"GOENV": "off",
}

// GoEnv is the environment the fixture builds in: the test's own (PATH,
// HOME, the build cache), with goEnvSet in place of what it had for those.
func GoEnv() []string {
	env := make([]string, 0, len(os.Environ())+len(goEnvSet))
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if _, set := goEnvSet[k]; !set {
			env = append(env, kv)
		}
	}
	for k, v := range goEnvSet {
		env = append(env, k+"="+v)
	}
	return env
}

// Options points o at the fixture: its layout, a private git and GoEnv.
func Options(t testing.TB) func(*upgrade.Options) {
	t.Helper()
	g := Git(t)
	return func(o *upgrade.Options) {
		o.Git, o.Layout, o.Env = g, Layout(), GoEnv()
	}
}
