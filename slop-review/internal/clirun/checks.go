package clirun

import "slices"

// Checks lets a run's shell build and run tests: the repository stays
// read-only and the network stays off, but these directories become
// writable. A nil *Checks is a run that may write nothing.
type Checks struct {
	// WritableRoots are the build caches.
	WritableRoots []string
	// TempDir is a scratch directory made for this review and exported as
	// TMPDIR. It stands in for the system temp dir, which could contain
	// the repository. Empty for none.
	TempDir string
}

// Writable is every directory the run's sandbox must let its shell write.
func (c *Checks) Writable() []string {
	if c == nil {
		return nil
	}
	dirs := slices.Clone(c.WritableRoots)
	if c.TempDir != "" {
		dirs = append(dirs, c.TempDir)
	}
	return dirs
}

// Env is what the checks add to a run's environment. It goes after the
// inherited variables, so that it wins.
func (c *Checks) Env() []string {
	if c == nil {
		return nil
	}
	// The repository is read-only, so a Python check would fail trying to
	// write __pycache__ into it.
	env := []string{"PYTHONDONTWRITEBYTECODE=1"}
	if c.TempDir != "" {
		// Go and mktemp both follow it.
		env = append(env, "TMPDIR="+c.TempDir)
	}
	return env
}
