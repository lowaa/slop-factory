package daemon

import (
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/testwait"
	pb "github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func (b *browser) detail(t *testing.T, id string) *pb.GetTicketResponse {
	t.Helper()
	resp, err := b.GetTicket(t.Context(), connect.NewRequest(&pb.GetTicketRequest{Id: id}))
	require.NoError(t, err)
	return resp.Msg
}

func TestWebRetry(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	p := testPaths(t)
	b := openBrowser(t, p)
	first := b.file(t, &api.NewTicket{Title: "dependency"})
	in := &pb.CreateTicketRequest{RequestId: "create", Title: "review", Body: "details", Status: "open", Repos: []string{"demo"}, Spec: &pb.Spec{Harness: "codex", Model: "sample", Effort: "high"}, AutoMerge: true, Background: true, BlockedOn: []string{first}, Assign: true}
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			out, err := b.CreateTicket(ctx, connect.NewRequest(in))
			if assert.NoError(t, err) {
				assert.Equal(t, "2", out.Msg.Id)
			}
		})
	}
	wg.Wait()
	comment := &pb.CommentTicketRequest{RequestId: "comment", Id: "2", Body: "notes"}
	posted, err := b.CommentTicket(ctx, connect.NewRequest(comment))
	require.NoError(t, err)
	require.NoError(t, b.stop())
	b = openBrowser(t, p)
	out, err := b.CreateTicket(ctx, connect.NewRequest(in))
	require.NoError(t, err)
	require.Equal(t, "2", out.Msg.Id)
	retry, err := b.CommentTicket(ctx, connect.NewRequest(comment))
	require.NoError(t, err)
	assert.Equal(t, posted.Msg.Id, retry.Msg.Id)
	in.Title = "different"
	_, err = b.CreateTicket(ctx, connect.NewRequest(in))
	assert.Equal(t, connect.CodeAborted, connect.CodeOf(err))
	assert.Len(t, b.dashboard(t).Queue, 2)
	cli, err := control.Call(ctx, b.cli, api.GetTicketRoute, &api.None{}, control.Params("2"))
	require.NoError(t, err)
	assert.True(t, cli.AutoMerge && cli.Background)
	assert.Equal(t, "review", cli.Title)
	assert.Equal(t, "sample", cli.Agent.Model)
	assert.Equal(t, "high", cli.Agent.Effort)
	assert.NotEmpty(t, cli.Assignee)
	require.Len(t, cli.BlockedBy, 1)
	assert.Equal(t, first, cli.BlockedBy[0].ID)
	count := 0
	for _, c := range cli.Comments {
		if c.Body == "notes" {
			count++
		}
	}
	assert.Equal(t, 1, count)
}

func TestWebEdits(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	b := openBrowser(t, testPaths(t))
	first := b.file(t, &api.NewTicket{Title: "one"})
	id := b.file(t, &api.NewTicket{Title: "two"})
	version := b.detail(t, id).Ticket.Version
	require.NotEmpty(t, version)
	request := &pb.EditTicketRequest{Id: id, Version: version, Title: new("edited"), Body: new("details"), Status: new("open"), Repos: &pb.Repositories{Names: []string{"demo"}}, Spec: &pb.Spec{Harness: "codex"}, AutoMerge: new(true), Background: new(true), Needs: &pb.Needs{Labels: []string{"gpu"}}}
	_, err := b.EditTicket(ctx, connect.NewRequest(request))
	require.NoError(t, err)
	detail := b.detail(t, id)
	assert.Equal(t, "edited", detail.Ticket.Title)
	assert.Equal(t, "details", detail.Body)
	assert.Equal(t, "open", detail.Ticket.Status)
	assert.Equal(t, "codex", detail.Ticket.Spec.Harness)
	assert.True(t, detail.Ticket.AutoMerge && detail.Ticket.Background)
	assert.Equal(t, []string{"gpu"}, detail.Ticket.Needs)
	_, err = b.AssignTicket(ctx, connect.NewRequest(&pb.AssignTicketRequest{Id: id, Version: version, Assignee: "other"}))
	assert.Equal(t, connect.CodeAborted, connect.CodeOf(err))
	_, err = b.AssignTicket(ctx, connect.NewRequest(&pb.AssignTicketRequest{Id: id, Version: detail.Ticket.Version, Assignee: "other"}))
	require.NoError(t, err)
	assert.Equal(t, "other", b.detail(t, id).Ticket.Assignee)
	request.Version = b.detail(t, id).Ticket.Version
	_, err = control.Call(ctx, b.cli, api.UpdateTicketRoute, &api.TicketChange{Title: new("CLI")}, control.Params(id))
	require.NoError(t, err)
	_, err = b.EditTicket(ctx, connect.NewRequest(request))
	assert.Equal(t, connect.CodeAborted, connect.CodeOf(err))
	assert.Equal(t, "CLI", b.detail(t, id).Ticket.Title)
	edge := &pb.ChangeBlockerRequest{Id: id, Blocker: first}
	_, err = b.ChangeBlocker(ctx, connect.NewRequest(edge))
	require.NoError(t, err)
	_, err = b.ChangeBlocker(ctx, connect.NewRequest(&pb.ChangeBlockerRequest{Id: first, Blocker: id}))
	require.ErrorContains(t, err, "cycle")
	edge.Remove = true
	_, err = b.ChangeBlocker(ctx, connect.NewRequest(edge))
	require.NoError(t, err)
	assert.Empty(t, b.detail(t, id).AllBlockers)
}

