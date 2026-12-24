package reviews_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/forge"
	"github.com/lowaa/slop-factory/slop-bot/internal/reviews"
)

// A pull request a merge names by number or branch is the one on the
// ticket's repo of that project, proven by the same evidence as any link,
// and linked when it is the ticket's.
func TestProveLinksAPullRequestAMergeNames(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		ref      reviews.PRRef
		linked   string
		mismatch string
	}{
		{name: "by number", ref: reviews.PRRef{Host: "forge.example", Project: "o/app", Number: 34}, linked: appPR},
		{name: "by branch", ref: reviews.PRRef{Host: "forge.example", Project: "O/App", Branch: "slop-bot/t7/work"}, linked: appPR},
		{name: "by URL", ref: reviews.PRRef{URL: appPR}, linked: appPR},
		{name: "another ticket's", ref: reviews.PRRef{Host: "forge.example", Project: "o/app", Number: 40}, mismatch: "slop-bot/t8/work"},
		{name: "a branch with none", ref: reviews.PRRef{Host: "forge.example", Project: "o/app", Branch: "slop-bot/t7/gone"}, mismatch: "has no pull request"},
		{name: "another host", ref: reviews.PRRef{Host: "ghe.example", Project: "o/app", Number: 34}},
		{name: "not the ticket's repo", ref: reviews.PRRef{Host: "forge.example", Project: "o/lib", Number: 34}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ff := &fakeForge{
				byURL:    map[string]*forge.Review{appPR: open(34, appPR, "slop-bot/t7/work"), appOther: open(40, appOther, "slop-bot/t8/work")},
				byBranch: map[string]*forge.Review{"slop-bot/t7/work": open(34, appPR, "slop-bot/t7/work")},
			}
			f := newFixtureOf(t, ff, "app")
			ref := tc.ref
			rv, err := f.svc.Prove(t.Context(), "7", &ref)
			switch {
			case tc.mismatch != "":
				require.ErrorIs(t, err, reviews.ErrMismatch)
				assert.ErrorContains(t, err, tc.mismatch)
			case tc.linked != "":
				require.NoError(t, err)
				require.NotNil(t, rv)
				assert.Equal(t, tc.linked, rv.URL)
				assert.True(t, rv.Verified)
			default:
				require.NoError(t, err)
				assert.Nil(t, rv, "what can't be told isn't linked")
			}
		})
	}
}

// A branch whose pull request the forge can't be asked for can't be told.
func TestProveCannotTellWhenTheForgeCantFindTheBranchsPR(t *testing.T) {
	t.Parallel()
	f := newFixtureOf(t, &fakeForge{findErr: errBroken}, "app")
	rv, err := f.svc.Prove(t.Context(), "7", &reviews.PRRef{Host: "forge.example", Project: "o/app", Branch: "slop-bot/t7/work"})
	require.NoError(t, err)
	assert.Nil(t, rv)
}
