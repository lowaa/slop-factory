package daemon

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/sqlitex/sqlitextest"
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
		return slices.DeleteFunc(*sent, func(m api.Message) bool { return !strings.HasPrefix(m.Body, state.LeadSweepPrefix) })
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

func TestRepeatedLeadSweepsCoalesceInPlaceBetweenRealMessages(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemonWithConfig(t, p, []byte("user: ada\nharnesses: {claude-code: {}}\nworkflow: {enabled: true}\n"))
	run(t, d, p)
	ctx, user := t.Context(), userClient(p)
	file := func(title string, stage tickets.Stage, parent, epic ident.TicketID) ident.TicketID {
		tk, err := d.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: title})
		require.NoError(t, err)
		id := ident.TicketID(tk.ID)
		_, err = d.tickets.ImportWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{
			Ticket: id, Stage: stage, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}, Parent: parent, Epic: epic,
		})
		require.NoError(t, err)
		return id
	}
	epicRow, err := d.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "epic"})
	require.NoError(t, err)
	epic := ident.TicketID(epicRow.ID)
	_, err = d.tickets.ImportWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{
		Ticket: epic, Stage: tickets.StageLeadIntake, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic},
	})
	require.NoError(t, err)
	firstChild := file("first child", tickets.StageDevWorking, epic, epic)
	liveAgent(t, d, p, string(epic))

	pending := func() []state.Message {
		msgs, err := d.state.Messages.Pending(ctx, state.AgentParty("a1"))
		require.NoError(t, err)
		return msgs
	}
	sweeps := func(msgs []state.Message) []string {
		var out []string
		for i := range msgs {
			if state.IsLeadSweep(&msgs[i]) {
				out = append(out, msgs[i].Body)
			}
		}
		return out
	}
	real := func(text string) {
		_, err := control.Call(ctx, user, api.TellRoute, &api.Tell{To: "a1", Text: text})
		require.NoError(t, err)
	}

	require.NoError(t, d.sweepLeads(ctx))
	firstSweep := sweeps(pending())
	require.Len(t, firstSweep, 1)
	assert.Contains(t, firstSweep[0], "#"+string(firstChild)+" ")

	real("Periodic sweep of the backlog, please")
	secondChild := file("second child", tickets.StageInReview, epic, epic)
	require.NoError(t, d.sweepLeads(ctx))
	msgs := pending()
	require.Len(t, msgs, 2, "the second sweep replaces the queued one rather than adding a row")
	secondSweep := sweeps(msgs)
	require.Len(t, secondSweep, 1)
	assert.NotEqual(t, firstSweep[0], secondSweep[0], "new active child changes the sweep text")
	assert.Contains(t, secondSweep[0], "#"+string(firstChild)+" ")
	assert.Contains(t, secondSweep[0], "#"+string(secondChild)+" ")
	assert.Equal(t, []string{secondSweep[0], "Periodic sweep of the backlog, please"}, []string{msgs[0].Body, msgs[1].Body})
	assert.True(t, state.IsLeadSweep(&msgs[0]), "the coalesced sweep keeps its place before the real message")

	real("second real")
	_, err = d.agents.Flow().Change(ctx, ident.UserPrincipal(), firstChild, &tickets.WorkflowChange{
		Event: tickets.WorkflowCancel{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}}, WithChildren: true},
	})
	require.NoError(t, err)
	require.NoError(t, d.sweepLeads(ctx))
	msgs = pending()
	require.Len(t, msgs, 3, "still one sweep alongside the real messages")
	thirdSweep := sweeps(msgs)
	require.Len(t, thirdSweep, 1)
	assert.NotEqual(t, secondSweep[0], thirdSweep[0], "cancelled child changes the sweep text")
	assert.NotContains(t, thirdSweep[0], "#"+string(firstChild)+" ")
	assert.Contains(t, thirdSweep[0], "#"+string(secondChild)+" ")
	assert.Equal(t, []string{thirdSweep[0], "Periodic sweep of the backlog, please", "second real"}, bodies(msgs))
}

func bodies(msgs []state.Message) []string {
	out := make([]string, len(msgs))
	for i, m := range msgs {
		out[i] = m.Body
	}
	return out
}

