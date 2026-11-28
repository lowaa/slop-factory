package fake

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// What a killed test binary left behind goes with the next run; what a
// running one holds, and what isn't ours to judge, stays.
func TestSweepRemovesOnlyTheDirectoriesOfProcessesThatAreGone(t *testing.T) {
	t.Parallel()
	parent := t.TempDir()
	const self, live, dead = 100, 200, 300
	for _, pid := range []int{self, live, dead} {
		require.NoError(t, os.MkdirAll(filepath.Join(parent, strconv.Itoa(pid), "c123"), 0o700))
	}
	stranger := filepath.Join(parent, "not-a-pid")
	require.NoError(t, os.Mkdir(stranger, 0o700))

	sweepSocketRoots(parent, self, func(pid int) bool { return pid == live })

	assert.DirExists(t, filepath.Join(parent, "100"), "our own")
	assert.DirExists(t, filepath.Join(parent, "200"), "a live process's")
	assert.DirExists(t, stranger, "not named for a process")
	assert.NoDirExists(t, filepath.Join(parent, "300"), "a dead process's, with what it held")
}

func TestSweepOfAParentThatIsNotThereIsNothingToDo(t *testing.T) {
	t.Parallel()
	missing := filepath.Join(t.TempDir(), "gone")
	assert.NotPanics(t, func() { sweepSocketRoots(missing, 1, func(int) bool { return false }) })
	assert.NoDirExists(t, missing, "and it makes nothing")
}

func TestOpeningTheRootSweepsTheDeadAndMakesOurOwn(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	parent := filepath.Join(base, "fakectl-"+strconv.Itoa(os.Getuid()))
	require.NoError(t, os.MkdirAll(filepath.Join(parent, "300"), 0o700))

	mine, err := openSocketRoot(base, 100, func(int) bool { return false })
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(parent, "100"), mine)
	assert.DirExists(t, mine)
	assert.NoDirExists(t, filepath.Join(parent, "300"))
}

func TestOpeningTheRootFailsWhereItCannotMakeADirectory(t *testing.T) {
	t.Parallel()
	notADir := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(notADir, nil, 0o600))
	_, err := openSocketRoot(notADir, 100, func(int) bool { return false })
	assert.Error(t, err)

	// The parent exists but a file is where our directory goes.
	base := t.TempDir()
	parent := filepath.Join(base, "fakectl-"+strconv.Itoa(os.Getuid()))
	require.NoError(t, os.MkdirAll(parent, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(parent, "100"), nil, 0o600))
	_, err = openSocketRoot(base, 100, func(int) bool { return true })
	assert.Error(t, err)
}

func TestOurOwnProcessExistsAndAnImpossiblePidDoesNot(t *testing.T) {
	t.Parallel()
	assert.True(t, processExists(os.Getpid()))
	assert.False(t, processExists(1<<30), "past any pid_max")
}

func TestAControllersSocketIsUnderTheProcessRootAndGoesOnClose(t *testing.T) {
	t.Parallel()
	c, err := NewController()
	require.NoError(t, err)
	root, err := socketRoot()
	require.NoError(t, err)
	assert.Equal(t, root, filepath.Dir(c.dir))
	assert.Equal(t, strconv.Itoa(os.Getpid()), filepath.Base(root))
	require.NoError(t, c.Close())
	assert.NoDirExists(t, c.dir)
}
