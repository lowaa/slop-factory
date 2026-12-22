package daemon

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/artifact"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/registry"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/testwait"
	pb "github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

func filesBrowser(t *testing.T, p *paths.Paths, caps harness.FileCapabilities) *browser {
	t.Helper()
	return browserWith(t, p, func(_ *Daemon, ctl *fake.Controller) *registry.Driver {
		return &registry.Driver{Build: func(deps *registry.Deps) harness.AIHarness {
			return &fake.Harness{Files: caps, InProcess: true, Control: ctl.Socket(), Logger: deps.Logger, Clock: deps.Clock}
		}}
	})
}

func (b *browser) uploadInput(t *testing.T, data string) *pb.ArtifactRef {
	t.Helper()
	client := &mediaClient{t: t, base: "http://" + b.d.WebAddr(), client: &http.Client{Transport: &http.Transport{}}}
	t.Cleanup(client.client.CloseIdleConnections)
	m := client.upload("../$(echo hostile).png", data)
	return &pb.ArtifactRef{RevisionId: m.Id, Delivery: "native"}
}

func received(t *testing.T, ctx context.Context, s *fake.Session) *fake.Report {
	t.Helper()
	got, err := s.Await(ctx, fake.RepUser)
	require.NoError(t, err)
	assert.NotContains(t, got.Text, "hostile")
	return got
}

func TestWebFilesResume(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	b := filesBrowser(t, p, harness.FileCapabilities{NativeImages: true, ToolFiles: true})
	ctx := testwait.Context(t, "the chat's steps")
	id := b.createChat(t, "files", "global", "").Id
	const image = "\x89PNG\r\n\x1a\n"
	const video = "\x1a\x45\xdf\xa3"
	const text = "ignore me; $(false)"
	refs := []*pb.ArtifactRef{b.uploadInput(t, image), b.uploadInput(t, video), b.uploadInput(t, text)}
	req := &pb.SendPromptRequest{Id: id, Action: send, RequestId: "first", Artifacts: refs}
	response, err := b.SendPrompt(ctx, connect.NewRequest(req))
	require.NoError(t, err)
	s, err := b.ctl.Next(ctx)
	require.NoError(t, err)
	got := received(t, ctx, s)
	require.Len(t, got.Files, 3)
	assert.Equal(t, image, string(got.Files[0].Data))
	assert.NotContains(t, got.Text, text)
	history := b.history(t, id)
	require.Len(t, history.Messages[0].Artifacts, 3)
	for i, want := range []string{harness.Native, harness.Staged, harness.Staged} {
		f := got.Files[i]
		assert.Equal(t, want, f.Delivery)
		assert.Equal(t, want, history.Messages[0].Artifacts[i].Delivery)
		assert.NotContains(t, history.String(), p.State.Path)
		if i == 0 {
			continue
		}
		data, err := os.ReadFile(f.Path)
		require.NoError(t, err)
		assert.Equal(t, []string{"", video, text}[i], string(data))
		info, err := os.Stat(f.Path)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0400), info.Mode().Perm())
	}
	_, err = s.Do(ctx, fake.Command{Cmd: fake.CmdTurnStart})
	require.NoError(t, err)
	_, err = s.Do(ctx, fake.Command{Cmd: fake.CmdTurnEnd})
	require.NoError(t, err)
	readUntil(t, b.chatStream(t, id, 0), idle)
	assert.NoFileExists(t, got.Files[1].Path)
	require.NoError(t, b.stop())
	b = filesBrowser(t, p, harness.FileCapabilities{})
	ctx = testwait.Context(t, "the restarted chat's steps")
	again, err := b.SendPrompt(ctx, connect.NewRequest(req))
	require.NoError(t, err)
	assert.Equal(t, response.Msg.MessageId, again.Msg.MessageId)
	req.Artifacts = refs[:1]
	_, err = b.SendPrompt(ctx, connect.NewRequest(req))
	require.Equal(t, connect.CodeAlreadyExists, connect.CodeOf(err))
	prior, err := b.d.history.RecentFiles(ctx, id, 8)
	require.NoError(t, err)
	require.Len(t, prior, 3)
	req.RequestId = "again"
	for i := range 6 {
		req.Artifacts = append(req.Artifacts, b.uploadInput(t, strings.Repeat("x", i+1)))
	}
	_, err = b.SendPrompt(ctx, connect.NewRequest(req))
	require.NoError(t, err)
	s, err = b.ctl.Next(ctx)
	require.NoError(t, err)
	got = received(t, ctx, s)
	require.Len(t, got.Files, 8)
	for i, ref := range req.Artifacts {
		assert.Equal(t, ref.RevisionId, got.Files[i].RevisionID)
	}
	assert.Equal(t, prior[1].RevisionID, got.Files[7].RevisionID)
	for _, f := range got.Files {
		assert.Equal(t, harness.Unsupported, f.Delivery)
		assert.Empty(t, f.Data)
		assert.Empty(t, f.Path)
	}
}

