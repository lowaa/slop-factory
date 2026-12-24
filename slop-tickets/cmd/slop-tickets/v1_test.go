package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/api"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// lastV1 is the last commit on main that was built on Connect v1. Hosts are
// upgraded one at a time, the server first, so its client and server have to
// work with this build's. This test goes when api.Refuse and api.ReadDetail
// no longer carry the old ErrorDetail.
const lastV1 = "f9ade0013a43c2c3f30aa0dc640324eadaf716ca"

func TestTheLastBuildOnConnectV1(t *testing.T) {
	t.Parallel()
	old := checkout(t)
	t.Run("its server, this client", func(t *testing.T) {
		t.Parallel()
		bin := build(t, filepath.Join(old, "slop-tickets"))
		against(t, bin)
		t.Run("refuses to share", func(t *testing.T) {
			t.Parallel()
			c := newProgram(t, bin, &tickets.Config{}).client(t, "m1")
			made, err := c.Create(t.Context(), ident.UserPrincipal(), &tickets.NewTicket{Title: "x"})
			require.NoError(t, err)
			_, err = c.Update(t.Context(), ident.UserPrincipal(), made.ID, &tickets.TicketChange{Share: &tickets.Share{Project: "o/app", Machine: "m1"}})
			require.ErrorIs(t, err, api.ErrUnsupported, "rather than drop the link, which would let two machines each make an issue")
		})
	})
	t.Run("its client, this server", func(t *testing.T) {
		t.Parallel()
		dir := filepath.Join(old, "slop-tickets", "cmd", "slop-tickets")
		suite, err := os.ReadFile("against_test.go")
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "against_test.go"), suite, 0o600))
		// Its contract has releases off the feed, as this server's no longer
		// does: its client hears one as an event of a kind it doesn't know,
		// which it acts on like any (slop-bot's
		// TestAnEventOfAKindNotKnownHereIsActedOn).
		//
		// Its contract also cancels a ticket others wait on without a word
		// about them, which this server refuses (tickets.CheckDependents).
		cmd := exec.CommandContext(t.Context(), "go", "test", "-count=1", "-v", "-run", "^TestAgainst$",
			"-skip", "^TestAgainst/contract/Feed/NoOpsAndRefusalsRecordNothing$"+
				"|^TestAgainst/contract/Feed/UnblockedWhenTheLastBlockerIsDone$"+
				"|^TestAgainst/contract/Blockers/ACancelledBlockerStillBlocks$", ".")
		cmd.Dir, cmd.Env = dir, append(cmd.Environ(), serverEnv+"="+build(t, "../.."))
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", out)
		assert.Contains(t, string(out), "--- PASS: TestAgainst/a_feed_across_a_restart")
		assert.Contains(t, string(out), "--- PASS: TestAgainst/contract/")
	})
}

// checkout is slop-tickets and what it is built from, as of lastV1.
func checkout(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	command(t, "sh", "-ec", `
		cd "$(git rev-parse --show-toplevel)"
		# CI's checkout is one commit deep.
		git cat-file -e "$1^{commit}" 2> /dev/null || git fetch --quiet --depth=1 origin "$1"
		git archive --output "$2/old.tar" "$1" go.work.sum slop-tickets ticketing
		tar -x -C "$2" -f "$2/old.tar"
		cd "$2"
		go work init ./slop-tickets ./ticketing`, "sh", lastV1, dir)
	return dir
}

// build builds the slop-tickets of the module at dir.
func build(t *testing.T, dir string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "slop-tickets")
	cmd := exec.CommandContext(t.Context(), "go", "build", "-o", bin, "./cmd/slop-tickets")
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	return bin
}

func command(t *testing.T, name string, args ...string) {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), name, args...).CombinedOutput() // #nosec G204 -- the test's own script
	require.NoError(t, err, "%s", out)
}
