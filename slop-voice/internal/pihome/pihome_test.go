package pihome_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/pihome"
)

func TestTheDirectoryIsPrivateAndGoesAway(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	h, err := pihome.New(&pihome.Options{RelayURL: "http://127.0.0.1:1/v1", ContextTokens: 100, MaxTokens: 10})
	require.NoError(t, err)
	info, err := os.Stat(h.AgentDir())
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), info.Mode().Perm())
	models, err := os.ReadFile(filepath.Join(h.AgentDir(), "models.json"))
	require.NoError(t, err)
	assert.Contains(t, string(models), "http://127.0.0.1:1/v1")
	assert.Contains(t, string(models), `"$`+pihome.KeyEnv+`"`, "the key's name, not a key")
	work, err := os.ReadDir(h.WorkDir())
	require.NoError(t, err)
	assert.Empty(t, work)

	require.NoError(t, h.Close())
	left, err := os.ReadDir(tmp)
	require.NoError(t, err)
	assert.Empty(t, left)
}

func TestNoPlaceForTheDirectory(t *testing.T) {
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "none"))
	_, err := pihome.New(&pihome.Options{})
	require.ErrorIs(t, err, os.ErrNotExist)
}