func TestTheLeadSweepDoesNotAnswerTheLeadsOpenAsk(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemonWithConfig(t, p, []byte("user: ada\nharnesses: {claude-code: {}}\nworkflow: {enabled: true}\n"))
	run(t, d, p)
	ctx, user := t.Context(), userClient(p)
	tk, err := d.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "epic"})
	require.NoError(t, err)
	epic := ident.TicketID(tk.ID)
	_, err = d.tickets.ImportWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{
		Ticket: epic, Stage: tickets.StageLeadIntake, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic},
	})
	require.NoError(t, err)
	child, err := d.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "child"})
	require.NoError(t, err)
	_, err = d.tickets.ImportWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{
		Ticket: ident.TicketID(child.ID), Stage: tickets.StageDevWorking,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}, Parent: epic, Epic: epic,
	})
	require.NoError(t, err)
	liveAgent(t, d, p, string(epic))
	_, err = d.state.Messages.Ask(ctx, &state.NewAsk{From: "a1", Question: "CSV or XLSX?"})
	require.NoError(t, err)
	openAsks := func() int {
		asks, err := d.state.Messages.OpenAsksFrom(ctx, "a1")
		require.NoError(t, err)
		return len(asks)
	}
	require.Equal(t, 1, openAsks())

	require.NoError(t, d.sweepLeads(ctx))
	assert.Equal(t, 1, openAsks(), "the sweep does not answer the lead's question")
	log, err := d.state.Messages.Log(ctx, &state.LogQuery{Party: state.AgentParty("a1"), Limit: 100})
	require.NoError(t, err)
	answers, sweep := 0, false
	for _, msg := range log {
		if msg.Kind == state.KindAnswer {
			answers++
		}
		if state.IsLeadSweep(&msg) {
			sweep = true
		}
	}
	assert.Zero(t, answers, "no answer message is recorded for the sweep")
	assert.True(t, sweep, "the sweep notice still reaches the lead")

	_, err = control.Call(ctx, user, api.TellRoute, &api.Tell{To: "a1", Text: "use the new schema"})
	require.NoError(t, err)
	assert.Zero(t, openAsks(), "a genuine user tell answers it")
}

func legacyLeadSweepBody(epic string, active ...string) string {
	body := fmt.Sprintf("%s (every %s): epic %s is still open", state.LeadSweepPrefix, leadSweepEvery, epic)
	if len(active) > 0 {
		body += " with active tickets: " + strings.Join(active, ", ")
	}
	return body + ". Check whether anything is unexpectedly stuck (waiting on a human, an unmerged PR, a failed step) and progress it; leave deliberate waits alone."
}

func newDaemonWithLogs(t *testing.T, p *paths.Paths, logs *bytes.Buffer) *Daemon {
	t.Helper()
	cfg, err := config.Parse([]byte("user: ada\nharnesses: {claude-code: {}}\nworkflow: {enabled: true}\n"), p.Config.Path, t.TempDir())
	require.NoError(t, err)
	fixed := time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)
	d, err := New(&Options{
		Config: cfg, Paths: p, Logger: slog.New(slog.NewTextHandler(logs, nil)), Clock: clock.Func(func() time.Time { return fixed }),
		TmuxSocket: testSocket(t),
	})
	require.NoError(t, err)
	return d
}

func TestDaemonStartupCompactsPiledLeadSweepsOnce(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	ctx := context.Background()
	latestBody := legacyLeadSweepBody("7", "#8 in_progress/dev_working", "#9 in_review/in_review")
	var beforeID, firstID, middleID, afterID, onlyID, deliveredID int64
	st, err := state.Open(ctx, &state.Options{Path: p.StateDB(), Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{}})
	require.NoError(t, err)
	enq := func(n *state.NewMessage) *state.Message {
		t.Helper()
		m, err := st.Messages.Enqueue(ctx, n)
		require.NoError(t, err)
		return m
	}
	legacy := func(to state.Party, epic string, active ...string) *state.NewMessage {
		return &state.NewMessage{From: state.UserParty, To: to, Kind: state.KindTell, Body: legacyLeadSweepBody(epic, active...)}
	}
	beforeID = enq(&state.NewMessage{From: state.UserParty, To: "a1", Kind: state.KindTell, Body: "real before"}).ID
	firstID = enq(legacy("a1", "7")).ID
	middleID = enq(&state.NewMessage{From: state.UserParty, To: "a1", Kind: state.KindTell, Body: "real middle"}).ID
	enq(legacy("a1", "7", "#8 in_progress/dev_working"))
	enq(&state.NewMessage{From: state.UserParty, To: "a1", Kind: state.KindTell, Body: latestBody})
	afterID = enq(&state.NewMessage{From: state.UserParty, To: "a1", Kind: state.KindTell, Body: "real after"}).ID
	onlyID = enq(legacy("a2", "9")).ID
	deliveredID = enq(legacy("a1", "7")).ID
	require.NoError(t, st.Messages.MarkDelivered(ctx, deliveredID, state.DeliveryInbox))
	require.NoError(t, st.Close())

	var logs bytes.Buffer
	d := newDaemonWithLogs(t, p, &logs)
	stop := run(t, d, p)
	pending, err := d.state.Messages.Pending(ctx, state.AgentParty("a1"))
	require.NoError(t, err)
	assert.Equal(t, []int64{beforeID, firstID, middleID, afterID}, messageIDsOf(pending))
	assert.Equal(t, []string{"real before", latestBody, "real middle", "real after"}, bodies(pending))
	assert.Equal(t, state.KindSystem, pending[1].Kind)
	assert.True(t, state.IsLeadSweep(&pending[1]))

	pending, err = d.state.Messages.Pending(ctx, state.AgentParty("a2"))
	require.NoError(t, err)
	require.Len(t, pending, 1)
	assert.Equal(t, onlyID, pending[0].ID)
	assert.Equal(t, legacyLeadSweepBody("9"), pending[0].Body)
	assert.Equal(t, state.KindSystem, pending[0].Kind)

	log, err := d.state.Messages.Log(ctx, &state.LogQuery{Party: state.AgentParty("a1"), Limit: 100})
	require.NoError(t, err)
	foundDelivered := false
	for _, m := range log {
		if m.ID == deliveredID {
			foundDelivered = true
			assert.Equal(t, state.StatusDelivered, m.Status)
			assert.Equal(t, legacyLeadSweepBody("7"), m.Body)
		}
	}
	assert.True(t, foundDelivered, "delivered sweep history is untouched")

	logged := logs.String()
	assert.Contains(t, logged, "compacted piled lead sweep notices")
	assert.Contains(t, logged, "lead=a1")
	assert.Contains(t, logged, "kept_id=", "logs what it kept")
	assert.Contains(t, logged, "removed=2")
	assert.Contains(t, logged, "lead=a2")

	require.NoError(t, stop())
	logs.Reset()
	d2 := newDaemonWithLogs(t, p, &logs)
	run(t, d2, p)
	assert.NotContains(t, logs.String(), "compacted piled lead sweep notices", "a clean restart has nothing to clear")
	pending, err = d2.state.Messages.Pending(ctx, state.AgentParty("a1"))
	require.NoError(t, err)
	assert.Equal(t, []int64{beforeID, firstID, middleID, afterID}, messageIDsOf(pending))

	for range 2 {
		_, err = d2.state.Messages.Enqueue(ctx, &state.NewMessage{
			From: state.UserParty, To: "a3", Kind: state.KindTell, Body: legacyLeadSweepBody("11"),
		})
		require.NoError(t, err)
	}
	require.NoError(t, d2.sweepLeads(ctx))
	pending, err = d2.state.Messages.Pending(ctx, state.AgentParty("a3"))
	require.NoError(t, err)
	assert.Len(t, pending, 2, "the cleanup runs at startup, not on every sweep")
}

