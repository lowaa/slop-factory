package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/control"
)

func TestExitCodeClassesEachFailure(t *testing.T) {
	t.Parallel()
	api := func(status int) error {
		return &control.APIError{Status: status, Code: "x", Message: "no"}
	}
	for name, tc := range map[string]struct {
		err  error
		want int
	}{
		"none":          {nil, exitOK},
		"plain":         {errors.New("something"), exitFailed},
		"not running":   {fmt.Errorf("calling: %w", &control.NotRunningError{Socket: "/s"}), exitUnavailable},
		"timeout":       {fmt.Errorf("calling: %w", context.DeadlineExceeded), exitTempFail},
		"forbidden":     {api(http.StatusForbidden), exitNoPerm},
		"unknown tok":   {api(http.StatusUnauthorized), exitNoPerm},
		"not found":     {api(http.StatusNotFound), exitNoInput},
		"bad request":   {api(http.StatusBadRequest), exitDataErr},
		"conflict":      {api(http.StatusConflict), exitFailed},
		"budget":        {api(http.StatusTooManyRequests), exitFailed},
		"stopping":      {api(http.StatusServiceUnavailable), exitTempFail},
		"internal":      {api(http.StatusInternalServerError), exitSoftware},
		"classed":       {withExit(exitConfig, errors.New("bad yaml")), exitConfig},
		"cobra unknown": {errors.New(`unknown command "x" for "slop-bot"`), exitUsage},
	} {
		assert.Equal(t, tc.want, exitCode(tc.err), name)
	}
}

func TestExitCodesFromTheCommandLine(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	assert.Equal(t, exitUsage, h.run(t, "frobnicate"), "an unknown command")
	assert.Equal(t, exitUsage, h.run(t, "status", "--frob"), "an unknown flag")
	assert.Equal(t, exitUsage, h.run(t, "watch"), "a missing argument")
	assert.Equal(t, exitUsage, h.run(t, "done"), "a missing required flag")
	assert.Equal(t, exitUsage, h.run(t, "transcript", "x", "--format", "xml"), "a value the CLI checks itself")
	assert.Equal(t, exitUsage, h.run(t, "transcript", "x", "--since", "soon"))
	assert.Equal(t, exitUnavailable, h.run(t, "status"), "no daemon")
	bad := filepath.Join(h.home, "bad.yaml")
	require.NoError(t, os.WriteFile(bad, []byte("workspace_dri: x\n"), 0o600))
	assert.Equal(t, exitConfig, h.run(t, "--config", bad, "daemon"), "a config that doesn't load")
}

// docs/cli.md lists every exit code the CLI uses.
func TestExitCodesAreDocumented(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("../../docs/cli.md")
	require.NoError(t, err)
	docs := string(raw)
	for _, code := range []int{exitOK, exitFailed, exitUsage, exitDataErr, exitNoInput, exitUnavailable,
		exitSoftware, exitTempFail, exitProtocol, exitNoPerm, exitConfig} {
		assert.True(t, strings.Contains(docs, fmt.Sprintf("| `%d` |", code)), "docs/cli.md's exit code table lists %d", code)
	}
}
