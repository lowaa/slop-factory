package reviews_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/forge"
)

func TestChecks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	review := &forge.Review{URL: appPR, Number: 34, Head: "abc123", Base: "main"}
	finished := forge.CheckRun{Name: "build", Status: "completed", Conclusion: "success", URL: "https://forge.example/o/app/runs/1", Completed: true}
	inflight := forge.CheckRun{Name: "test", Status: "in_progress", URL: "https://forge.example/o/app/runs/2"}

	t.Run("forge required setting wins and in-progress runs are ignored", func(t *testing.T) {
		t.Parallel()
		ff := &fakeForge{checks: []forge.CheckRun{finished, inflight}, required: []string{"ci"}, requiredConfigured: true}
		f := newFixture(t, ff)
		f.repos["app"].RequiredChecks = []string{"from-config"}
		got, err := f.svc.Checks(ctx, "app", review)
		require.NoError(t, err)
		assert.Equal(t, []forge.CheckRun{finished}, got.Runs)
		assert.Equal(t, []string{"ci"}, got.Required)
		assert.True(t, got.RequiredSet)
		assert.False(t, got.RequiredUnknown)
		assert.Equal(t, []string{"abc123"}, ff.checksAsked)
		assert.Equal(t, []string{"main"}, ff.requiredAsked)
	})

	t.Run("required setting absent uses the repo's config list", func(t *testing.T) {
		t.Parallel()
		ff := &fakeForge{checks: []forge.CheckRun{finished}}
		f := newFixture(t, ff)
		f.repos["app"].RequiredChecks = []string{"build", "unit"}
		got, err := f.svc.Checks(ctx, "app", review)
		require.NoError(t, err)
		assert.Equal(t, []string{"build", "unit"}, got.Required)
		assert.True(t, got.RequiredSet)
		assert.Equal(t, []string{"abc123"}, ff.checksAsked)
	})

	t.Run("neither setting nor config list requires nothing", func(t *testing.T) {
		t.Parallel()
		ff := &fakeForge{checks: []forge.CheckRun{finished}}
		f := newFixture(t, ff)
		got, err := f.svc.Checks(ctx, "app", review)
		require.NoError(t, err)
		assert.Empty(t, got.Required)
		assert.False(t, got.RequiredSet, "no list anywhere is not a set list")
	})

	t.Run("a set-but-empty required list is set", func(t *testing.T) {
		t.Parallel()
		ff := &fakeForge{checks: []forge.CheckRun{finished}, required: nil, requiredConfigured: true}
		f := newFixture(t, ff)
		got, err := f.svc.Checks(ctx, "app", review)
		require.NoError(t, err)
		assert.Empty(t, got.Required)
		assert.True(t, got.RequiredSet)
		assert.False(t, got.RequiredUnknown)
	})

	t.Run("required list failure keeps finished runs and marks required unknown", func(t *testing.T) {
		t.Parallel()
		ff := &fakeForge{
			checks:      []forge.CheckRun{finished, inflight},
			requiredErr: errors.New("gh api required checks: HTTP 502"),
		}
		f := newFixture(t, ff)
		f.repos["app"].RequiredChecks = []string{"from-config"}
		got, err := f.svc.Checks(ctx, "app", review)
		require.NoError(t, err)
		assert.Equal(t, []forge.CheckRun{finished}, got.Runs)
		assert.Nil(t, got.Required)
		assert.False(t, got.RequiredSet)
		assert.True(t, got.RequiredUnknown)
		assert.EqualError(t, got.RequiredErr, "gh api required checks: HTTP 502")
	})

	t.Run("check read failure is returned", func(t *testing.T) {
		t.Parallel()
		// One repo isn't this ticket's lookup problem; Checks reads directly.
		ff := &fakeForge{checksErr: errors.New("gh failed")}
		f := newFixture(t, ff)
		got, err := f.svc.Checks(ctx, "app", review)
		require.Error(t, err)
		assert.Nil(t, got)
	})

	t.Run("unknown repo is an error", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, &fakeForge{})
		got, err := f.svc.Checks(ctx, "missing", review)
		require.Error(t, err)
		assert.Nil(t, got)
	})
}

func TestRequiredChecks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("forge setting", func(t *testing.T) {
		t.Parallel()
		ff := &fakeForge{required: []string{"ci"}, requiredConfigured: true}
		f := newFixture(t, ff)
		f.repos["app"].RequiredChecks = []string{"from-config"}
		got, err := f.svc.RequiredChecks(ctx, "app", "main")
		require.NoError(t, err)
		assert.Equal(t, []string{"ci"}, got)
		assert.Equal(t, []string{"main"}, ff.requiredAsked)
	})

	t.Run("config fallback", func(t *testing.T) {
		t.Parallel()
		ff := &fakeForge{}
		f := newFixture(t, ff)
		f.repos["app"].RequiredChecks = []string{"build"}
		got, err := f.svc.RequiredChecks(ctx, "app", "main")
		require.NoError(t, err)
		assert.Equal(t, []string{"build"}, got)
	})

	t.Run("neither", func(t *testing.T) {
		t.Parallel()
		ff := &fakeForge{}
		f := newFixture(t, ff)
		got, err := f.svc.RequiredChecks(ctx, "app", "main")
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("forge failure is returned", func(t *testing.T) {
		t.Parallel()
		ff := &fakeForge{requiredErr: errors.New("gh failed")}
		f := newFixture(t, ff)
		got, err := f.svc.RequiredChecks(ctx, "app", "main")
		require.Error(t, err)
		assert.Nil(t, got)
	})

	t.Run("unknown repo is an error", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, &fakeForge{})
		got, err := f.svc.RequiredChecks(ctx, "missing", "main")
		require.Error(t, err)
		assert.Nil(t, got)
	})
}
