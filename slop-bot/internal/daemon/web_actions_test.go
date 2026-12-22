package daemon

import (
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/testwait"
	pb "github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func TestWebMessageAndSingleAnswer(t *testing.T) {
	t.Parallel()
	ctx, p := t.Context(), testPaths(t)
	b := openBrowser(t, p)
	id := b.file(t, &api.NewTicket{Title: "Review"})
	liveAgent(t, b.d, p, id)
	store := b.d.state.Messages
	first, err := store.Ask(ctx, &state.NewAsk{From: "a1", Question: "First?"})
	require.NoError(t, err)
	second, err := store.Ask(ctx, &state.NewAsk{From: "a1", Question: "Second?"})
	require.NoError(t, err)
	msg := &pb.SendMessageRequest{RequestId: "send", Agent: "a1", Text: "merge"}
	sent, err := b.SendMessage(ctx, connect.NewRequest(msg))
	require.NoError(t, err)
	require.Len(t, b.dashboard(t).Questions, 2)
	granted, err := b.d.state.MergeGrants.Granted(ctx, ident.TicketID(id))
	require.NoError(t, err)
	assert.False(t, granted)
	answer := &pb.AnswerQuestionRequest{RequestId: "answer", Agent: "a1", AskId: second.ID, Text: "allow"}
	got, err := b.AnswerQuestion(ctx, connect.NewRequest(answer))
	require.NoError(t, err)
	answer.RequestId = "competing"
	_, err = b.AnswerQuestion(ctx, connect.NewRequest(answer))
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	open := b.dashboard(t).Questions
	require.Len(t, open, 1)
	assert.Equal(t, first.ID, open[0].Id)
	pending, err := store.Pending(ctx, "a1")
	require.NoError(t, err)
	require.Len(t, pending, 2)
	assert.Equal(t, "merge", pending[0].Body)
	assert.Contains(t, pending[1].Body, "Second?")
	require.NoError(t, b.stop())
	b = openBrowser(t, p)
	retry, err := b.SendMessage(ctx, connect.NewRequest(msg))
	require.NoError(t, err)
	assert.Equal(t, sent.Msg.MessageId, retry.Msg.MessageId)
	answer.RequestId = "answer"
	again, err := b.AnswerQuestion(ctx, connect.NewRequest(answer))
	require.NoError(t, err)
	assert.Equal(t, got.Msg.MessageId, again.Msg.MessageId)
	answer.AskId = first.ID
	_, err = b.AnswerQuestion(ctx, connect.NewRequest(answer))
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
}

func TestWebDiscussion(t *testing.T) {
	t.Parallel()
	ctx, p := t.Context(), testPaths(t)
	b := openBrowser(t, p)
	id := ident.TicketID(b.file(t, &api.NewTicket{Title: "Choose", Status: "open"}))
	change := &tickets.TicketChange{Status: new(tickets.StatusDiscussion), Comment: new("**Discussion: a risky decision needs review.**\n\nWhich?\nRecommendation: A")}
	_, err := b.d.tickets.Update(ctx, ident.UserPrincipal(), id, change)
	require.NoError(t, err)
	detail, err := b.GetTicket(ctx, connect.NewRequest(&pb.GetTicketRequest{Id: string(id)}))
	require.NoError(t, err)
	ticket := detail.Msg.Ticket
	assert.Contains(t, ticket.Discussion, "Recommendation: A")
	req := &pb.ResolveDiscussionRequest{RequestId: "resolve", Ticket: string(id), Version: ticket.Version, Resolution: "Use A"}
	req.Resolution = "no\x00yes"
	_, err = b.ResolveDiscussion(ctx, connect.NewRequest(req))
	require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	req.Resolution = "Use A"
	_, err = b.ResolveDiscussion(ctx, connect.NewRequest(req))
	require.NoError(t, err)
	_, err = b.d.tickets.Update(ctx, ident.UserPrincipal(), id, change)
	require.NoError(t, err)
	_, err = b.ResolveDiscussion(ctx, connect.NewRequest(req))
	require.NoError(t, err)
	req.RequestId = "stale"
	_, err = b.ResolveDiscussion(ctx, connect.NewRequest(req))
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	current, err := b.d.tickets.Get(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, tickets.StatusDiscussion, current.Status)
	require.Len(t, current.Comments, 3)
	assert.Contains(t, current.Comments[1].Body, "Use A")
}

