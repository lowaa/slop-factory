package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/voicetest"
)

func TestItServesUntilStopped(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir()) // not where a real service has its socket
	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte("listen: 127.0.0.1:0\n"+voicetest.Config), 0o600))
	ctx, stop := context.WithCancel(t.Context())
	stop()
	require.Zero(t, run(ctx, []string{"--config", path, "--page", t.TempDir(), "--renew", "1s", "--heard", "one", "--heard", "two", "--answers", "Mars"}))
	require.Zero(t, run(t.Context(), []string{"--config", path, "config", "check"}))
	require.Equal(t, 1, run(t.Context(), []string{"--config", path + ".missing"}))
	require.Equal(t, 2, run(t.Context(), []string{"--renew", "soon"}))
}
