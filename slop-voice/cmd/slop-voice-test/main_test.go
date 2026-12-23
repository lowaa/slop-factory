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
	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte("listen: 127.0.0.1:0\n"+voicetest.Config), 0o600))
	ctx, stop := context.WithCancel(t.Context())
	stop()
	require.NoError(t, run(ctx, []string{"--config", path, "--page", t.TempDir(), "--renew", "1s"}))
	require.Error(t, run(t.Context(), []string{"--config", path + ".missing"}))
	require.Error(t, run(t.Context(), []string{"--renew", "soon"}))
}
