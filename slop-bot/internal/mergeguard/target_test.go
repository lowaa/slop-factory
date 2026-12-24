package mergeguard_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/mergeguard"
)

func TestParsePR(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]mergeguard.PR{
		"https://github.com/o/app/pull/3":                         {Project: "o/app", Number: 3},
		"https://github.com/O/App/pull/3/files":                   {Project: "o/app", Number: 3},
		"https://gitlab.example/group/sub/app/-/merge_requests/5": {Project: "group/sub/app", Number: 5},
		"https://github.com/o/pull/pull/7":                        {Project: "o/pull", Number: 7},
	} {
		got, ok := mergeguard.ParsePR(raw)
		assert.True(t, ok, raw)
		assert.Equal(t, want, got, raw)
	}
	for _, raw := range []string{"", "3", "o/app/pull/3", "https://github.com/o/app", "https://github.com/app/pull/3", "https://github.com/o/app/pull/x"} {
		_, ok := mergeguard.ParsePR(raw)
		assert.False(t, ok, raw)
	}
}

// With no git to ask (an offline hook that found none), a merge that names
// its pull request by number has no project to hold it to.
func TestATargetWithNoGitToAsk(t *testing.T) {
	t.Parallel()
	f := mergeguard.NewClassifier(nil).Command(t.Context(), "/wt", "gh pr merge 3")
	require.NotNil(t, f)
	require.Len(t, f.Targets, 1)
	assert.Contains(t, f.Targets[0].Unknown, "no origin to tell it by")
	f = mergeguard.NewClassifier(nil).Command(t.Context(), "/wt", "gh pr merge https://github.com/o/app/pull/3")
	require.Len(t, f.Targets, 1)
	assert.Equal(t, "https://github.com/o/app/pull/3", f.Targets[0].URL, "a URL needs none")
}
