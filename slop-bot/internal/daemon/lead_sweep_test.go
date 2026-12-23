package daemon

import (
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func TestTheLeadOfAnOpenEpicIsToldWhatIsActive(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemonWithConfig(t, p, []byte("user: ada\nharnesses: {claude-code: {}}\nworkflow: {enabled: true}\n"))
	run(t, d, p)
	ctx, user := t.Context(), userClient(p)
	file := func(title string, row *state.Workflow) string {
		tk, err := control.Call(ctx, user, api.CreateTicketRoute, &api.NewTicket{Title: title, Status: "open"})
		require.NoError(t, err)
		row.TicketID = ident.TicketID(tk.ID)
		require.NoError(t, d.state.Workflow.Upsert(ctx, row))
		return tk.ID
	}
	// In the store itself, so that nobody is told of it.
	cancel := func(id string) {
		_, err := d.tickets.Update(ctx, ident.UserPrincipal(), ident.TicketID(id), &tickets.TicketChange{Status: new(tickets.StatusCancelled)})
		require.NoError(t, err)
	}
	epic := file("epic", &state.Workflow{Kind: "epic"})
	of := ident.TicketID(epic)
	child := file("child", &state.Workflow{Kind: "task", Stage: "dev_working", Parent: of})
	grandchild := file("by its epic", &state.Workflow{Kind: "task", Stage: "in_review", EpicID: of})
	ended := file("ended", &state.Workflow{Kind: "task", Parent: of})
	cancel(ended)
	file("another epic's", &state.Workflow{Kind: "task", Stage: "dev_working", Parent: ident.TicketID(child)})
	file("an epic with no lead", &state.Workflow{Kind: "epic"})
	liveAgent(t, d, p, epic)
	toldLead := func() []api.Message {
		sent, err := control.Call(ctx, user, api.InboxLogRoute, nil, control.Query(url.Values{"target": {"a1"}}))
		require.NoError(t, err)
		return slices.DeleteFunc(*sent, func(m api.Message) bool { return !strings.HasPrefix(m.Body, "Periodic sweep") })
	}

	require.NoError(t, d.sweepLeads(ctx))
	told := toldLead()
	require.Len(t, told, 1)
	body := told[0].Body
	assert.Contains(t, body, "epic "+epic+" is still open with active tickets: ")
	assert.Contains(t, body, "#"+child+" open/dev_working")
	assert.Contains(t, body, "#"+grandchild+" open/in_review")
	assert.Equal(t, 2, strings.Count(body, "#"), body)

	cancel(epic)
	require.NoError(t, d.sweepLeads(ctx))
	assert.Len(t, toldLead(), 1, "an epic that has ended needs nobody")
}
