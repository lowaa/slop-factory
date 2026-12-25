package socketdir_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/socketdir"
)

func TestNewUsesOnlyAnAbsoluteRuntimeDir(t *testing.T) {
	t.Run("absolute", func(t *testing.T) {
		runtime := t.TempDir()
		t.Setenv("XDG_RUNTIME_DIR", runtime)
		d, err := socketdir.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = d.Close() })
		assert.Equal(t, runtime, filepath.Dir(string(d)))
	})

	t.Run("relative falls back to temp", func(t *testing.T) {
		cwd := t.TempDir()
		require.NoError(t, os.Mkdir(filepath.Join(cwd, "relative"), 0o700))
		old, err := os.Getwd()
		require.NoError(t, err)
		require.NoError(t, os.Chdir(cwd))
		t.Cleanup(func() { _ = os.Chdir(old) })
		t.Setenv("XDG_RUNTIME_DIR", "relative")
		d, err := socketdir.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = d.Close() })
		assert.True(t, strings.HasPrefix(string(d), filepath.Clean(os.TempDir())+string(os.PathSeparator)),
			"got %s, expected under %s", d, os.TempDir())
	})

	t.Run("empty falls back to temp", func(t *testing.T) {
		t.Setenv("XDG_RUNTIME_DIR", "")
		d, err := socketdir.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = d.Close() })
		assert.True(t, strings.HasPrefix(string(d), filepath.Clean(os.TempDir())+string(os.PathSeparator)),
			"got %s, expected under %s", d, os.TempDir())
	})
}
