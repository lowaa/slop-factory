package state_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckNoticesClaimOncePerRun(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := t.Context()
	c := f.CheckNotices

	claimed, err := c.Claim(ctx, "https://forge/o/app/pull/1", "h1", "ci-ok", "1")
	require.NoError(t, err)
	assert.True(t, claimed)
	claimed, err = c.Claim(ctx, "https://forge/o/app/pull/1", "h1", "ci-ok", "1")
	require.NoError(t, err)
	assert.False(t, claimed, "a repeated delivery doesn't claim again")
	claimed, err = c.Claim(ctx, "https://forge/o/app/pull/1", "h2", "ci-ok", "1")
	require.NoError(t, err)
	assert.True(t, claimed, "a new commit is new")
	claimed, err = c.Claim(ctx, "https://forge/o/app/pull/1", "h1", "other", "1")
	require.NoError(t, err)
	assert.True(t, claimed, "another check is new")
	_, err = c.Claim(ctx, "https://forge/o/app/pull/1", "", "ci-ok", "1")
	require.ErrorContains(t, err, "needs a commit and a check")
	_, err = c.Claim(ctx, "https://forge/o/app/pull/1", "h1", "", "1")
	require.ErrorContains(t, err, "needs a commit and a check")

	claimed, err = c.Claim(ctx, "https://forge/o/app/pull/1", "h1", "ci-ok", "2")
	require.NoError(t, err)
	assert.True(t, claimed, "a re-run on the same commit is a new run")
	claimed, err = c.Claim(ctx, "https://forge/o/app/pull/1", "h1", "ci-ok", "")
	require.NoError(t, err)
	assert.True(t, claimed, "no run id dedupes by check name alone")

	require.NoError(t, c.Release(ctx, "https://forge/o/app/pull/1", "h1", "ci-ok", "1"))
	claimed, err = c.Claim(ctx, "https://forge/o/app/pull/1", "h1", "ci-ok", "1")
	require.NoError(t, err)
	assert.True(t, claimed, "a released claim can be retried")
}
