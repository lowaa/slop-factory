package cli

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const deleteCfg = "user: ada\nharnesses: {claude-code: {}}\n"

// A ticket others wait on: the safe setting refuses its delete and says how
// to change it; a reload that turns it off lets the delete through, which
// unblocks the waiting ticket.
func TestTicketDeleteFollowsTheSafeLinkedSettingThroughAReload(t *testing.T) {
	t.Parallel()
	e := newE2EWithConfig(t, deleteCfg)
	blocker := e.h.ticket(t, "ticket", "create", "--title", "blocker")
	waiting := e.h.ticket(t, "ticket", "create", "--title", "waiting")
	e.h.ok(t, "ticket", "block", waiting.ID, "--on", blocker.ID)

	assert.NotEqual(t, 0, e.h.run(t, "ticket", "delete", blocker.ID, "--yes"))
	refusal := e.h.err.String()
	assert.Contains(t, refusal, waiting.ID+" waits on "+blocker.ID)
	assert.Contains(t, refusal, "ticketing.safe_linked_ticket_deletion is on")
	assert.Contains(t, refusal, "`slop-bot config reload`")

	require.NoError(t, os.WriteFile(e.h.config, []byte(deleteCfg+"ticketing: {safe_linked_ticket_deletion: false}\n"), 0o600))
	assert.Contains(t, e.h.ok(t, "config", "reload"), "ticketing.safe_linked_ticket_deletion true → false")

	// Asked first: anything but "delete" keeps the ticket.
	e.h.deps.Stdin = strings.NewReader("no\n")
	assert.NotEqual(t, 0, e.h.run(t, "ticket", "delete", blocker.ID))
	assert.Contains(t, e.h.out.String(), blocker.ID+` "blocker" (`)
	assert.Contains(t, e.h.err.String(), "not confirmed")
	e.h.ok(t, "ticket", "show", blocker.ID)

	e.h.deps.Stdin = strings.NewReader("delete\n")
	assert.Contains(t, e.h.ok(t, "ticket", "delete", blocker.ID), blocker.ID+" deleted")
	assert.NotEqual(t, 0, e.h.run(t, "ticket", "show", blocker.ID))
	assert.NotContains(t, e.h.ok(t, "ticket", "show", waiting.ID), "blocked by")
}

// The verb is the user's: an agent's token is refused by the daemon.
func TestAnAgentCantDeleteATicket(t *testing.T) {
	t.Parallel()
	e := newE2EWithConfig(t, deleteCfg)
	s, mine := e.started()
	r := e.agentRun(s, "ticket", "delete", mine.ID, "--yes")
	assert.NotEqual(t, 0, r.Code)
	assert.Contains(t, r.Stderr, "only the user may")
	e.h.ok(t, "ticket", "show", mine.ID)
}
