package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-review/internal/config"
	"github.com/lowaa/slop-factory/slop-review/internal/gitctx"
)

// A review is the standard pass alone unless --overview asks for the
// overview-stage personas (blast-radius) to run first.
func TestOverviewInputs_OnlyWhenAskedFor(t *testing.T) {
	cfg := &config.Config{PersonaDir: "../../personas"}

	overviews, full, err := overviewInputs(cfg, &gitctx.Scope{})
	require.NoError(t, err)
	assert.Empty(t, overviews)
	assert.Nil(t, full)

	cfg.Overview = true
	overviews, _, err = overviewInputs(cfg, &gitctx.Scope{})
	require.NoError(t, err)
	require.Len(t, overviews, 1)
	assert.Equal(t, "blast-radius", overviews[0].Name)
}