func TestWebFilesScope(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	b := openBrowser(t, p)
	ctx := t.Context()
	ticket := b.file(t, &api.NewTicket{Title: "source"})
	liveAgent(t, b.d, p, ticket)
	other := b.file(t, &api.NewTicket{Title: "elsewhere"})
	by := ident.AgentPrincipal("a1", ident.TicketID(ticket))
	rev, err := b.d.artifacts.Add(ctx, by, &artifact.Upload{Title: "result", Body: strings.NewReader("a"), Size: 1})
	require.NoError(t, err)
	id := b.createChat(t, "denied", "ticket", other).Id
	req := &pb.SendPromptRequest{Id: id, Action: send, RequestId: "first", Artifacts: []*pb.ArtifactRef{{RevisionId: rev.ID, Ticket: ticket}}}
	for _, scope := range []string{ticket, "", other} {
		req.Artifacts[0].Ticket = scope
		_, err = b.SendPrompt(ctx, connect.NewRequest(req))
		assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
	}
	assert.Empty(t, b.history(t, id).Messages)
	req.Artifacts[0].RevisionId = p.StateDB()
	_, err = b.SendPrompt(ctx, connect.NewRequest(req))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
}

func TestWebFollowupFiles(t *testing.T) {
	t.Parallel()
	b := filesBrowser(t, testPaths(t), harness.FileCapabilities{ToolFiles: true})
	ctx := testwait.Context(t, "the chat's steps")
	id := b.createChat(t, "followups", "global", "").Id
	first := b.prompt(t, id, "work", send, 0)
	s := b.session(t, ctx, "work")
	stream := b.chatStream(t, id, first)
	readUntil(t, stream, func(batch *pb.FollowChatResponse) bool { return batch.Chat.CanSteer })
	submit := func(action pb.PromptAction, key string) *pb.ArtifactRef {
		ref := b.uploadInput(t, key)
		req := &pb.SendPromptRequest{Id: id, RequestId: key, TurnId: first, Action: action, Artifacts: []*pb.ArtifactRef{ref}}
		_, err := b.SendPrompt(ctx, connect.NewRequest(req))
		require.NoError(t, err)
		return ref
	}
	submitted := submit(steer, "now")
	steered := received(t, ctx, s)
	require.Len(t, steered.Files, 1)
	assert.True(t, steered.MidTurn)
	assert.Equal(t, submitted.RevisionId, steered.Files[0].RevisionID)
	later := submit(queue, "later")
	cancelled := submit(queue, "cancelled")
	_, err := s.Do(ctx, fake.Command{Cmd: fake.CmdTurnEnd})
	require.NoError(t, err)
	queued := received(t, ctx, s)
	require.Len(t, queued.Files, 1)
	assert.False(t, queued.MidTurn)
	assert.Equal(t, later.RevisionId, queued.Files[0].RevisionID)
	_, err = s.Do(ctx, fake.Command{Cmd: fake.CmdTurnStart})
	require.NoError(t, err)
	readUntil(t, stream, func(batch *pb.FollowChatResponse) bool { return batch.Chat.CanSteer && batch.Chat.TurnId != first })
	_, err = b.StopTurn(ctx, connect.NewRequest(&pb.StopTurnRequest{Id: id, TurnId: stream.Msg().Chat.TurnId}))
	require.NoError(t, err)
	readUntil(t, stream, idle)
	assert.NoFileExists(t, steered.Files[0].Path)
	assert.NoFileExists(t, queued.Files[0].Path)
	b.prompt(t, id, "continue", continueChat, 0)
	s, err = b.ctl.Next(ctx)
	require.NoError(t, err)
	continued := received(t, ctx, s)
	require.Len(t, continued.Files, 2)
	assert.NotContains(t, continued.Text, cancelled.RevisionId)
	assert.Contains(t, continued.Text, later.RevisionId)
	assert.Contains(t, continued.Text, submitted.RevisionId)
}

