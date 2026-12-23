package githubhook_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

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

func TestFromFork(t *testing.T) {
	t.Parallel()
	assert.True(t, (&githubhook.Event{Repo: "o/a", HeadRepo: "stranger/a"}).FromFork())
	assert.False(t, (&githubhook.Event{Repo: "o/a", HeadRepo: "o/a"}).FromFork())
	assert.False(t, (&githubhook.Event{Repo: "o/a"}).FromFork(), "a payload that doesn't say")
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
