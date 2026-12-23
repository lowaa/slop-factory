package daemon

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// The daemon's own sweep reaches these branches only when its timing allows,
// so this one is called directly.
func TestTheLeadSweepTellsAnOpenEpicsLeadWhatIsActive(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemonWithConfig(t, p, []byte(workflowOn))
	run(t, d, p)
	ctx := t.Context()
	row := func(title, kind, stage string, epic ident.TicketID) ident.TicketID {
		t.Helper()
		tk, err := d.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: title})
		require.NoError(t, err)
		require.NoError(t, d.state.Workflow.Upsert(ctx, &state.Workflow{TicketID: tk.ID, Kind: kind, Stage: stage, EpicID: epic}))
		return tk.ID
	}
	epic := row("epic", "epic", "", "")
	unled := row("an epic with no lead", "epic", "", "")
	active := row("active", "task", "dev_working", epic)
	finished := row("finished", "task", "done", epic)
	row("another epic's", "task", "dev_working", unled)
	_, err := d.tickets.Update(ctx, ident.UserPrincipal(), finished, &tickets.TicketChange{Status: new(tickets.StatusCancelled)})
	require.NoError(t, err)
	liveAgent(t, d, p, string(epic))

	require.NoError(t, d.sweepLeads(ctx))

	told, err := d.state.Messages.Unread(ctx, state.AgentParty("a1"))
	require.NoError(t, err)
	require.NotEmpty(t, told)
	assert.Contains(t, told[len(told)-1].Body, "epic "+string(epic)+" is still open with active tickets: #"+string(active)+" preparing/dev_working. Check")
}
