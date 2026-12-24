package state_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckNoticesClaimOncePerPRCommitAndCheck(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := t.Context()
	c := f.CheckNotices

	claimed, err := c.Claim(ctx, "https://forge/o/app/pull/1", "h1", "ci-ok")
	require.NoError(t, err)
	assert.True(t, claimed)
	claimed, err = c.Claim(ctx, "https://forge/o/app/pull/1", "h1", "ci-ok")
	require.NoError(t, err)
	assert.False(t, claimed, "a repeated delivery doesn't claim again")
	claimed, err = c.Claim(ctx, "https://forge/o/app/pull/1", "h2", "ci-ok")
	require.NoError(t, err)
	assert.True(t, claimed, "a new commit is new")
	claimed, err = c.Claim(ctx, "https://forge/o/app/pull/1", "h1", "other")
	require.NoError(t, err)
	assert.True(t, claimed, "another check is new")
	_, err = c.Claim(ctx, "https://forge/o/app/pull/1", "", "ci-ok")
	assert.Error(t, err)

	require.NoError(t, c.Release(ctx, "https://forge/o/app/pull/1", "h1", "ci-ok"))
	claimed, err = c.Claim(ctx, "https://forge/o/app/pull/1", "h1", "ci-ok")
	require.NoError(t, err)
	assert.True(t, claimed, "a released claim can be retried")
}
