// Package upgrade rebuilds slop-bot from source on the host it runs on: a
// sparse, blobless checkout kept in the cache dir, a `go build` of it beside
// the binary it replaces, copies of the databases a rollback restores, and
// an atomic swap that keeps the old binary as <binary>.prev. Restarting the
// service is the CLI's part.
package upgrade

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/execx"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/versions"
)

// DefaultRepo is slop-bot's canonical repository.
const DefaultRepo = "https://github.com/lowaa/slop-factory.git"

// DefaultRef is what is built when no --ref is given.
const DefaultRef = "main"

const (
	// DefaultBuildTimeout bounds each go command: a cold build downloads
	// every module, which takes minutes, not hours.
	DefaultBuildTimeout = 30 * time.Minute
	// DefaultVerifyTimeout bounds the new binary's `version`, which reads
	// nothing and should answer at once.
	DefaultVerifyTimeout = time.Minute
)

// Layout is where in the repo the app lives and how it is built: slop-bot's
// in production, a fixture's in tests.
type Layout struct {
	// AppDir is the app's module directory, relative to the repo root. Its
	// module path, less "/"+AppDir, is the prefix that marks the repo's
	// other modules among its requirements.
	AppDir string
	// Main is the package built, relative to AppDir.
	Main string
	// Binary is the built file's name.
	Binary string
	// VersionVar is the -X target the version is stamped into.
	VersionVar string
}

// SlopBot is slop-bot's layout.
func SlopBot() *Layout {
	return &Layout{
		AppDir:     "slop-bot",
		Main:       "./cmd/slop-bot",
		Binary:     "slop-bot",
		VersionVar: "github.com/lowaa/slop-factory/slop-bot/internal/version.value",
	}
}

// Git runs git; *gitx.Git in production.
type Git interface {
	Run(ctx context.Context, dir string, args ...string) (string, error)
}

// Options are what a Builder needs.
type Options struct {
	Git Git
	// Runner runs go and the new binary.
	Runner execx.Runner
	// Env is the environment go runs in, before the variables the build
	// sets itself (GOWORK, GOTOOLCHAIN).
	Env []string
	// Dir is slop-bot's cache dir; the checkout is kept under it.
	Dir string
	// UID owns Dir: a checkout someone else could write to would build
	// their code.
	UID    int
	Layout *Layout
	// VerifyTimeout bounds the new binary's `version`; zero is
	// DefaultVerifyTimeout.
	VerifyTimeout time.Duration
	Logger        *slog.Logger
}

// Builder fetches, builds and verifies slop-bot.
type Builder struct {
	git           Git
	runner        execx.Runner
	env           []string
	dir           string
	uid           int
	layout        *Layout
	verifyTimeout time.Duration
	logger        *slog.Logger
	// goBin is the go binary Preflight found.
	goBin string
}

// New checks opts.
func New(o *Options) (*Builder, error) {
	if o == nil || o.Git == nil || o.Runner == nil || o.Layout == nil || o.Logger == nil || !filepath.IsAbs(o.Dir) {
		return nil, errors.New("upgrade: New needs Git, Runner, Layout, Logger and an absolute Dir")
	}
	b := &Builder{git: o.Git, runner: o.Runner, env: o.Env, dir: o.Dir, uid: o.UID, layout: o.Layout,
		verifyTimeout: o.VerifyTimeout, logger: o.Logger}
	if b.verifyTimeout == 0 {
		b.verifyTimeout = DefaultVerifyTimeout
	}
	return b, nil
}

// BinaryName is the built file's name.
func (b *Builder) BinaryName() string { return b.layout.Binary }

// Tools are the git and go a build runs with.
type Tools struct {
	GitVersion    string
	Go, GoVersion string
}

// Preflight finds go and checks git is new enough, before anything is
// fetched. The Go that builds is only known once the source is checked out:
// under GOTOOLCHAIN=auto, go switches to the toolchain go.work asks for
// (Build checks it).
func (b *Builder) Preflight(ctx context.Context) (*Tools, error) {
	t := &Tools{}
	out, err := b.git.Run(ctx, "", "--version")
	if err != nil {
		return nil, fmt.Errorf("upgrade: running git --version: %w", err)
	}
	v, ok := versions.Parse(out)
	if !ok {
		return nil, fmt.Errorf("upgrade: can't read git's version from %q", strings.TrimSpace(out))
	}
	if !versions.Git.Contains(v) {
		return nil, fmt.Errorf("upgrade: git %s is too old: a sparse, blobless checkout needs %s", v, versions.Git)
	}
	t.GitVersion = v
	goBin, err := b.runner.LookPath("go")
	if err != nil {
		return nil, fmt.Errorf("upgrade: go isn't on PATH: building slop-bot needs a Go toolchain (https://go.dev/dl/): %w", err)
	}
	// exec.LookPath already refuses a go found through a relative PATH
	// entry, which would be whatever "go" the directory a command runs in
	// holds.
	if !filepath.IsAbs(goBin) {
		return nil, fmt.Errorf("upgrade: go was found as %s, not an absolute path; put an absolute directory on PATH", goBin)
	}
	b.goBin = goBin
	if t.GoVersion, err = b.goVersion(ctx, outside, "off"); err != nil {
		return nil, err
	}
	t.Go = goBin
	return t, nil
}

// outside is where go runs when it reads a file rather than builds: no
// go.mod above it whose go line would pick a toolchain.
const outside = "/"

// goVersion is the Go a command in dir, in workspace gowork, runs on.
func (b *Builder) goVersion(ctx context.Context, dir, gowork string) (string, error) {
	out, err := b.goIn(ctx, dir, gowork, "env", "GOVERSION")
	if err != nil {
		return "", err
	}
	// Only the number: a release says go1.27.4, so the comparison with
	// go.mod's "1.27.4" is numeric.
	gv := strings.TrimSpace(out)
	v, ok := versions.Parse(gv)
	if !ok {
		return "", fmt.Errorf("upgrade: can't read go's version from %q", gv)
	}
	return v, nil
}

// goEnv is the environment each go command gets: the caller's, GOTOOLCHAIN
// included, so go fetches the toolchain go.work asks for as it would for
// any build (from the module proxy, checked against the checksum
// database), or refuses where the user set GOTOOLCHAIN=local.
func (b *Builder) goEnv(gowork string) []string {
	env := make([]string, 0, len(b.env)+1)
	for _, kv := range b.env {
		if !strings.HasPrefix(kv, "GOWORK=") {
			env = append(env, kv)
		}
	}
	return append(env, "GOWORK="+gowork)
}

// goCmd runs go outside any module or workspace, and returns its stdout.
func (b *Builder) goCmd(ctx context.Context, args ...string) (string, error) {
	return b.goIn(ctx, outside, "off", args...)
}

func (b *Builder) goIn(ctx context.Context, dir, gowork string, args ...string) (string, error) {
	// execx has no working directory, and go's -C must come first.
	args = append([]string{"-C", dir}, args...)
	res, err := b.runner.Run(ctx, &execx.Command{Path: b.goBin, Args: args, Env: b.goEnv(gowork)})
	if err != nil {
		return "", fmt.Errorf("upgrade: go %s: %w", strings.Join(args, " "), err)
	}
	if res.ExitCode != 0 {
		return "", fmt.Errorf("upgrade: go %s exited %d: %s", strings.Join(args, " "), res.ExitCode,
			strings.TrimSpace(res.Stderr))
	}
	return res.Stdout, nil
}
