package upgrade

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// AllowedProtocols are the transports git may use for the checkout, as
// GIT_ALLOW_PROTOCOL takes them: ones that authenticate the server, and
// file for a local mirror. Not git:// or http://, which anyone on the path
// can answer, nor ext::, which runs a command.
const AllowedProtocols = "https:ssh:file"

// GitEnv is env with git held to AllowedProtocols, also for the blobs a
// blobless checkout fetches later.
func GitEnv(env []string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if !strings.HasPrefix(kv, "GIT_ALLOW_PROTOCOL=") {
			out = append(out, kv)
		}
	}
	return append(out, "GIT_ALLOW_PROTOCOL="+AllowedProtocols)
}

// scpLike is git's user@host:path form for ssh.
var scpLike = regexp.MustCompile(`^[A-Za-z0-9._-]+@[A-Za-z0-9.-]+:[^/]`)

// CheckRepo refuses a repo URL that isn't https, ssh or file, or that
// carries a password: it would be kept in the checkout's config and printed.
// Its refusals never echo the URL unredacted, which may hold one.
func CheckRepo(repo string) error {
	if repo == "" || strings.HasPrefix(repo, "-") || strings.ContainsFunc(repo, unicode.IsControl) {
		return errors.New("upgrade: the repository isn't a URL: an https://, ssh:// or file:// one")
	}
	if scpLike.MatchString(repo) {
		return nil
	}
	// url.Parse's own error quotes the URL whole.
	u, err := url.Parse(repo)
	if err != nil {
		return errors.New("upgrade: the repository isn't a URL: an https://, ssh:// or file:// one")
	}
	if _, has := u.User.Password(); has {
		return fmt.Errorf("upgrade: repository %q has a password in it; use a credential helper or an ssh key instead",
			u.Redacted())
	}
	switch u.Scheme {
	case "https", "ssh", "file":
		return nil
	default:
		return fmt.Errorf("upgrade: repository %q: use an https://, ssh:// or file:// URL", u.Redacted())
	}
}

// CheckRef refuses a ref git could read as an option or a refspec of its
// own. git itself says whether the remote has it.
func CheckRef(ref string) error {
	if ref == "" || strings.HasPrefix(ref, "-") || strings.HasPrefix(ref, "+") ||
		strings.ContainsAny(ref, ":*^~?[\\ ") || strings.ContainsFunc(ref, unicode.IsControl) {
		return fmt.Errorf("upgrade: %q isn't a branch, tag or commit", ref)
	}
	return nil
}

// target is the local ref the fetched commit is kept under.
const target = "refs/slop-bot/upgrade"

// WorkFile is the workspace the build uses, written beside the repo's own
// go.work so its relative paths resolve the same: go.work with only the
// modules checked out. go refuses a workspace naming a directory that
// isn't there, and checking out every module the repo has would fetch
// apps slop-bot doesn't build. Not tracked, so it doesn't make the
// checkout dirty.
const WorkFile = "slop-bot-upgrade.work"

// Checkout is the source at one commit, ready to build.
type Checkout struct {
	// Dir is the checkout's root.
	Dir    string
	Commit string
	// Version is `git describe --always --dirty`, stamped into the build.
	Version string
	// Modules are the module directories checked out, the app first.
	Modules []string
	// GoVersion is go.work's go line: the oldest Go that builds it, since
	// go holds every workspace module's go line to it.
	GoVersion string
	workFile  string
}

// Source is where the checkout lives.
func (b *Builder) Source() string { return filepath.Join(b.dir, "src") }