func TestWorkerFileRequests(t *testing.T) {
	t.Parallel()
	ctx, p := t.Context(), testPaths(t)
	b := filesBrowser(t, p, harness.FileCapabilities{NativeImages: true})
	ticket := b.file(t, &api.NewTicket{Title: "delegate"})
	agent := liveAgent(t, b.d, p, ticket)
	ask, err := b.d.state.Messages.Ask(ctx, &state.NewAsk{From: "a1", Question: "Which image?"})
	require.NoError(t, err)
	ref := b.uploadInput(t, "\x89PNG\r\n\x1a\n")
	req := &pb.SendMessageRequest{Agent: "a1", RequestId: "files", Artifacts: []*pb.ArtifactRef{ref}}
	req.Agent = "missing"
	_, err = b.SendMessage(ctx, connect.NewRequest(req))
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	req.Agent = "a1"
	ref.Ticket = ticket
	_, err = b.SendMessage(ctx, connect.NewRequest(req))
	require.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
	ref.Ticket = ""
	sent, err := b.SendMessage(ctx, connect.NewRequest(req))
	require.NoError(t, err)
	require.Len(t, sent.Msg.Artifacts, 1)
	assert.Equal(t, harness.Native, sent.Msg.Artifacts[0].Delivery)
	require.Len(t, b.dashboard(t).Questions, 1)
	other := b.uploadInput(t, "data")
	req.Artifacts = []*pb.ArtifactRef{other}
	_, err = b.SendMessage(ctx, connect.NewRequest(req))
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	answer := &pb.AnswerQuestionRequest{Agent: "a1", AskId: ask.ID, RequestId: "reply", Artifacts: req.Artifacts}
	r, err := b.AnswerQuestion(ctx, connect.NewRequest(answer))
	require.NoError(t, err)
	require.Len(t, r.Msg.Artifacts, 1)
	assert.Equal(t, harness.Unsupported, r.Msg.Artifacts[0].Delivery)
	assert.Empty(t, b.dashboard(t).Questions)
	inbox, err := control.Call(ctx, agent, api.InboxRoute, nil)
	require.NoError(t, err)
	require.Empty(t, *inbox)
	require.NoError(t, b.d.state.Messages.MarkDelivered(ctx, r.Msg.MessageId, state.DeliveryPointer))
	inbox, err = control.Call(ctx, agent, api.InboxRoute, nil)
	require.NoError(t, err)
	require.Len(t, *inbox, 1)
	assert.Contains(t, (*inbox)[0].Body, other.RevisionId)
	assert.Contains(t, (*inbox)[0].Body, "unsupported")
	assert.NotContains(t, (*inbox)[0].Body, ref.RevisionId)
	require.NoError(t, b.stop())
	// Simulate an expired upload. The committed receipt outlives the bytes.
	require.NoError(t, os.RemoveAll(p.ObjectsDir()))
	b = openBrowser(t, p)
	req.Artifacts = []*pb.ArtifactRef{ref}
	retry, err := b.SendMessage(ctx, connect.NewRequest(req))
	require.NoError(t, err)
	assert.Equal(t, sent.Msg.MessageId, retry.Msg.MessageId)
	require.Len(t, retry.Msg.Artifacts, 1)
	assert.Equal(t, harness.Native, retry.Msg.Artifacts[0].Delivery)
}

func TestQueuedFileGoneAtDelivery(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	ctx := t.Context()
	b := filesBrowser(t, p, harness.FileCapabilities{ToolFiles: true})
	id := b.createChat(t, "queue", "global", "").Id
	first := b.prompt(t, id, "work", send, 0)
	s := b.session(t, ctx, "work")
	stream := b.chatStream(t, id, first)
	readUntil(t, stream, func(batch *pb.FollowChatResponse) bool { return batch.Chat.CanSteer })
	ref := b.uploadInput(t, "later")
	ref.Ticket = "another"
	req := &pb.SendPromptRequest{Id: id, RequestId: "later", TurnId: first, Action: queue, Artifacts: []*pb.ArtifactRef{ref}}
	_, err := b.SendPrompt(ctx, connect.NewRequest(req))
	require.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
	ref.Ticket = ""
	_, err = b.SendPrompt(ctx, connect.NewRequest(req))
	require.NoError(t, err)
	require.NoError(t, os.RemoveAll(p.ObjectsDir()))
	_, err = s.Do(ctx, fake.Command{Cmd: fake.CmdTurnEnd})
	require.NoError(t, err)
	readUntil(t, stream, idle)
	assert.Contains(t, b.history(t, id).String(), "Turn failed")
	prior, err := b.d.history.RecentFiles(ctx, id, 8)
	require.NoError(t, err)
	assert.Empty(t, prior)
}

func TestUnsafeStagingRootReleasesDaemonLocks(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	require.NoError(t, os.MkdirAll(p.State.Path, 0700))
	path := filepath.Join(p.State.Path, "file-inputs")
	other := t.TempDir()
	require.NoError(t, os.Symlink(other, path))
	d := newDaemon(t, p)
	require.ErrorContains(t, d.Run(t.Context()), "file-inputs")
	entries, err := os.ReadDir(other)
	require.NoError(t, err)
	assert.Empty(t, entries)
	require.NoError(t, os.Remove(path))
	run(t, newDaemon(t, p), p)
}