func TestWebPutsAFilingOff(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	b := openBrowser(t, testPaths(t))
	own := b.file(t, &api.NewTicket{Title: "the user's own"})
	filed, err := b.d.tickets.Create(ctx, ident.AgentPrincipal("a1", ident.TicketID(own)), &tickets.NewTicket{Title: "follow-up"})
	require.NoError(t, err)
	id := string(filed.ID)
	putOff := func(id string, off *pb.PutOff) error {
		_, err := b.EditTicket(ctx, connect.NewRequest(&pb.EditTicketRequest{Id: id, Version: b.detail(t, id).Ticket.Version, PutOff: off}))
		return err
	}
	before := b.dashboard(t).Attention.Count
	require.NoError(t, putOff(id, &pb.PutOff{On: true, Reason: "after the release"}))
	dash := b.dashboard(t)
	assert.Equal(t, before-1, dash.Attention.Count)
	require.Len(t, dash.Attention.PutOff, 1)
	assert.Equal(t, "put_off", dash.Attention.PutOff[0].Kind)
	assert.Equal(t, id, dash.Attention.PutOff[0].Ticket)
	ticket := b.detail(t, id).Ticket
	assert.True(t, ticket.PutOff)
	assert.Equal(t, "after the release", ticket.PutOffReason)

	require.NoError(t, putOff(id, &pb.PutOff{}))
	assert.False(t, b.detail(t, id).Ticket.PutOff)
	assert.Equal(t, before, b.dashboard(t).Attention.Count)

	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(putOff(own, &pb.PutOff{On: true})), "not an agent's filing")
}

func TestWebRefusals(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	b := openBrowser(t, testPaths(t))
	_, err := b.CreateTicket(ctx, connect.NewRequest(&pb.CreateTicketRequest{RequestId: "bad", Title: "example", Spec: &pb.Spec{Harness: "canary"}}))
	require.ErrorContains(t, err, "unavailable")
	assert.NotContains(t, err.Error(), "canary")
	_, err = b.CreateTicket(ctx, connect.NewRequest(&pb.CreateTicketRequest{RequestId: "bad", Title: "example", Spec: &pb.Spec{Harness: "canary"}}))
	require.ErrorContains(t, err, "unconfirmed")
	assert.Equal(t, connect.CodeAlreadyExists, connect.CodeOf(err))
	_, err = b.CreateTicket(ctx, connect.NewRequest(&pb.CreateTicketRequest{Title: "no key"}))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	_, err = b.CommentTicket(ctx, connect.NewRequest(&pb.CommentTicketRequest{RequestId: "missing", Id: "missing", Body: "notes"}))
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
	id := b.file(t, &api.NewTicket{Title: "test"})
	_, err = b.AssignTicket(ctx, connect.NewRequest(&pb.AssignTicketRequest{Id: id, Assignee: "me"}))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	_, err = control.Call(ctx, b.cli, api.UpdateTicketRoute, &api.TicketChange{Status: new("discussion")}, control.Params(id))
	require.NoError(t, err)
	d := b.detail(t, id)
	assert.Empty(t, d.Transitions)
	_, err = b.EditTicket(ctx, connect.NewRequest(&pb.EditTicketRequest{Id: id, Version: d.Ticket.Version, Status: new("open")}))
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	_, err = b.EditTicket(ctx, connect.NewRequest(&pb.EditTicketRequest{Id: id, Version: d.Ticket.Version, Spec: &pb.Spec{Harness: "absent"}}))
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	_, err = b.EditTicket(ctx, connect.NewRequest(&pb.EditTicketRequest{Id: id, Version: d.Ticket.Version, Spec: &pb.Spec{Harness: "claude-code", Effort: "absent"}}))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	assert.Equal(t, "discussion", b.detail(t, id).Ticket.Status)
}