// Checkout fetches ref from repo into the cached checkout, cloning it the
// first time, and checks out what building the app needs.
func (b *Builder) Checkout(ctx context.Context, repo, ref string) (*Checkout, error) {
	if err := CheckRepo(repo); err != nil {
		return nil, err
	}
	if err := CheckRef(ref); err != nil {
		return nil, err
	}
	if err := b.privateDir(); err != nil {
		return nil, err
	}
	src := b.Source()
	if err := b.ensureClone(ctx, repo, src); err != nil {
		return nil, err
	}
	if err := b.sameOrigin(ctx, src, repo); err != nil {
		return nil, err
	}
	b.logger.Info("fetching", "repo", repo, "ref", ref)
	// Into a ref of slop-bot's own, so a branch, tag or sha all end up in
	// one place. git also fetches the tags that point into what it fetched
	// (its tag following), which is what describe needs.
	if _, err := b.git.Run(ctx, src, "fetch", "--quiet", "--filter=blob:none", "--end-of-options", "origin",
		"+"+ref+":"+target); err != nil {
		return nil, fmt.Errorf("upgrade: fetching %s from %s: %w", ref, repo, err)
	}
	out, err := b.git.Run(ctx, src, "rev-parse", "--verify", "--end-of-options", target+"^{commit}")
	if err != nil {
		return nil, fmt.Errorf("upgrade: %s from %s isn't a commit: %w", ref, repo, err)
	}
	co := &Checkout{Dir: src, Commit: strings.TrimSpace(out)}
	// --force: the checkout is slop-bot's, and an edit to it would be
	// built into the binary.
	if _, err := b.git.Run(ctx, src, "checkout", "--quiet", "--force", "--detach", co.Commit); err != nil {
		return nil, fmt.Errorf("upgrade: checking out %s: %w", co.Commit, err)
	}
	work, err := b.readWork(ctx, src)
	if err != nil {
		return nil, err
	}
	co.GoVersion = work.Go
	if err := b.checkoutModules(ctx, co, work); err != nil {
		return nil, err
	}
	// Untracked files (a stray .go file, last run's output) would be built
	// in, and describe --dirty doesn't see them.
	if _, err := b.git.Run(ctx, src, "clean", "-ffdxq"); err != nil {
		return nil, fmt.Errorf("upgrade: %w", err)
	}
	if co.workFile, err = b.writeWorkFile(ctx, co, work); err != nil {
		return nil, err
	}
	if co.Version, err = b.describe(ctx, src); err != nil {
		return nil, err
	}
	return co, nil
}

// privateDir makes the cache dir, and refuses one another user could write
// to: they could change the source between the fetch and the build.
func (b *Builder) privateDir() error {
	if err := os.MkdirAll(b.dir, 0o700); err != nil {
		return fmt.Errorf("upgrade: making %s: %w", b.dir, err)
	}
	info, err := os.Lstat(b.dir)
	if err != nil {
		return fmt.Errorf("upgrade: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("upgrade: %s isn't a directory", b.dir)
	}
	if owner, ok := ownerOf(info); !ok || owner != b.uid {
		return fmt.Errorf("upgrade: %s isn't owned by you (uid %d), so its checkout can't be trusted", b.dir, b.uid)
	}
	if info.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("upgrade: %s is writable by others (mode %v): chmod go-w it first", b.dir, info.Mode().Perm())
	}
	// Resolved, so the checkout is named as go names it: go resolves the
	// directory it builds in, and a workspace file under an unresolved path
	// (macOS's /var is /private/var) wouldn't list that directory's module.
	real, err := filepath.EvalSymlinks(b.dir)
	if err != nil {
		return fmt.Errorf("upgrade: %w", err)
	}
	b.dir = real
	return nil
}

