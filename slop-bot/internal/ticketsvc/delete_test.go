package ticketsvc_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/ticketsvc"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// waitedOn is a ticket another waits on, and the one waiting.
func (r *rig) waitedOn(t *testing.T) (blocker, waiting *tickets.Ticket) {
	t.Helper()
	blocker = r.userTicket(t, &tickets.NewTicket{Title: "blocker"})
	waiting = r.userTicket(t, &tickets.NewTicket{Title: "waiting"})
	_, err := r.svc.AddBlocker(context.Background(), ident.UserPrincipal(), waiting.ID, blocker.ID)
	require.NoError(t, err)
	return blocker, waiting
}

func (r *rig) gone(t *testing.T, id ident.TicketID) bool {
	t.Helper()
	_, _, err := r.svc.Get(context.Background(), id)
	if err != nil {
		require.ErrorIs(t, err, tickets.ErrNotFound)
	}
	return err != nil
}

func TestDeletingATicketOthersWaitOnIsRefusedWhileItsSettingIsOn(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	blocker, waiting := r.waitedOn(t)
	_, err := r.svc.Delete(context.Background(), ident.UserPrincipal(), blocker.ID)
	require.ErrorIs(t, err, tickets.ErrWaitedOn)
	assert.ErrorContains(t, err, string(waiting.ID)+" waits on "+string(blocker.ID))
	assert.ErrorContains(t, err, "ticketing.safe_linked_ticket_deletion is on")
	assert.ErrorContains(t, err, "/?view=settings")
	assert.ErrorContains(t, err, "slop-bot config reload")
	assert.False(t, r.gone(t, blocker.ID))
}

func TestDeletingATicketOthersWaitOnUnblocksThemWithItsSettingOff(t *testing.T) {
	t.Parallel()
	r := newRigWith(t, baseYAML+"ticketing: {safe_linked_ticket_deletion: false}\n")
	blocker, waiting := r.waitedOn(t)
	note, err := r.svc.Delete(context.Background(), ident.UserPrincipal(), blocker.ID)
	require.NoError(t, err)
	assert.Empty(t, note)
	assert.True(t, r.gone(t, blocker.ID))
	_, set, err := r.svc.Get(context.Background(), waiting.ID)
	require.NoError(t, err)
	assert.Empty(t, set.BlockedBy)
}

func TestDeletingAGitHubIssuesTicketIsRefusedWhileItsSettingIsOn(t *testing.T) {
	t.Parallel()
	r := newRigWith(t, baseYAML+"ticketing: {system: github}\n")
	issue := r.userTicket(t, &tickets.NewTicket{Title: "an issue"})
	_, err := r.svc.Delete(context.Background(), ident.UserPrincipal(), issue.ID)
	require.ErrorIs(t, err, ticketsvc.ErrGitHubBacked)
	assert.ErrorContains(t, err, "close the issue on GitHub")
	assert.ErrorContains(t, err, "ticketing.safe_github_backed_ticket_deletion is on")
	assert.False(t, r.gone(t, issue.ID))
}

func TestDeletingAGitHubIssuesTicketDeletesTheCopyOnlyWithItsSettingOff(t *testing.T) {
	t.Parallel()
	r := newRigWith(t, baseYAML+"ticketing: {system: github, safe_github_backed_ticket_deletion: false}\n")
	issue := r.userTicket(t, &tickets.NewTicket{Title: "an issue"})
	note, err := r.svc.Delete(context.Background(), ident.UserPrincipal(), issue.ID)
	require.NoError(t, err)
	assert.Contains(t, note, "the issue stays on GitHub")
	assert.Contains(t, note, "imports it again under the same id")
	assert.True(t, r.gone(t, issue.ID))

	// The linked setting still applies to a GitHub issue's ticket.
	blocker, _ := r.waitedOn(t)
	_, err = r.svc.Delete(context.Background(), ident.UserPrincipal(), blocker.ID)
	require.ErrorIs(t, err, tickets.ErrWaitedOn)
}

func TestOnlyTheUserDeletesAndNotUnderALiveAgent(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	tk := r.userTicket(t, &tickets.NewTicket{Title: "t"})
	_, err := r.svc.Delete(context.Background(), agentOf(tk), tk.ID)
	require.ErrorIs(t, err, tickets.ErrUserOnly)
	r.live.mu.Lock()
	r.live.live = true
	r.live.mu.Unlock()
	_, err = r.svc.Delete(context.Background(), ident.UserPrincipal(), tk.ID)
	require.ErrorIs(t, err, ticketsvc.ErrAgentLive)
	assert.False(t, r.gone(t, tk.ID))
}