func TestWebMerge(t *testing.T) {
	t.Parallel()
	ctx, p := t.Context(), testPaths(t)
	b := openBrowser(t, p)
	id := b.file(t, &api.NewTicket{Title: "Review"})
	liveAgent(t, b.d, p, id)
	_, err := b.d.state.Agents.SetState(ctx, &state.Transition{Agent: "a1", To: state.StateWaitingMerge})
	require.NoError(t, err)
	dash := b.dashboard(t)
	req := &pb.ApproveMergeRequest{RequestId: "old", Ticket: id, Version: dash.Queue[0].Version, Agent: "a1", WaitingSince: time.Unix(10, 0).UTC().Format(time.RFC3339Nano)}
	_, err = b.ApproveMerge(ctx, connect.NewRequest(req))
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	granted, err := b.d.state.MergeGrants.Granted(ctx, ident.TicketID(id))
	require.NoError(t, err)
	assert.False(t, granted)
	req.RequestId = "wrong-wait"
	req.WaitingSince = dash.Agents[0].Since
	_, err = b.ApproveMerge(ctx, connect.NewRequest(req))
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	req.RequestId = "approve"
	req.WaitId = dash.Agents[0].WaitId
	require.Positive(t, req.WaitId)
	_, err = b.ApproveMerge(ctx, connect.NewRequest(req))
	require.NoError(t, err)
	granted, err = b.d.state.MergeGrants.Granted(ctx, ident.TicketID(id))
	require.NoError(t, err)
	assert.True(t, granted)
	assert.True(t, b.dashboard(t).Agents[0].MergeGranted)
	req.RequestId = "other"
	_, err = b.ApproveMerge(ctx, connect.NewRequest(req))
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	pending, err := b.d.state.Messages.Pending(ctx, "a1")
	require.NoError(t, err)
	require.Len(t, pending, 1)
	require.NoError(t, b.d.state.MergeGrants.Revoke(ctx, ident.TicketID(id)))
	require.NoError(t, b.stop())
	b = openBrowser(t, p)
	req.RequestId = "approve"
	_, err = b.ApproveMerge(ctx, connect.NewRequest(req))
	require.NoError(t, err)
	granted, err = b.d.state.MergeGrants.Granted(ctx, ident.TicketID(id))
	require.NoError(t, err)
	assert.False(t, granted)
}

func TestWebPermission(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	b := openBrowser(t, p)
	ctx := testwait.Context(t, "the permission's steps")
	b.file(t, &api.NewTicket{Title: "Review", Status: "open", Assign: true})
	session, err := b.ctl.Next(ctx)
	require.NoError(t, err)
	_, err = session.Await(ctx, fake.RepUser)
	require.NoError(t, err)
	_, err = session.Do(ctx, fake.Command{Cmd: fake.CmdTurnStart})
	require.NoError(t, err)
	for _, id := range []string{"allow", "deny"} {
		stream := b.activity(t, ctx, b.dashboard(t).Cursor)
		_, err = session.Do(ctx, fake.Command{Cmd: fake.CmdPermission, Request: id, Tool: "Bash", Text: `{"command":"echo sample"}`})
		require.NoError(t, err)
		var q *pb.Question
		for stream.Receive() {
			if questions := b.dashboard(t).Questions; len(questions) > 0 {
				q = questions[0]
				break
			}
		}
		require.NotNil(t, q)
		require.NoError(t, stream.Close())
		detail, err := b.GetPermission(ctx, connect.NewRequest(&pb.GetPermissionRequest{Agent: q.Agent, AskId: q.Id}))
		require.NoError(t, err)
		assert.Contains(t, detail.Msg.Call, "echo sample")
		assert.True(t, detail.Msg.CanAllow)
		req := &pb.DecidePermissionRequest{Agent: q.Agent, AskId: q.Id, RequestId: id, Allow: new(id == "allow")}
		_, err = b.DecidePermission(ctx, connect.NewRequest(req))
		require.NoError(t, err)
		result, err := session.Await(ctx, fake.RepPermission)
		require.NoError(t, err)
		assert.Equal(t, id, result.ID)
		assert.Equal(t, id == "allow", result.Allow)
		_, err = b.DecidePermission(ctx, connect.NewRequest(req))
		require.NoError(t, err)
		req.Allow = new(!result.Allow)
		_, err = b.DecidePermission(ctx, connect.NewRequest(req))
		require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
		req.RequestId = id + "-stale"
		_, err = b.DecidePermission(ctx, connect.NewRequest(req))
		assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	}
}