// ensureClone clones repo into src the first time: blobless, and sparse
// with only the app, into a temporary directory renamed into place, so an
// interrupted clone is never taken for a checkout.
func (b *Builder) ensureClone(ctx context.Context, repo, src string) error {
	// Lstat, not Stat: a symlink would aim the checkout, its clean and the
	// build at a directory outside the private cache.
	switch info, err := os.Lstat(src); {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return fmt.Errorf("upgrade: %w", err)
	case !info.IsDir():
		return fmt.Errorf("upgrade: %s isn't a directory; remove it, and upgrade-build will clone afresh", src)
	default:
		if git, err := os.Lstat(filepath.Join(src, ".git")); err == nil && git.IsDir() {
			return nil
		} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("upgrade: %w", err)
		}
	}
	// Something without a .git: not a checkout of ours, but in our cache.
	if err := os.RemoveAll(src); err != nil {
		return fmt.Errorf("upgrade: clearing %s: %w", src, err)
	}
	tmp, err := os.MkdirTemp(b.dir, "src-*")
	if err != nil {
		return fmt.Errorf("upgrade: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	b.logger.Info("cloning", "repo", repo, "dir", src)
	if _, err := b.git.Run(ctx, b.dir, "clone", "--quiet", "--filter=blob:none", "--no-checkout", "--", repo, tmp); err != nil {
		return fmt.Errorf("upgrade: cloning %s: %w", repo, err)
	}
	if _, err := b.git.Run(ctx, tmp, "sparse-checkout", "set", "--cone", "--end-of-options", b.layout.AppDir); err != nil {
		return fmt.Errorf("upgrade: %w", err)
	}
	if err := os.Rename(tmp, src); err != nil {
		return fmt.Errorf("upgrade: %w", err)
	}
	return nil
}

// sameOrigin clones afresh when the checkout is of another repo: its tags
// would be the other repo's (a tag of the same name isn't updated, and
// describe would read it), and a blobless checkout fetches missing blobs
// from origin later.
func (b *Builder) sameOrigin(ctx context.Context, src, repo string) error {
	out, err := b.git.Run(ctx, src, "remote", "get-url", "origin")
	if err != nil {
		return fmt.Errorf("upgrade: %w", err)
	}
	if strings.TrimSpace(out) == repo {
		return nil
	}
	b.logger.Info("another repo, so cloning afresh", "repo", repo)
	if err := os.RemoveAll(src); err != nil {
		return fmt.Errorf("upgrade: clearing %s: %w", src, err)
	}
	return b.ensureClone(ctx, repo, src)
}

// goMod is what `go mod edit -json` says of a go.mod.
type goMod struct {
	Module  struct{ Path string }
	Require []struct{ Path string }
}

// goWork is what `go work edit -json` says of a go.work.
type goWork struct {
	Go  string
	Use []struct{ DiskPath string }
}

// checkoutModules widens the sparse checkout from the app to every module
// of the repo's workspace that it requires, directly or not. The set comes
// from the checkout, not from this binary: an older slop-bot building a
// newer one can't know what the new one needs.
func (b *Builder) checkoutModules(ctx context.Context, co *Checkout, work *goWork) error {
	uses := map[string]bool{}
	for _, u := range work.Use {
		uses[path.Clean(filepath.ToSlash(u.DiskPath))] = true
	}
	app := path.Clean(b.layout.AppDir)
	if !uses[app] {
		return fmt.Errorf("upgrade: the repo's go.work doesn't use %s", app)
	}
	want := []string{app}
	for range len(uses) + 1 {
		if _, err := b.git.Run(ctx, co.Dir, append([]string{"sparse-checkout", "set", "--cone", "--end-of-options"},
			want...)...); err != nil {
			return fmt.Errorf("upgrade: %w", err)
		}
		needed, err := b.requiredModules(ctx, co.Dir, want, uses)
		if err != nil {
			return err
		}
		if slices.Equal(needed, want) {
			co.Modules = want
			return nil
		}
		want = needed
	}
	return fmt.Errorf("upgrade: the modules %s needs didn't settle: %v", app, want)
}

// requiredModules is have's in-repo requirements, have included, app
// first. It relies on the repo's layout: each workspace module's path is
// the app's prefix plus its directory (as slop-factory's are, and
// TestSlopBotsModulesAreTheOnesItsDockerfileBuildsWith checks), since the
// go.mod of a module not yet checked out can't be read for its path.
func (b *Builder) requiredModules(ctx context.Context, root string, have []string, uses map[string]bool) ([]string, error) {
	prefix := ""
	needed := []string{have[0]}
	for _, dir := range have {
		mod, err := b.readMod(ctx, filepath.Join(root, filepath.FromSlash(dir), "go.mod"))
		if err != nil {
			return nil, err
		}
		if dir == have[0] {
			var ok bool
			if prefix, ok = strings.CutSuffix(mod.Module.Path, "/"+dir); !ok {
				return nil, fmt.Errorf("upgrade: %s's module path %s doesn't end in /%s", dir, mod.Module.Path, dir)
			}
		}
		if !slices.Contains(needed, dir) {
			needed = append(needed, dir)
		}
		for _, r := range mod.Require {
			sub, ok := strings.CutPrefix(r.Path, prefix+"/")
			// One the workspace doesn't use resolves from the module proxy,
			// as it would with the repo's whole go.work.
			if !ok || !uses[sub] || slices.Contains(needed, sub) {
				continue
			}
			if err := checkModuleDir(sub); err != nil {
				return nil, err
			}
			needed = append(needed, sub)
		}
	}
	slices.Sort(needed[1:])
	return needed, nil
}

var moduleDir = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._/-]*$`)

// checkModuleDir refuses a directory, named by the fetched go.mod, that
// git would read as an option or that leaves the checkout.
func checkModuleDir(dir string) error {
	if !moduleDir.MatchString(dir) || slices.Contains(strings.Split(dir, "/"), "..") {
		return fmt.Errorf("upgrade: %q isn't a module directory upgrade-build will check out", dir)
	}
	return nil
}

func (b *Builder) readWork(ctx context.Context, root string) (*goWork, error) {
	file := filepath.Join(root, "go.work")
	if _, err := os.Stat(file); err != nil {
		return nil, fmt.Errorf("upgrade: the repo has no go.work at its root: %w", err)
	}
	out, err := b.goCmd(ctx, "work", "edit", "-json", file)
	if err != nil {
		return nil, err
	}
	var w goWork
	if err := json.Unmarshal([]byte(out), &w); err != nil {
		return nil, fmt.Errorf("upgrade: reading %s: %w", file, err)
	}
	return &w, nil
}

func (b *Builder) readMod(ctx context.Context, file string) (*goMod, error) {
	out, err := b.goCmd(ctx, "mod", "edit", "-json", file)
	if err != nil {
		return nil, err
	}
	var m goMod
	if err := json.Unmarshal([]byte(out), &m); err != nil {
		return nil, fmt.Errorf("upgrade: reading %s: %w", file, err)
	}
	return &m, nil
}

// writeWorkFile writes WorkFile: the repo's go.work, its replaces and the
// rest kept, less the modules not checked out; and its go.work.sum.
func (b *Builder) writeWorkFile(ctx context.Context, co *Checkout, work *goWork) (string, error) {
	raw, err := os.ReadFile(filepath.Join(co.Dir, "go.work")) // #nosec G304 -- the checkout's own go.work
	if err != nil {
		return "", fmt.Errorf("upgrade: %w", err)
	}
	file := filepath.Join(co.Dir, WorkFile)
	if err := os.WriteFile(file, raw, 0o600); err != nil { // #nosec G703 -- a fixed name in the checkout, under the cache dir paths resolved
		return "", fmt.Errorf("upgrade: %w", err)
	}
	sum := filepath.Join(co.Dir, "go.work.sum")
	switch raw, err := os.ReadFile(sum); { // #nosec G304 -- the checkout's own go.work.sum
	case err == nil:
		if err := os.WriteFile(file+".sum", raw, 0o600); err != nil { // #nosec G703 -- as above
			return "", fmt.Errorf("upgrade: %w", err)
		}
	case errors.Is(err, fs.ErrNotExist):
		_ = os.Remove(file + ".sum")
	default:
		return "", fmt.Errorf("upgrade: %w", err)
	}
	args := []string{"work", "edit"}
	for _, u := range work.Use {
		if !slices.Contains(co.Modules, path.Clean(filepath.ToSlash(u.DiskPath))) {
			args = append(args, "-dropuse="+u.DiskPath)
		}
	}
	if len(args) > 2 {
		if _, err := b.goCmd(ctx, append(args, file)...); err != nil {
			return "", err
		}
	}
	return file, nil
}

// describeRE is what can go into -ldflags as one value: go splits it on
// spaces and reads quotes. Anything else a tag name may hold is fine.
var describeRE = regexp.MustCompile(`^[^\s"'\\]+$`)

func (b *Builder) describe(ctx context.Context, src string) (string, error) {
	out, err := b.git.Run(ctx, src, "describe", "--always", "--dirty")
	if err != nil {
		return "", fmt.Errorf("upgrade: %w", err)
	}
	v := strings.TrimSpace(out)
	// It goes into -ldflags, which go splits on spaces.
	if !describeRE.MatchString(v) {
		return "", fmt.Errorf("upgrade: git describe gave %q, which can't be stamped as a version", v)
	}
	return v, nil
}
