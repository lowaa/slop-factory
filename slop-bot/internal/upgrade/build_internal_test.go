package upgrade

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The copy is what keeps .prev where the filesystem has no hard links.
func TestCopyFileKeepsTheContentAndMode(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "src"), filepath.Join(dir, "dst")
	require.NoError(t, os.WriteFile(src, []byte("binary"), 0o750)) // #nosec G306 -- an executable stand-in
	require.NoError(t, copyFile(src, dst))
	got, err := os.ReadFile(dst) // #nosec G304 -- the test's own file
	require.NoError(t, err)
	assert.Equal(t, "binary", string(got))
	info, err := os.Stat(dst)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o750), info.Mode().Perm())

	assert.Error(t, copyFile(src, dst), "never over an existing file")
	assert.Error(t, copyFile(filepath.Join(dir, "missing"), filepath.Join(dir, "x")))
}

// A module directory named by fetched code must stay a plain path inside
// the checkout that git can't take for an option.
func TestCheckModuleDir(t *testing.T) {
	t.Parallel()
	for _, ok := range []string{"ticketing", "slop-review/report", "a_b.c"} {
		assert.NoError(t, checkModuleDir(ok), ok)
	}
	for _, bad := range []string{"", "-x", "--end-of-options", "a/../../etc", "..", "a b", ".hidden", "/abs"} {
		assert.Error(t, checkModuleDir(bad), bad)
	}
}
