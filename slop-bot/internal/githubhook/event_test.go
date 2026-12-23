package githubhook_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/githubhook"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

func TestIsPullTakesOnlyTheExactPullRequest(t *testing.T) {
	t.Parallel()
	ev := &githubhook.Event{Repo: "owner/app", PRNumber: "1", HTMLURL: "https://github.com/owner/app/pull/1"}
	for url, want := range map[string]bool{
		"https://github.com/owner/app/pull/1":           true,
		"https://github.com/Owner/App/pull/1/":          true,
		"https://github.com/owner/app/pull/1/files":     true,
		"https://github.com/owner/app/pull/1?w=1#diff":  true,
		" https://github.com/owner/app/pull/1\n":        true,
		"https://github.com/owner/app/pull/12":          false,
		"https://github.com/owner/app/pull/":            false,
		"https://github.com/owner/app/issues/1":         false,
		"https://github.com/owner/app-two/pull/1":       false,
		"https://github.com/owner/ap/pull/1":            false,
		"https://github.com/other/app/pull/1":           false,
		"https://github.com/x/owner/app/pull/1":         false,
		"https://github.com/":                           false,
		"owner/app/pull/1":                              false,
		"":                                              false,
		"https://github.com/%zz/owner/app/pull/1":       false,
		"https://example.test/a/b?x=/owner/app/pull/1/": false,
	} {
		assert.Equal(t, want, ev.IsPull(url), "%q", url)
	}
	assert.False(t, (&githubhook.Event{Repo: "owner/app"}).IsPull("https://github.com/owner/app/pull/"), "an event about no PR")
}

func TestFromMember(t *testing.T) {
	t.Parallel()
	for association, want := range map[string]bool{
		"OWNER": true, "MEMBER": true, "COLLABORATOR": true,
		"CONTRIBUTOR": false, "FIRST_TIME_CONTRIBUTOR": false, "NONE": false, "": false,
	} {
		assert.Equal(t, want, (&githubhook.Event{Association: association}).FromMember(), "%q", association)
	}
}

func TestOnBranch(t *testing.T) {
	t.Parallel()
	assert.True(t, (&githubhook.Event{Repo: "o/a", HeadRepo: "o/a", Branch: "b"}).OnBranch("b"))
	assert.False(t, (&githubhook.Event{Repo: "o/a", HeadRepo: "o/a", Branch: "b"}).OnBranch("bc"))
	assert.False(t, (&githubhook.Event{Repo: "o/a", HeadRepo: "o/a"}).OnBranch(""))
	assert.False(t, (&githubhook.Event{Repo: "o/a", HeadRepo: "stranger/a", Branch: "b"}).OnBranch("b"))
	assert.False(t, (&githubhook.Event{Repo: "o/a", Branch: "b"}).OnBranch("b"), "a payload that doesn't say whose")
}

// The same commit can have pull requests in a fork too, and a fork's own
// commit lists none.
func TestACheckRunNamesItsRepositorysPullRequest(t *testing.T) {
	t.Parallel()
	pr := func(repo string, n int) map[string]any {
		return map[string]any{"number": n, "url": fmt.Sprintf("https://api.github.com/repos/%s/pulls/%d", repo, n)}
	}
	for want, prs := range map[string][]any{"12": {pr("stranger/app", 3), pr("Owner/App", 12)}, "": {pr("stranger/app", 3)}} {
		h, rec := newRecordingHandler(t, githubhook.Options{})
		post(t, h, "check_run", "d", map[string]any{
			"action": "completed", "repository": map[string]any{"full_name": "owner/app"},
			"check_run": map[string]any{"name": "build", "pull_requests": prs, "check_suite": map[string]any{"head_branch": "b"}},
		}, "")
		require.Len(t, rec.got(), 1)
		assert.Equal(t, want, rec.got()[0].PRNumber)
	}
}

func TestMarkedBy(t *testing.T) {
	t.Parallel()
	mark := githubhook.Marker("t1-ab")
	for text, want := range map[string]ident.AgentID{
		"Done.\n\n" + mark:             "t1-ab",
		"Done. " + mark + "\r\n":       "t1-ab",
		mark:                           "t1-ab",
		"Done.":                        "",
		"":                             "",
		"> Done.\n> " + mark:           "",
		"> " + mark + "\n\nI disagree": "",
		mark + "\nand more":            "",
	} {
		assert.Equal(t, want, githubhook.MarkedBy(text), "%q", text)
	}
}