func TestWebConcurrency(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	b := openBrowser(t, testPaths(t))
	current := func() *pb.ConcurrencySetting {
		settings := b.dashboard(t).Concurrency
		require.Len(t, settings, 3)
		require.Equal(t, config.KeyMaxActive, settings[0].Key)
		return settings[0]
	}
	before := current()
	change := &pb.ChangeConcurrencyRequest{Expected: before, Value: new(int32(2))}
	_, err := b.ChangeConcurrency(ctx, connect.NewRequest(change))
	require.NoError(t, err)
	assert.Equal(t, "override", current().Source)
	_, err = control.Call(ctx, b.cli, api.SetConcurrencyRoute, &api.ConcurrencySet{Set: map[string]int{config.KeyMaxActive: 3}})
	require.NoError(t, err)
	_, err = b.ChangeConcurrency(ctx, connect.NewRequest(change))
	assert.Equal(t, connect.CodeAborted, connect.CodeOf(err))
	assert.Equal(t, "3", current().Value)
	change.Expected = current()
	change.Value = nil
	_, err = b.ChangeConcurrency(ctx, connect.NewRequest(change))
	require.NoError(t, err)
	assert.Equal(t, before.Value, current().Value)
	_, err = b.ChangeConcurrency(ctx, connect.NewRequest(&pb.ChangeConcurrencyRequest{Expected: &pb.ConcurrencySetting{Key: "private"}}))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
}

func TestWebHandover(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	b := openBrowser(t, p)
	require.NoError(t, b.d.state.Settings.SetHarnessLimit(t.Context(), &state.HarnessLimit{Harness: "codex", UsedPercent: 100, ReportedAt: b.d.opts.Clock.Now()}))
	require.NoError(t, b.stop())
	b = openBrowser(t, p)
	ctx := testwait.Context(t, "the handover's steps")
	require.True(t, b.dashboard(t).Limits[0].Held)
	id := b.file(t, &api.NewTicket{Title: "running", Status: "preparing", Assign: true})
	session, err := b.ctl.Next(ctx)
	require.NoError(t, err)
	_, err = session.Await(ctx, fake.RepUser)
	require.NoError(t, err)
	d := b.detail(t, id)
	require.Len(t, d.Agents, 1)
	_, err = b.EditTicket(ctx, connect.NewRequest(&pb.EditTicketRequest{Id: id, Version: d.Ticket.Version, Spec: &pb.Spec{Harness: "codex"}}))
	require.ErrorContains(t, err, "handover")
	move := &pb.MoveTicketRequest{Id: id, Version: d.Ticket.Version, Agent: "stale", Spec: &pb.Spec{Harness: "codex"}}
	_, err = b.MoveTicket(ctx, connect.NewRequest(move))
	require.ErrorContains(t, err, "cannot hand over")
	move.Agent = d.Agents[0].Id
	// The session has its brief before the agent's start settles, and until
	// then a move is refused.
	for {
		_, err = b.MoveTicket(ctx, connect.NewRequest(move))
		if err == nil || !strings.Contains(err.Error(), "cannot hand over") {
			break
		}
	}
	require.ErrorContains(t, err, "Plan limits")
	move.Spec = &pb.Spec{Harness: "claude-code", Model: "replacement"}
	move.Version = "stale"
	_, err = b.MoveTicket(ctx, connect.NewRequest(move))
	require.Equal(t, connect.CodeAborted, connect.CodeOf(err))
	move.Version = d.Ticket.Version
	_, err = b.MoveTicket(ctx, connect.NewRequest(move))
	require.NoError(t, err)
	assert.Equal(t, "replacement", b.detail(t, id).Ticket.Spec.Model)
}

func TestWebDeletionSafety(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	b := openBrowser(t, testPaths(t))
	current := func() *pb.DeletionSetting {
		got := b.dashboard(t).Deletion
		require.Len(t, got, 2)
		require.Equal(t, config.KeySafeLinkedDeletion, got[0].Key)
		assert.Equal(t, config.KeySafeGitHubDeletion, got[1].Key)
		return got[0]
	}
	before := current()
	assert.True(t, before.On)
	assert.Equal(t, "default", before.Source)
	change := &pb.ChangeDeletionSafetyRequest{Expected: before, On: new(false)}
	_, err := b.ChangeDeletionSafety(ctx, connect.NewRequest(change))
	require.NoError(t, err)
	now := current()
	assert.False(t, now.On)
	assert.Equal(t, "override", now.Source)
	assert.False(t, b.d.live.Current().SafeLinkedDeletion(), "in force for the next delete")

	_, err = b.ChangeDeletionSafety(ctx, connect.NewRequest(change))
	assert.Equal(t, connect.CodeAborted, connect.CodeOf(err), "stale")
	_, err = b.ChangeDeletionSafety(ctx, connect.NewRequest(&pb.ChangeDeletionSafetyRequest{Expected: current()}))
	require.NoError(t, err)
	now = current()
	assert.True(t, now.On, "put back")
	assert.Equal(t, "default", now.Source)
	_, err = b.ChangeDeletionSafety(ctx, connect.NewRequest(&pb.ChangeDeletionSafetyRequest{Expected: &pb.DeletionSetting{Key: "private"}}))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
}
