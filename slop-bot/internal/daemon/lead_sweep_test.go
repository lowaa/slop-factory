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
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func TestTheLeadOfAnOpenEpicIsToldWhatIsActive(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemonWithConfig(t, p, []byte("user: ada\nharnesses: {claude-code: {}}\nworkflow: {enabled: true}\n"))
	run(t, d, p)
	ctx, user := t.Context(), userClient(p)
	file := func(title string, kind tickets.WorkflowKind, stage tickets.Stage, parent, epic ident.TicketID) string {
		tk, err := d.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: title})
		require.NoError(t, err)
		id := ident.TicketID(tk.ID)
		if kind == "" {
			kind = tickets.WorkflowTask
		}
		if stage == "" {
			stage = tickets.StageApproved
		}
		_, err = d.tickets.ImportWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{
			Ticket: id, Stage: stage, Ctx: tickets.WorkflowCtx{Kind: kind}, Parent: parent, Epic: epic,
		})
		require.NoError(t, err)
		return string(id)
	}
	cancel := func(id string) {
		_, err := d.agents.Flow().Change(ctx, ident.UserPrincipal(), ident.TicketID(id), &tickets.WorkflowChange{
			Event: tickets.WorkflowCancel{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}}, WithChildren: true},
		})
		require.NoError(t, err)
	}
	epic := file("epic", tickets.WorkflowEpic, tickets.StageLeadIntake, "", "")
	of := ident.TicketID(epic)
	child := file("child", tickets.WorkflowTask, tickets.StageDevWorking, of, of)
	grandchild := file("by its epic", tickets.WorkflowTask, tickets.StageInReview, "", of)
	ended := file("ended", tickets.WorkflowTask, "", of, of)
	cancel(ended)
	file("another epic's", tickets.WorkflowTask, tickets.StageDevWorking, ident.TicketID(child), "")
	file("an epic with no lead", tickets.WorkflowEpic, tickets.StageLeadIntake, "", "")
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
	assert.Contains(t, body, "#"+child+" ")
	assert.Contains(t, body, "/dev_working")
	assert.Contains(t, body, "#"+grandchild+" ")
	assert.Contains(t, body, "/in_review")
	assert.Equal(t, 2, strings.Count(body, "#"), body)

	cancel(epic)
	require.NoError(t, d.sweepLeads(ctx))
	assert.Len(t, toldLead(), 1, "an epic that has ended needs nobody")
}
