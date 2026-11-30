package upgrade

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/execx"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/versions"
)

// ErrGoTooOld means the Go a build would run on is older than the source
// needs.
var ErrGoTooOld = errors.New("upgrade: Go too old for this source")

// Stage is where a new binary is built: a private directory beside the one
// it replaces, so the replace is a rename within one filesystem, never a
// copy a crash could leave half-written.
type Stage struct {
	// Target is the file replaced: the binary named, with its symlinks
	// resolved, so a link (Homebrew's, a ~/bin one) keeps pointing at it.
	Target string
	dir    string
	binary string
	mode   fs.FileMode
}

// NewStage checks binary is an executable file this user can replace, and
// makes the stage beside it. Close removes it.
func NewStage(binary, name string) (*Stage, error) {
	abs, err := filepath.Abs(binary)
	if err != nil {
		return nil, fmt.Errorf("upgrade: %w", err)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, fmt.Errorf("upgrade: the binary to replace: %w", err)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return nil, fmt.Errorf("upgrade: the binary to replace: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return nil, fmt.Errorf("upgrade: %s isn't an executable file", resolved)
	}
	dir, err := os.MkdirTemp(filepath.Dir(resolved), ".slop-bot-upgrade-*")
	if err != nil {
		return nil, fmt.Errorf("upgrade: can't write beside %s, where the new binary is built so it can replace it "+
			"in one rename: %w", resolved, err)
	}
	return &Stage{
		Target: resolved, dir: dir, binary: filepath.Join(dir, name),
		// The old binary's mode, less any group or world write.
		mode: info.Mode().Perm() &^ 0o022,
	}, nil
}

// Close removes the stage and whatever is left in it. Safe to call again.
func (s *Stage) Close() error {
	if err := os.RemoveAll(s.dir); err != nil {
		return fmt.Errorf("upgrade: removing %s: %w", s.dir, err)
	}
	return nil
}

// Build compiles co into the stage, stamped with co.Version, and checks
// the result runs and answers that version. The target isn't touched. It
// returns the Go version that built it.
func (b *Builder) Build(ctx context.Context, co *Checkout, s *Stage) (string, error) {
	app := filepath.Join(co.Dir, filepath.FromSlash(b.layout.AppDir))
	// The Go a build here runs on: under GOTOOLCHAIN=auto, the one go.work
	// asks for, which go fetches; otherwise the one on PATH, or the one
	// GOTOOLCHAIN names. Checked here rather than left to go, which says so
	// only once the build starts, and in words of its own.
	gv, err := b.goVersion(ctx, app, co.workFile)
	if err != nil {
		return "", fmt.Errorf("upgrade: no Go to build this source with, so %s is unchanged: %w", s.Target, err)
	}
	if co.GoVersion != "" && versions.Compare(gv, co.GoVersion) < 0 {
		return "", fmt.Errorf("%w: go %s, but this source needs go %s or later (https://go.dev/dl/, or "+
			"GOTOOLCHAIN=auto to have go fetch it), so %s is unchanged", ErrGoTooOld, gv, co.GoVersion, s.Target)
	}
	b.logger.Info("building", "version", co.Version, "detail", "go "+gv)
	if _, err := b.goIn(ctx, app, co.workFile, "build", "-trimpath",
		"-ldflags=-X "+b.layout.VersionVar+"="+co.Version, "-o", s.binary, b.layout.Main); err != nil {
		return "", fmt.Errorf("upgrade: the build failed, so %s is unchanged: %w", s.Target, err)
	}
	if err := os.Chmod(s.binary, s.mode); err != nil {
		return "", fmt.Errorf("upgrade: %w", err)
	}
	return gv, b.verify(ctx, co.Version, s)
}

// verify runs the new binary's `version`: one that doesn't run here, or
// wasn't stamped, never replaces the old.
func (b *Builder) verify(ctx context.Context, want string, s *Stage) error {
	ctx, cancel := context.WithTimeout(ctx, b.verifyTimeout)
	defer cancel()
	res, err := b.runner.Run(ctx, &execx.Command{Path: s.binary, Args: []string{"version"}})
	if err != nil {
		return fmt.Errorf("upgrade: the new binary didn't run, so %s is unchanged: %w", s.Target, err)
	}
	got := strings.TrimSpace(res.Stdout)
	if res.ExitCode != 0 || got != want {
		return fmt.Errorf("upgrade: the new binary's `version` exited %d answering %q, not %q, so %s is unchanged: %s",
			res.ExitCode, got, want, s.Target, strings.TrimSpace(res.Stderr))
	}
	return nil
}

// Replaced is what Install did.
type Replaced struct {
	Target string
	// Prev is the binary it replaced, kept for a rollback.
	Prev string
}

// Install keeps the target as <target>.prev, then renames the new binary
// over it. Each step is a rename, so on any failure the target is either
// the old binary or the new one, never missing or partial.
func (s *Stage) Install() (*Replaced, error) {
	if err := syncFile(s.binary); err != nil {
		return nil, err
	}
	prev := s.Target + ".prev"
	held := filepath.Join(s.dir, "prev")
	if err := linkOrCopy(s.Target, held); err != nil {
		return nil, fmt.Errorf("upgrade: keeping %s: %w", s.Target, err)
	}
	if err := os.Rename(held, prev); err != nil {
		return nil, fmt.Errorf("upgrade: keeping %s as %s: %w", s.Target, prev, err)
	}
	if err := os.Rename(s.binary, s.Target); err != nil {
		return nil, fmt.Errorf("upgrade: replacing %s, which is unchanged: %w", s.Target, err)
	}
	// The rename survives a crash only once the directory is on disk.
	_ = syncDir(filepath.Dir(s.Target))
	return &Replaced{Target: s.Target, Prev: prev}, nil
}

// linkOrCopy makes dst the same file as src: a hard link where the
// filesystem has them, else a copy with src's mode.
func linkOrCopy(src, dst string) error {
	if err := os.Link(src, dst); err == nil {
		return nil
	}
	return copyFile(src, dst)
}

// copyFile copies src to a new file dst, with src's mode, synced.
func copyFile(src, dst string) error {
	in, err := os.Open(src) // #nosec G304 -- the binary being replaced
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm()) // #nosec G304 -- inside the stage
	if err != nil {
		return err
	}
	_, cerr := io.Copy(out, in)
	serr := out.Sync()
	return errors.Join(cerr, serr, out.Close())
}

func syncFile(path string) error {
	f, err := os.Open(path) // #nosec G304 -- the binary just built
	if err != nil {
		return fmt.Errorf("upgrade: %w", err)
	}
	serr := f.Sync()
	if err := errors.Join(serr, f.Close()); err != nil {
		return fmt.Errorf("upgrade: syncing %s: %w", path, err)
	}
	return nil
}

func syncDir(dir string) error {
	f, err := os.Open(dir) // #nosec G304 -- the target's directory
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}
