package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/testexec"
)

func TestGitHubTicketsAcrossReposThroughCLI(t *testing.T) {
	h := newHarness(t)
	dir := t.TempDir()
	testexec.WriteScript(t, filepath.Join(dir, "gh"), `#!/bin/sh
case "$5 $6" in
 "GET user") echo '{"login":"ada"}' ;;
 "GET repos/"*/issues\?*| "GET repos/"*/issues/42/dependencies/*) echo '[]' ;;
 "POST repos/a/app/issues"|"GET repos/a/app/issues/42")
 echo '{"number":42,"id":111,"repository_url":"https://api.github.com/repos/a/app","title":"first","state":"open"}' ;;
 "POST repos/b/app/issues"|"GET repos/b/app/issues/42")
 echo '{"number":42,"id":222,"repository_url":"https://api.github.com/repos/b/app","title":"second","state":"open"}' ;;
 *) echo "unexpected gh request $*" >&2; exit 1 ;;
esac
`)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GH_REPO", "unrelated/repo")
	require.NoError(t, os.WriteFile(h.config, []byte("ticketing: {system: github}\nharnesses: {claude-code: {}}\nrepos:\n"+
		"  - {name: alpha, path: "+filepath.Join(h.home, "alpha")+", project: a/app}\n"+
		"  - {name: beta, path: "+filepath.Join(h.home, "beta")+", project: b/app}\n"), 0o600))
	startDaemon(t, h)
	assert.Equal(t, exitDataErr, h.run(t, "ticket", "create", "--title", "ambiguous"))
	h.ok(t, "debt", "add", "--repo", "alpha", "untested parser")
	first := h.ticket(t, "ticket", "create", "--title", "first", "--repo", "alpha", "--repo", "beta", "--debt", "1")
	second := h.ticket(t, "ticket", "create", "--title", "second", "--repo", "beta")
	assert.Equal(t, "alpha:42", first.ID)
	assert.Equal(t, "beta:42", second.ID)
	assert.Equal(t, first.ID, h.debt(t, "debt", "show", "1").Paydown)
	assert.Empty(t, h.ticket(t, "ticket", "show", second.ID).Debt, "same issue number in another repo")
	assert.Equal(t, []string{"alpha", "beta"}, h.ticket(t, "ticket", "show", first.ID).Repos)
	assert.Equal(t, "second", h.ticket(t, "ticket", "show", second.ID).Title)
	list := h.ok(t, "ticket", "list")
	assert.Contains(t, list, first.ID)
	assert.Contains(t, list, second.ID)
}
