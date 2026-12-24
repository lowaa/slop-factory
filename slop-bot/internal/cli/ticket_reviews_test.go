package cli

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
)

// With no agent, and so no branch to look a review up by, a refresh finds
// nothing, and says so.
func TestRefreshReviewsOfATicketWithNone(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	require.NoError(t, os.WriteFile(h.config, []byte("user: ada\nharnesses: {claude-code: {}}\n"), 0o600))
	startDaemon(t, h)
	tk := h.ticket(t, "ticket", "create", "--title", "t")

	assert.Equal(t, "ticket "+tk.ID+" has no review found\n", h.ok(t, "ticket", "refresh-reviews", tk.ID))
	var rs []api.Review
	require.NoError(t, json.Unmarshal([]byte(h.ok(t, "ticket", "refresh-reviews", tk.ID, "--json")), &rs))
	assert.Empty(t, rs)
	assert.Equal(t, exitNoInput, h.run(t, "ticket", "refresh-reviews", "999"))
}

func TestATicketShowsItsReviews(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	require.NoError(t, writeTicket(&b, &api.Ticket{ID: "7", Title: "t", Reviews: []api.Review{
		{Repo: "app", URL: "https://forge.example/o/app/pull/34", Number: 34, State: "open"},
		{Repo: "lib", URL: "https://forge.example/o/lib/pull/3", Number: 3, State: "merged"},
	}}))
	assert.Contains(t, b.String(), "- review (app): https://forge.example/o/app/pull/34, open\n"+
		"- review (lib): https://forge.example/o/lib/pull/3, merged\n")
}

func TestTicketDecisionCommandsReportTheDaemonsRefusal(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	require.NoError(t, os.WriteFile(h.config, []byte("user: ada\nharnesses: {claude-code: {}}\n"), 0o600))
	startDaemon(t, h)
	tk := h.ticket(t, "ticket", "create", "--title", "t")

	for _, args := range [][]string{
		{"ticket", "approve", tk.ID, "--comment", "yes"},
		{"ticket", "request-changes", tk.ID},
	} {
		assert.Equal(t, 1, h.run(t, args...))
		assert.Contains(t, h.err.String(), "the team workflow is not enabled")
	}
	// Approving reads the ticket first to send the commits shown, so a
	// missing ticket is refused before the decision call.
	assert.Equal(t, exitNoInput, h.run(t, "ticket", "approve", "999"))
	assert.Contains(t, h.err.String(), "not found")
}
