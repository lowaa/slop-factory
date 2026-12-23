package cli

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/githubapi/githubtest"
)

const shareCfg = "user: ada\nharnesses: {claude-code: {}}\nrepos:\n" +
	"  - {name: app, path: /nowhere/app, project: octo/app}\n" +
	"  - {name: ledger, path: /nowhere/ledger, project: octo/ledger}\n"

func newSharing(t *testing.T) (*harness, *githubtest.GitHub) {
	t.Helper()
	h := newHarness(t)
	h.github = githubtest.New(time.Now, "octo/app")
	h.github.SetRepo("octo/ledger", githubtest.Repo{Private: true, Issues: true})
	require.NoError(t, os.WriteFile(h.config, []byte(shareCfg), 0o600))
	startDaemon(t, h)
	return h, h.github
}

func TestSharingATicketThroughTheCLI(t *testing.T) {
	t.Parallel()
	h, github := newSharing(t)
	tk := h.ticket(t, "ticket", "create", "--title", "Crash on start", "--body", "It crashes.\u200b", "--repo", "app")
	assert.Nil(t, tk.Share)

	h.deps.Stdin = strings.NewReader("no\n")
	assert.NotEqual(t, 0, h.run(t, "ticket", "share", tk.ID))
	shown := h.err.String()
	assert.Contains(t, shown, "a new issue in octo/app (anyone can read it)")
	assert.Contains(t, shown, "Title: Crash on start")
	assert.Contains(t, shown, "  | It crashes.<U+200B>", "what doesn't show is written out")
	assert.Contains(t, shown, "**Status:** Being looked into.")
	assert.Contains(t, shown, "nothing was published")
	assert.Empty(t, github.Issues("octo/app"))

	h.deps.Stdin = strings.NewReader("share\n")
	assert.Equal(t, "ticket "+tk.ID+" is shared as https://github.com/octo/app/issues/1\n", h.ok(t, "ticket", "share", tk.ID))
	require.Len(t, github.Issues("octo/app"), 1)
	assert.Equal(t, "Crash on start", github.Issues("octo/app")[0].Title)
	assert.Contains(t, h.ok(t, "ticket", "show", tk.ID), "- shared as https://github.com/octo/app/issues/1\n")
	assert.NotEqual(t, 0, h.run(t, "ticket", "share", tk.ID, "--yes"))
	assert.Contains(t, h.err.String(), "shared already")

	assert.Contains(t, h.ok(t, "ticket", "unshare", tk.ID), "ticket share "+tk.ID+" --issue 1")
	assert.Contains(t, h.ok(t, "ticket", "unshare", tk.ID), "wasn't shared")
	var res api.Shared
	require.NoError(t, json.Unmarshal([]byte(h.ok(t, "ticket", "share", tk.ID, "--issue", "1", "--yes", "--json")), &res))
	assert.Equal(t, api.Share{Project: "octo/app", Issue: 1, URL: "https://github.com/octo/app/issues/1"}, res.Share)
	require.Len(t, github.Issues("octo/app"), 1)
}

func TestATicketIsFiledAndSharedAtOnce(t *testing.T) {
	t.Parallel()
	h, github := newSharing(t)
	assert.NotEqual(t, 0, h.run(t, "ticket", "create", "--title", "one", "--share"))
	assert.Contains(t, h.err.String(), "needs --repo")
	assert.Equal(t, "[]\n", h.ok(t, "ticket", "list", "--json"), "refused before it is filed")

	h.deps.Stdin = strings.NewReader("share\n")
	assert.Contains(t, h.ok(t, "ticket", "create", "--title", "one", "--repo", "app", "--share"), "is shared as https://github.com/octo/app/issues/1")
	assert.NotEqual(t, 0, h.run(t, "ticket", "create", "--title", "two", "--repo", "ledger", "--share"))
	assert.Contains(t, h.err.String(), "is filed, but not shared")
	assert.Contains(t, h.err.String(), "--private-repo")
	assert.Len(t, github.Issues("octo/app"), 1)
	assert.Empty(t, github.Issues("octo/ledger"))

	// One JSON document, shared or not.
	h.deps.Stdin = strings.NewReader("share\n")
	tk := h.ticket(t, "ticket", "create", "--title", "three", "--repo", "app", "--share")
	require.NotNil(t, tk.Share)
	assert.Equal(t, 2, tk.Share.Issue)
	h.deps.Stdin = strings.NewReader("no\n")
	assert.NotEqual(t, 0, h.run(t, "ticket", "create", "--title", "four", "--repo", "app", "--share", "--json"))
	var filed api.Ticket
	require.NoError(t, json.Unmarshal([]byte(h.out.String()), &filed))
	assert.Equal(t, "four", filed.Title)
	assert.Nil(t, filed.Share)
}

func TestAnAgentCantShareATicket(t *testing.T) {
	t.Parallel()
	e := newE2EWithConfig(t, deleteCfg)
	s, mine := e.started()
	for _, args := range [][]string{
		{"ticket", "share", mine.ID, "--yes"}, {"ticket", "unshare", mine.ID}, {"ticket", "create", "--title", "x", "--share"},
	} {
		r := e.agentRun(s, args...)
		assert.NotEqual(t, 0, r.Code)
		assert.Contains(t, r.Stderr, "only the user may")
	}
}

func TestATicketShowsHowItsIssueIs(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	require.NoError(t, writeTicket(&b, &api.Ticket{ID: "7", Title: "t", Share: &api.Share{Project: "o/app", Elsewhere: true, Problem: "GitHub is away"}}))
	assert.Contains(t, b.String(), "- shared in o/app; its issue is still to be made (kept up to date by another machine)\n"+
		"- **the issue isn't up to date:** GitHub is away\n")
}
