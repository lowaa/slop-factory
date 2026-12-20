package fileinput

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/google/uuid"
	"github.com/lowaa/slop-factory/slop-bot/internal/artifact"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

var ownerDir = regexp.MustCompile(`^[0-9a-f]{64}$`)

type Copies struct {
	root *os.Root
	log  *slog.Logger
}

func key(owner string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(owner))) }

// Recover runs under the daemon lock. A hosted worker or a terminal
// lease can survive restart and still be using its staged paths.
func Recover(p *paths.Paths, log *slog.Logger, live []*state.Agent) (*Copies, error) {
	dir := filepath.Join(p.State.Path, "file-inputs")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return nil, errors.New("file-inputs must be a directory")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	c := &Copies{root: root, log: log}
	if err = c.sweep(live); err != nil {
		return nil, errors.Join(err, c.Close())
	}
	return c, nil
}

func (c *Copies) Close() error { return c.root.Close() }

func (c *Copies) sweep(live []*state.Agent) error {
	entries, err := fs.ReadDir(c.root.FS(), ".")
	if err != nil {
		return err
	}
	keep := map[string]bool{}
	for _, a := range live {
		keep[key(string(a.ID))] = true
	}
	for _, e := range entries {
		if !ownerDir.MatchString(e.Name()) {
			continue
		}
		if keep[e.Name()] && e.IsDir() {
			err = c.removePartials(e.Name())
		} else {
			err = c.root.RemoveAll(e.Name())
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// A crash can interrupt stage before the rename. Only the final name
// could have been passed to a worker that survived the restart.
func (c *Copies) removePartials(dir string) error {
	root, err := c.root.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return err
	}
	for _, e := range entries {
		id, suffix, ok := strings.Cut(e.Name(), ".")
		if ok && uuid.Validate(id) == nil && uuid.Validate(suffix) == nil {
			if err := root.Remove(e.Name()); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *Copies) Release(owner string) {
	if c == nil {
		return
	}
	if err := c.root.RemoveAll(key(owner)); err != nil {
		c.log.Warn("removing staged inputs", "err", err)
	}
}

// Replace atomically on redelivery. Never reopen an earlier copy for
// writing, even if a tool linked another file over it.
func (c *Copies) stage(owner string, r io.Reader, rev *artifact.Revision) (string, error) {
	dir := key(owner)
	if err := c.root.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	info, err := c.root.Lstat(dir)
	if err != nil || !info.IsDir() {
		return "", errors.New("invalid staging directory")
	}
	root, err := c.root.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer func() { _ = root.Close() }()
	name := rev.ID
	tmp := name + "." + uuid.NewString()
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0400)
	if err != nil {
		return "", err
	}
	defer func() { _ = root.Remove(tmp) }()
	if err = errors.Join(copyVerified(f, r, rev), f.Close()); err != nil {
		return "", err
	}
	if err = root.Rename(tmp, name); err != nil {
		return "", err
	}
	return filepath.Join(root.Name(), name), nil
}
