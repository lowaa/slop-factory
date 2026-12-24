package secretfile_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/secretfile"
)

func TestRead(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		text string
		mode os.FileMode
		want string
	}{
		"private":             {text: " key\n", mode: 0o600, want: "key"},
		"readable by a group": {text: "key", mode: 0o640},
		"blank":               {text: "\n", mode: 0o600},
		"two keys":            {text: "key MARKER", mode: 0o600},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "key")
			require.NoError(t, os.WriteFile(path, []byte(tc.text), 0o600))
			require.NoError(t, os.Chmod(path, tc.mode))
			key, err := secretfile.Read(path)
			assert.Equal(t, tc.want, key.Reveal())
			if tc.want != "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.NotContains(t, err.Error(), "MARKER")
		})
	}
	_, err := secretfile.Read(t.TempDir())
	require.Error(t, err, "a directory")
	_, err = secretfile.Read(filepath.Join(t.TempDir(), "none"))
	require.ErrorIs(t, err, os.ErrNotExist)
}
