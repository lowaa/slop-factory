package clirun

import (
	"path/filepath"
	"strings"
)

// Within reports whether path is dir or inside it. Both should come from
// Resolve, or a link could disguise either.
func Within(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// Resolve makes p absolute and follows symlinks as far as it exists: a
// build cache may only be created on first use.
func Resolve(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	p = filepath.Clean(p)
	missing := ""
	for {
		if resolved, err := filepath.EvalSymlinks(p); err == nil {
			return filepath.Join(resolved, missing)
		}
		parent := filepath.Dir(p)
		if parent == p {
			return filepath.Join(p, missing)
		}
		missing = filepath.Join(filepath.Base(p), missing)
		p = parent
	}
}

// ExposesRepo reports whether making dir writable would let a run change
// the repository: dir is the filesystem root, the repository, an ancestor
// of it, or inside it.
func ExposesRepo(dir, repo string) bool {
	dir, repo = Resolve(dir), Resolve(repo)
	return dir == string(filepath.Separator) || Within(repo, dir) || Within(dir, repo)
}