func TestWebRejectsIncompleteCommands(t *testing.T) {
	t.Parallel()
	b := openBrowser(t, testPaths(t))
	ctx := t.Context()
	_, err := b.SendMessage(ctx, connect.NewRequest(&pb.SendMessageRequest{Agent: "a1", RequestId: "a", Text: " "}))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	_, err = b.AnswerQuestion(ctx, connect.NewRequest(&pb.AnswerQuestionRequest{Agent: "a1", RequestId: "a", Text: "merge"}))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	_, err = b.ResolveDiscussion(ctx, connect.NewRequest(&pb.ResolveDiscussionRequest{Ticket: "1", Resolution: "A"}))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	_, err = b.ResolveDiscussion(ctx, connect.NewRequest(&pb.ResolveDiscussionRequest{Ticket: "1", Version: "1", Resolution: "A"}))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	_, err = b.ApproveMerge(ctx, connect.NewRequest(&pb.ApproveMergeRequest{Ticket: "1", RequestId: "a"}))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	_, err = b.DecidePermission(ctx, connect.NewRequest(&pb.DecidePermissionRequest{Agent: "a1", AskId: 1, RequestId: "a"}))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	_, err = b.GetPermission(ctx, connect.NewRequest(&pb.GetPermissionRequest{Agent: "a1", AskId: 1}))
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
}

func TestWebPermissionScope(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	b := openBrowser(t, p)
	ctx := t.Context()
	id := b.file(t, &api.NewTicket{Title: "Review"})
	liveAgent(t, b.d, p, id)
	ask, err := b.d.state.Messages.Ask(ctx, &state.NewAsk{From: "a1", Question: "Call?", Permission: &state.Permission{
		RequestID: "call", Tool: "tool", Input: []byte(`{"token":"canary"}`),
	}})
	require.NoError(t, err)
	detail, err := b.GetPermission(ctx, connect.NewRequest(&pb.GetPermissionRequest{Agent: "a1", AskId: ask.ID}))
	require.NoError(t, err)
	assert.False(t, detail.Msg.CanAllow)
	assert.Empty(t, detail.Msg.Call)
	req := &pb.DecidePermissionRequest{RequestId: "allow", Agent: "a1", AskId: ask.ID, Allow: new(true)}
	_, err = b.DecidePermission(ctx, connect.NewRequest(req))
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	_, err = b.DecidePermission(ctx, connect.NewRequest(req))
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	req.Agent = "a2"
	req.RequestId = "wrong"
	_, err = b.DecidePermission(ctx, connect.NewRequest(req))
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	_, err = b.SendMessage(ctx, connect.NewRequest(&pb.SendMessageRequest{RequestId: "wrong", Agent: "a1", Text: "merge"}))
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	_, err = b.AnswerQuestion(ctx, connect.NewRequest(&pb.AnswerQuestionRequest{RequestId: "answer", Agent: "a1", AskId: ask.ID, Text: "yes"}))
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	require.Len(t, b.dashboard(t).Questions, 1)
	req.Agent = "a1"
	req.RequestId = "deny"
	req.Allow = new(false)
	_, err = b.DecidePermission(ctx, connect.NewRequest(req))
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	assert.Empty(t, b.dashboard(t).Questions)
}

func TestWebPermissionAfterAgentEnds(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	b := openBrowser(t, p)
	ctx := t.Context()
	id := b.file(t, &api.NewTicket{Title: "Review"})
	liveAgent(t, b.d, p, id)
	ask, err := b.d.state.Messages.Ask(ctx, &state.NewAsk{From: "a1", Question: "Run?", Permission: &state.Permission{
		RequestID: "tool", Tool: "Bash", Input: []byte(`{"command":"echo sample"}`),
	}})
	require.NoError(t, err)
	_, err = b.d.state.Agents.SetState(ctx, &state.Transition{Agent: "a1", To: state.StateDone})
	require.NoError(t, err)
	_, err = b.GetPermission(ctx, connect.NewRequest(&pb.GetPermissionRequest{Agent: "a1", AskId: ask.ID}))
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
}
