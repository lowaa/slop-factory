package cli

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// newStateDB is a current state.db with a live agent on each of tickets.
func newStateDB(t *testing.T, path string, tickets ...ident.TicketID) *state.State {
	t.Helper()
	st, err := state.Open(t.Context(), &state.Options{Path: path, Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	for i, tk := range tickets {
		_, err := st.Agents.Create(t.Context(), &state.NewAgent{
			ID: ident.AgentID("a" + string(tk)), Ticket: tk, Harness: "claude-code", Driver: "rpc", Pool: state.PoolNormal,
			State: state.StateStarting, TokenHash: strings.Repeat(string(rune('a'+i)), 64),
		})
		require.NoError(t, err)
	}
	return st
}

func TestBranchesSaysHowEachTicketsNamesWereChosen(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	db := filepath.Join(t.TempDir(), "state.db")
	st := newStateDB(t, db, "1", "2", "3")
	// Ticket 1 has no names yet.
	_, err := st.TicketBranches.ChooseNames(t.Context(), "2", "")
	require.NoError(t, err)
	_, err = st.TicketBranches.ChooseNames(t.Context(), "3", "sab12cd34ef")
	require.NoError(t, err)

	require.Equal(t, 0, h.run(t, "branches", "--state-db", db), h.err.String())
	assert.Equal(t, "ticket 1\n  names: not chosen yet\n"+
		"ticket 2\n  names: slop-bot/t2/ (from before store ids: the ticket server had no store id)\n"+
		"ticket 3\n  names: slop-bot/sab12cd34ef/t3/ (store sab12cd34ef)\n"+
		"no dropped links\n", h.out.String())
}

func TestBranchesListsWhatCheckingLinksJudgedAndWhatWasDropped(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	db := filepath.Join(t.TempDir(), "state.db")
	st := newStateDB(t, db, "5")
	const unsure, gone = "https://github.com/o/app/pull/1", "https://github.com/o/app/pull/2"
	require.NoError(t, st.Reviews.Put(t.Context(), &state.Review{Ticket: "5", Repo: "app", URL: unsure, Number: 1, State: "open", Branch: "b"}))
	dropped := &state.Review{Ticket: "6", Repo: "app", URL: gone, Number: 2, State: "open", Branch: "slop-bot/t6/x"}
	require.NoError(t, st.Reviews.Put(t.Context(), dropped))
	ok, err := st.Reviews.Drop(t.Context(), dropped, "it merges none of ticket 6's branches")
	require.NoError(t, err)
	require.True(t, ok)

	require.Equal(t, 0, h.run(t, "branches", "--state-db", db, "--check-links"), h.err.String())
	out := h.out.String()
	assert.Contains(t, out, "links made before store ids, judged now:\n  ticket 5  "+unsure+"  kept unverified: the repo's forge couldn't be told")
	assert.Contains(t, out, "dropped links:\n  ticket 6  "+gone+"  (slop-bot/t6/x)  it merges none of ticket 6's branches\n")

	require.Equal(t, 0, h.run(t, "branches", "5", "--state-db", db), h.err.String())
	assert.NotContains(t, h.out.String(), gone, "another ticket's dropped link isn't this one's")
}

func TestBranchesReadsThisHostsStateDBByDefault(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	newStateDB(t, filepath.Join(h.home, ".local", "state", "slop-bot", "state.db"), "9")
	require.Equal(t, 0, h.run(t, "branches"), h.err.String())
	assert.Equal(t, "ticket 9\n  names: not chosen yet\nno dropped links\n", h.out.String())
}

func TestBranchesWithNoLiveTicketsSaysSo(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	db := filepath.Join(t.TempDir(), "state.db")
	newStateDB(t, db)
	require.Equal(t, 0, h.run(t, "branches", "--state-db", db), h.err.String())
	assert.Equal(t, "no live tickets\nno dropped links\n", h.out.String())
}

func TestBranchesIsRefusedToAnAgent(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.deps.Token = "an-agents"
	db := filepath.Join(t.TempDir(), "state.db")
	newStateDB(t, db)
	assert.Equal(t, exitNoPerm, h.run(t, "branches", "--state-db", db))
	assert.Contains(t, h.err.String(), "only the user may read state.db")
}

func TestBranchesRefusesAFileThatIsNoDatabase(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	notDB := filepath.Join(t.TempDir(), "state.db")
	require.NoError(t, os.WriteFile(notDB, []byte("this is not sqlite, and is longer than a header"), 0o600))
	assert.NotEqual(t, 0, h.run(t, "branches", "--state-db", notDB), "a file that isn't a database is no report")
	assert.NotEmpty(t, h.err.String())
}