func TestDaemonStartupFailsWhenLeadSweepCleanupFails(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	ctx := context.Background()
	db, err := sqlitex.Open(ctx, &sqlitex.Options{Path: p.StateDB(), Migrations: state.Migrations(), Logger: slog.New(slog.DiscardHandler)})
	require.NoError(t, err)
	require.NoError(t, sqlitextest.Exec(t, db, "DROP TABLE messages"))
	require.NoError(t, db.Close())

	err = newDaemon(t, p).Run(context.Background())
	require.Error(t, err)
	assert.ErrorContains(t, err, "daemon: compacting piled lead sweeps at startup")
	assert.ErrorContains(t, err, "state: listing queued lead sweeps")
	assert.ErrorContains(t, err, "no such table: messages")
}

func messageIDsOf(msgs []state.Message) []int64 {
	out := make([]int64, len(msgs))
	for i, m := range msgs {
		out[i] = m.ID
	}
	return out
}

// Lead-filed children waiting for the user to accept them (autonomy off) are
// a deliberate wait: sweeping the epic must not nudge the lead.
func TestLeadFiledChildrenWaitingForTheUserDoNotNudgeTheLead(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemonWithConfig(t, p, []byte("user: ada\nharnesses: {claude-code: {}}\nworkflow: {enabled: true}\n"))
	run(t, d, p)
	ctx := t.Context()
	tk, err := d.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "epic"})
	require.NoError(t, err)
	epic := ident.TicketID(tk.ID)
	_, err = d.tickets.ImportWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{
		Ticket: epic, Stage: tickets.StageLeadIntake, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic},
	})
	require.NoError(t, err)
	liveAgent(t, d, p, string(epic))
	waiting, err := d.tickets.Create(ctx, ident.AgentPrincipal("a1", epic), &tickets.NewTicket{Title: "waiting",
		Workflow: &tickets.Workflow{Stage: tickets.StageDevReady, Parent: epic, Epic: epic,
			Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}}})
	require.NoError(t, err)
	require.Empty(t, waiting.AssigneeID)

	sweeps := func() []state.Message {
		msgs, err := d.state.Messages.Pending(ctx, state.AgentParty("a1"))
		require.NoError(t, err)
		var out []state.Message
		for _, msg := range msgs {
			if state.IsLeadSweep(&msg) {
				out = append(out, msg)
			}
		}
		return out
	}
	require.NoError(t, d.sweepLeads(ctx))
	assert.Empty(t, sweeps(), "the sweep leaves a lead waiting on the user alone")

	// Once another child is actually active, the sweep names only that one.
	active, err := d.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "active",
		Workflow: &tickets.Workflow{Stage: tickets.StageDevReady, Parent: epic, Epic: epic,
			Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}}})
	require.NoError(t, err)
	require.NoError(t, d.sweepLeads(ctx))
	got := sweeps()
	require.Len(t, got, 1)
	assert.Contains(t, got[0].Body, "#"+active.ID)
	assert.NotContains(t, got[0].Body, "#"+waiting.ID, "a waiting lead filing is not active work")
}
