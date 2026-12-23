package daemon

import (
	"context"
	"net/http"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/registry"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/testwait"
	"github.com/lowaa/slop-factory/slop-bot/internal/transcript"
	pb "github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1/webv1connect"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

type browser struct {
	webv1connect.ChatServiceClient
	webv1connect.RetentionServiceClient
	webv1connect.WebServiceClient
	webv1connect.ManagementServiceClient
	webv1connect.TicketContextServiceClient
	webv1connect.SchedulingServiceClient
	webv1connect.CapacityServiceClient
	webv1connect.SettingsServiceClient
	webv1connect.SharingServiceClient
	d    *Daemon
	cli  *control.Client
	stop func() error
	ctl  *fake.Controller
}

func openBrowser(t *testing.T, p *paths.Paths) *browser {
	t.Helper()
	return browserWith(t, p, nil)
}

func browserWith(t *testing.T, p *paths.Paths, configure func(*Daemon, *fake.Controller) *registry.Driver) *browser {
	t.Helper()
	d := newDaemon(t, p)
	ctl, err := fake.NewController()
	require.NoError(t, err)
	dir := t.TempDir()
	driver := &registry.Driver{Build: func(deps *registry.Deps) harness.AIHarness {
		return &fake.Harness{InProcess: true, Control: ctl.Socket(), TranscriptDir: dir, Logger: deps.Logger, Clock: deps.Clock}
	}}
	if configure != nil {
		if own := configure(d, ctl); own != nil {
			driver = own
		}
	}
	cfg := d.opts.Config
	cfg.Web = config.Web{Enabled: true, Listen: "127.0.0.1:0"}
	cfg.Repos = []config.Repo{{Name: "demo", Path: dir, Project: "octo/demo"}}
	cfg.Harnesses = map[string]*config.HarnessConfig{"claude-code": {Driver: "stream-json", Permissive: new(false)}, "codex": {Driver: "app-server", Permissive: new(false), Model: "example"}}
	cfg.DefaultHarness = "claude-code"
	d.opts.Harnesses = map[string]*registry.Driver{"claude-code": driver, "codex": driver}
	stop := run(t, d, p)
	t.Cleanup(func() { _ = ctl.Close() })
	base := "http://" + d.web.Addr()
	client := &http.Client{Transport: &http.Transport{}}
	t.Cleanup(client.CloseIdleConnections)
	origin := connect.WithInterceptors(connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, r connect.AnyRequest) (connect.AnyResponse, error) {
			r.Header().Set("Origin", base)
			return next(ctx, r)
		}
	}))
	return &browser{
		ChatServiceClient:          webv1connect.NewChatServiceClient(client, base+"/api", origin),
		RetentionServiceClient:     webv1connect.NewRetentionServiceClient(client, base+"/api", origin),
		TicketContextServiceClient: webv1connect.NewTicketContextServiceClient(client, base+"/api", origin),
		SchedulingServiceClient:    webv1connect.NewSchedulingServiceClient(client, base+"/api", origin),
		CapacityServiceClient:      webv1connect.NewCapacityServiceClient(client, base+"/api", origin),
		SettingsServiceClient:      webv1connect.NewSettingsServiceClient(client, base+"/api", origin),
		SharingServiceClient:       webv1connect.NewSharingServiceClient(client, base+"/api", origin),
		ManagementServiceClient:    webv1connect.NewManagementServiceClient(client, base+"/api", origin),
		WebServiceClient:           webv1connect.NewWebServiceClient(client, base+"/api", origin),
		d:                          d, cli: userClient(p), stop: stop, ctl: ctl,
	}
}

func streamRequest[T any](b *browser, m *T) *connect.Request[T] {
	r := connect.NewRequest(m)
	r.Header().Set("Origin", "http://"+b.d.web.Addr())
	return r
}

func (b *browser) dashboard(t *testing.T) *pb.GetDashboardResponse {
	t.Helper()
	resp, err := b.GetDashboard(t.Context(), connect.NewRequest(&pb.GetDashboardRequest{}))
	require.NoError(t, err)
	assert.Equal(t, "no-store", resp.Header().Get("Cache-Control"))
	return resp.Msg
}

func (b *browser) file(t *testing.T, n *api.NewTicket) string {
	t.Helper()
	tk, err := control.Call(t.Context(), b.cli, api.CreateTicketRoute, n)
	require.NoError(t, err)
	return tk.ID
}

func TestWebDashboardAndTicket(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	b := openBrowser(t, p)
	ctx := t.Context()
	first := b.file(t, &api.NewTicket{Title: "first", Status: "open"})
	id := b.file(t, &api.NewTicket{Title: "second", Status: "open", Body: "details\nPASSWORD=canary", BlockedOn: []string{first}})
	_, err := control.Call(ctx, b.cli, api.CommentRoute, &api.NewComment{Body: "note"}, control.Params(id))
	require.NoError(t, err)
	_, err = control.Call(ctx, b.cli, api.DebtAddRoute, &api.NewDebt{Repo: "demo", Body: "simplify"})
	require.NoError(t, err)
	st := b.d.state
	liveAgent(t, b.d, p, id)
	require.NoError(t, st.Reviews.Put(ctx, &state.Review{Ticket: ident.TicketID(id), Repo: "demo", Number: 9, URL: "https://example.invalid/pr/9?token=canary", State: "open"}))
	ask, err := st.Messages.Ask(ctx, &state.NewAsk{From: "a1", Question: "which?", Options: []string{"a", "b"}, Recommendation: "a"})
	require.NoError(t, err)
	_, err = st.Messages.Ask(ctx, &state.NewAsk{From: "a1", Question: "canary", Permission: &state.Permission{RequestID: "p", Tool: "shell", Cwd: "canary", Input: []byte(`{"command":"canary"}`)}})
	require.NoError(t, err)
	_, err = st.Messages.Enqueue(ctx, &state.NewMessage{From: "a1", To: state.UserParty, Kind: state.KindTell, Body: "news",
		Links: []state.MessageLink{{Label: "o/app#4", URL: "https://github.com/o/app/pull/4"}}})
	require.NoError(t, err)
	_, err = st.Messages.Enqueue(ctx, &state.NewMessage{From: "a1", To: state.UserParty, Kind: state.KindSystem, Body: "Reminder: agent a1 is still waiting for an answer:\n> canary\n`slop-bot asks` lists the open questions"})
	require.NoError(t, err)
	before, err := st.Messages.Unread(ctx, state.UserParty)
	require.NoError(t, err)
	require.NotEmpty(t, before)
	dash := b.dashboard(t)
	require.Len(t, dash.Queue, 2)
	assert.Equal(t, first, dash.Queue[1].BlockedBy[0].Id)
	assert.Equal(t, "https://example.invalid/pr/9", dash.Queue[1].Reviews[0].Url)
	assert.Equal(t, "a1", dash.Agents[0].Id)
	assert.Equal(t, "demo", dash.Repositories[0].Name)
	assert.Equal(t, int64(1), dash.Repositories[0].OpenDebt)
	assert.Equal(t, "simplify", dash.Debt[0].Body)
	assert.Equal(t, "news", dash.Unread[0].Body)
	require.Len(t, dash.Unread[0].Links, 1)
	assert.Equal(t, []string{"o/app#4", "https://github.com/o/app/pull/4"}, []string{dash.Unread[0].Links[0].Label, dash.Unread[0].Links[0].Url})
	assert.Equal(t, id, dash.Unread[0].Ticket)
	assert.Equal(t, "Reminder: agent a1 is still waiting for an answer:", dash.Unread[1].Body)
	require.Len(t, dash.Questions, 2)
	assert.Equal(t, ask.ID, dash.Questions[0].Id)
	assert.True(t, dash.Questions[1].Permission)
	assert.NotContains(t, dash.String(), "canary")
	status, err := control.Call(ctx, b.cli, api.StatusRoute, nil)
	require.NoError(t, err)
	require.Equal(t, int64(2), dash.Attention.GetCount(), "two questions")
	assert.Equal(t, int64(status.Attention.Count), dash.Attention.Count)
	require.Equal(t, int64(2), dash.Attention.UnreadCount, "two messages")
	assert.Equal(t, int64(status.Attention.UnreadCount), dash.Attention.UnreadCount)
	require.Len(t, dash.Attention.Items, len(status.Attention.Items))
	require.Len(t, dash.Attention.Unread, len(status.Attention.Unread))
	page := slices.Concat(dash.Attention.Items, dash.Attention.Unread)
	for i, it := range slices.Concat(status.Attention.Items, status.Attention.Unread) {
		got := page[i]
		assert.Equal(t, []any{it.Kind, int64(it.Count), it.Agent, it.Ticket, it.Ask, it.Messages},
			[]any{got.Kind, got.Count, got.Agent, got.Ticket, got.Ask, got.MessageIds}, "the page's item %d is status's", i)
	}
	detail, err := b.GetTicket(ctx, connect.NewRequest(&pb.GetTicketRequest{Id: id}))
	require.NoError(t, err)
	assert.Len(t, detail.Msg.Questions, 2)
	assert.Equal(t, "a1", detail.Msg.Runs[0].Agent)
	assert.Equal(t, "note", detail.Msg.Comments[len(detail.Msg.Comments)-1].Body)
	assert.Equal(t, first, detail.Msg.AllBlockers[0].Id)
	assert.Contains(t, detail.Msg.Body, "details")
	assert.NotContains(t, detail.Msg.String(), "canary")
	blocker, err := b.GetTicket(ctx, connect.NewRequest(&pb.GetTicketRequest{Id: first}))
	require.NoError(t, err)
	assert.Equal(t, id, blocker.Msg.Blocks[0].Id)
	after, err := st.Messages.Unread(ctx, state.UserParty)
	require.NoError(t, err)
	assert.Equal(t, before, after)
}

// The queue is what isn't finished, and recent completions the ten done
// tickets that changed last, however old they are.
func TestWebDashboardRecentCompletions(t *testing.T) {
	t.Parallel()
	b := openBrowser(t, testPaths(t))
	ctx, user := t.Context(), ident.UserPrincipal()
	move := func(id string, to ...tickets.Status) {
		for _, s := range to {
			_, err := b.d.tickets.Update(ctx, user, ident.TicketID(id), &tickets.TicketChange{Status: &s})
			require.NoError(t, err)
		}
	}
	var ids []string
	for range 12 {
		ids = append(ids, b.file(t, &api.NewTicket{Title: "work", Status: "open"}))
	}
	open := b.file(t, &api.NewTicket{Title: "open", Status: "open"})
	preparing := b.file(t, &api.NewTicket{Title: "preparing"})
	move(b.file(t, &api.NewTicket{Title: "dropped", Status: "open"}), tickets.StatusCancelled)
	// Finished in the opposite order to the one they were filed in.
	for _, id := range slices.Backward(ids) {
		move(id, tickets.StatusInProgress, tickets.StatusDone)
	}
	dash := b.dashboard(t)
	names := func(ts []*pb.Ticket) []string {
		var out []string
		for _, tk := range ts {
			out = append(out, tk.Id)
		}
		return out
	}
	assert.Equal(t, []string{open, preparing}, names(dash.Queue))
	assert.Equal(t, ids[:10], names(dash.RecentCompletions))
}

func TestWebHistory(t *testing.T) {
	t.Parallel()
	b := openBrowser(t, testPaths(t))
	ctx := t.Context()
	first := b.file(t, &api.NewTicket{Title: "first", Status: "open"})
	second := b.file(t, &api.NewTicket{Title: "second", Status: "open"})
	q := &pb.ListTicketsRequest{PageSize: 1, Statuses: []string{"open"}}
	page, err := b.ListTickets(ctx, connect.NewRequest(q))
	require.NoError(t, err)
	assert.Equal(t, first, page.Msg.Tickets[0].Id)
	q.PageToken = page.Msg.NextPageToken
	require.NotEmpty(t, q.PageToken)
	more, err := b.ListTickets(ctx, connect.NewRequest(q))
	require.NoError(t, err)
	assert.Equal(t, second, more.Msg.Tickets[0].Id)
	assert.Empty(t, more.Msg.NextPageToken)
	for _, bad := range []*pb.ListTicketsRequest{{PageToken: "canary"}, {Statuses: []string{"canary"}}} {
		_, err = b.ListTickets(ctx, connect.NewRequest(bad))
		require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
		assert.NotContains(t, err.Error(), "canary")
	}
	_, err = b.GetTicket(ctx, connect.NewRequest(&pb.GetTicketRequest{Id: "999"}))
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
}

func (b *browser) activity(t *testing.T, ctx context.Context, seq int64) *connect.ServerStreamForClient[pb.FollowActivityResponse] {
	t.Helper()
	stream, err := b.FollowActivity(ctx, streamRequest(b, &pb.FollowActivityRequest{After: seq}))
	require.NoError(t, err)
	t.Cleanup(func() { _ = stream.Close() })
	require.True(t, stream.Receive(), "%v", stream.Err())
	require.Equal(t, seq, stream.Msg().Cursor)
	return stream
}

func TestWebActivityRestart(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	b := openBrowser(t, p)
	ctx := t.Context()
	snapshot := b.dashboard(t)
	_, err := control.Call(ctx, b.cli, api.SetConcurrencyRoute, &api.ConcurrencySet{Set: map[string]int{config.KeyMaxActive: 2}})
	require.NoError(t, err)
	stream := b.activity(t, ctx, snapshot.Cursor)
	require.True(t, stream.Receive())
	assert.Equal(t, string(api.EventConcurrencyChanged), stream.Msg().Events[0].Kind)
	seq := stream.Msg().Cursor
	assert.Equal(t, int64(2), b.dashboard(t).Pools[0].Max)
	_, err = control.Call(ctx, b.cli, api.SetDefaultHarnessRoute, &api.DefaultHarnessSet{Name: "codex"})
	require.NoError(t, err)
	require.NoError(t, b.stop())
	for stream.Receive() {
	}
	require.Error(t, stream.Err())
	b = openBrowser(t, p)
	assert.True(t, b.dashboard(t).Harnesses[1].IsDefault)
	watch, cancel := context.WithCancel(ctx)
	defer cancel()
	resumed := b.activity(t, watch, seq)
	require.True(t, resumed.Receive())
	assert.Equal(t, string(api.EventDefaultHarnessChanged), resumed.Msg().Events[0].Kind)
	assert.Greater(t, resumed.Msg().Cursor, seq)
	cancel()
	assert.False(t, resumed.Receive())
	assert.Equal(t, connect.CodeCanceled, connect.CodeOf(resumed.Err()))
}

func TestWebExpiredActivity(t *testing.T) {
	t.Parallel()
	b := openBrowser(t, testPaths(t))
	ctx := t.Context()
	for range 2 {
		_, err := b.d.state.Events.Append(ctx, &state.NewEvent{Type: "agent.state"})
		require.NoError(t, err)
	}
	_, err := b.d.state.Pruner.Prune(ctx, &state.PruneCutoffs{Events: b.d.opts.Clock.Now().Add(time.Hour)})
	require.NoError(t, err)
	_, err = b.d.state.Events.Append(ctx, &state.NewEvent{Type: "agent.state"})
	require.NoError(t, err)
	for _, after := range []int64{0, 1, 999, -1} {
		stream, err := b.FollowActivity(ctx, streamRequest(b, &pb.FollowActivityRequest{After: after}))
		require.NoError(t, err)
		for stream.Receive() {
			require.Empty(t, stream.Msg().Events)
		}
		want := connect.CodeOutOfRange
		if after < 0 {
			want = connect.CodeInvalidArgument
		}
		assert.Equal(t, want, connect.CodeOf(stream.Err()))
		require.NoError(t, stream.Close())
	}
	fresh := b.dashboard(t)
	stream := b.activity(t, ctx, fresh.Cursor)
	_, err = b.d.state.Events.Append(ctx, &state.NewEvent{Type: "agent.state", Payload: []byte(`{"to":"working","reason":"canary"}`)})
	require.NoError(t, err)
	require.True(t, stream.Receive())
	assert.Equal(t, "working", stream.Msg().Events[0].State)
	assert.NotContains(t, stream.Msg().String(), "canary")
}

func (b *browser) archive(t *testing.T, es []transcript.Entry) {
	t.Helper()
	require.NoError(t, b.d.archive.Keep(t.Context(), "a1", "1", es))
}

func TestWebScriptedWorker(t *testing.T) {
	t.Parallel()
	b := openBrowser(t, testPaths(t))

	ctx := testwait.Context(t, "the web reads")
	b.file(t, &api.NewTicket{Title: "test", Status: "open", Assign: true})
	session, err := b.ctl.Next(ctx)
	require.NoError(t, err)
	_, err = session.Await(ctx, fake.RepUser)
	require.NoError(t, err)
	_, err = session.Do(ctx, fake.Command{Cmd: fake.CmdTurnStart})
	require.NoError(t, err)
	dash := b.dashboard(t)
	require.Len(t, dash.Agents, 1)
	id := dash.Agents[0].Id
	snap, err := b.GetTranscript(ctx, connect.NewRequest(&pb.GetTranscriptRequest{Agent: id}))
	require.NoError(t, err)
	require.NotEmpty(t, snap.Msg.Entries)
	readCtx, stop := context.WithCancel(ctx)
	defer stop()
	stream, err := b.FollowTranscript(readCtx, streamRequest(b, &pb.FollowTranscriptRequest{After: snap.Msg.Cursor}))
	require.NoError(t, err)
	t.Cleanup(func() { _ = stream.Close() })
	require.True(t, stream.Receive())
	assert.Empty(t, stream.Msg().Entries)
	_, err = session.Do(ctx, fake.Command{Cmd: fake.CmdText, Text: "first reply"})
	require.NoError(t, err)
	for stream.Receive() {
		if len(stream.Msg().Entries) > 0 {
			break
		}
	}
	require.NoError(t, stream.Err())
	require.Len(t, stream.Msg().Entries, 1)
	assert.Equal(t, "first reply", stream.Msg().Entries[0].Text)
	after := stream.Msg().Cursor
	stop()
	require.False(t, stream.Receive())
	// The worker can continue with no readers, including while disconnected.
	_, err = session.Do(ctx, fake.Command{Cmd: fake.CmdText, Text: "second reply"})
	require.NoError(t, err)
	next, err := b.FollowTranscript(ctx, streamRequest(b, &pb.FollowTranscriptRequest{After: after}))
	require.NoError(t, err)
	t.Cleanup(func() { _ = next.Close() })
	require.True(t, next.Receive())
	require.Len(t, next.Msg().Entries, 1)
	assert.Equal(t, "second reply", next.Msg().Entries[0].Text)
	assert.Equal(t, after.Position+1, next.Msg().Cursor.Position)
}

func TestWebTranscriptHistory(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	b := openBrowser(t, p)
	ctx := t.Context()
	liveAgent(t, b.d, p, "1")
	entries := []transcript.Entry{{Kind: transcript.User, Text: "first"}, {Kind: transcript.ToolCall, Tool: "exec", Text: "canary"}, {Kind: transcript.Assistant, Text: "api_key=canary"}}
	b.archive(t, entries)
	newest, err := b.GetTranscript(ctx, connect.NewRequest(&pb.GetTranscriptRequest{Agent: "a1", PageSize: 2}))
	require.NoError(t, err)
	assert.NotContains(t, newest.Msg.String(), "canary")
	require.Len(t, newest.Msg.Entries, 2)
	assert.Equal(t, int64(2), newest.Msg.Entries[0].Position)
	assert.Equal(t, int64(3), newest.Msg.Cursor.Position)
	older, err := b.GetTranscript(ctx, connect.NewRequest(&pb.GetTranscriptRequest{Agent: "a1", Before: newest.Msg.Older}))
	require.NoError(t, err)
	require.Len(t, older.Msg.Entries, 1)
	assert.Equal(t, "first", older.Msg.Entries[0].Text)
	assert.Nil(t, older.Msg.Older)
	b.archive(t, append(entries, transcript.Entry{Kind: transcript.Assistant, Text: "gap"}))
	stream, err := b.FollowTranscript(ctx, streamRequest(b, &pb.FollowTranscriptRequest{After: newest.Msg.Cursor}))
	require.NoError(t, err)
	t.Cleanup(func() { _ = stream.Close() })
	require.True(t, stream.Receive())
	require.Len(t, stream.Msg().Entries, 1)
	assert.Equal(t, "gap", stream.Msg().Entries[0].Text)
	cursor := stream.Msg().Cursor
	_, err = b.d.state.Agents.SetState(ctx, &state.Transition{Agent: "a1", To: state.StateDone, Event: &state.NewEvent{Type: "agent.finished", Agent: "a1"}})
	require.NoError(t, err)
	require.True(t, stream.Receive())
	assert.True(t, stream.Msg().Ended)
	assert.Empty(t, stream.Msg().Entries)
	require.False(t, stream.Receive())
	require.NoError(t, stream.Err())
	require.NoError(t, b.stop())
	b = openBrowser(t, p)
	entries = append(entries, transcript.Entry{Kind: transcript.Assistant, Text: "gap"})
	for range 35 {
		entries = append(entries, transcript.Entry{Kind: transcript.Assistant, Text: "next"})
	}
	b.archive(t, entries)
	resumed, err := b.FollowTranscript(ctx, streamRequest(b, &pb.FollowTranscriptRequest{After: cursor}))
	require.NoError(t, err)
	t.Cleanup(func() { _ = resumed.Close() })
	pos := cursor.Position
	for resumed.Receive() {
		assert.LessOrEqual(t, len(resumed.Msg().Entries), 32)
		for _, e := range resumed.Msg().Entries {
			pos++
			assert.Equal(t, pos, e.Position)
		}
		assert.Equal(t, pos, resumed.Msg().Cursor.Position)
	}
	require.NoError(t, resumed.Err())
	assert.Equal(t, int64(len(entries)), pos)
	entries[3].Text = "replacement"
	b.archive(t, entries)
	_, err = b.GetTranscript(ctx, connect.NewRequest(&pb.GetTranscriptRequest{Agent: "a1", Before: cursor}))
	assert.Equal(t, connect.CodeOutOfRange, connect.CodeOf(err))
	stale, err := b.FollowTranscript(ctx, streamRequest(b, &pb.FollowTranscriptRequest{After: cursor}))
	require.NoError(t, err)
	require.False(t, stale.Receive())
	assert.Equal(t, connect.CodeOutOfRange, connect.CodeOf(stale.Err()))
	require.NoError(t, stale.Close())
}

func TestWebActivityPagedReplay(t *testing.T) {
	t.Parallel()
	b := openBrowser(t, testPaths(t))
	ctx := testwait.Context(t, "the web reads")
	snap := b.dashboard(t)
	var seqs []int64
	for range 70 {
		seq, err := b.d.state.Events.Append(ctx, &state.NewEvent{Type: "message.queued", Agent: "worker"})
		require.NoError(t, err)
		seqs = append(seqs, seq)
	}
	st := b.activity(t, ctx, snap.Cursor)
	for len(seqs) > 0 {
		require.True(t, st.Receive())
		batch := st.Msg()
		require.NotEmpty(t, batch.Events)
		require.LessOrEqual(t, len(batch.Events), 32)
		for _, e := range batch.Events {
			require.Equal(t, seqs[0], e.Seq)
			assert.Equal(t, "message.queued", e.Kind)
			seqs = seqs[1:]
		}
		assert.Equal(t, batch.Events[len(batch.Events)-1].Seq, batch.Cursor)
	}
}

func TestWebMissingTranscript(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	b := openBrowser(t, p)
	ctx := t.Context()
	req := connect.NewRequest(&pb.GetTranscriptRequest{Agent: "a1"})
	_, err := b.GetTranscript(ctx, req)
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
	liveAgent(t, b.d, p, "1")
	empty, err := b.GetTranscript(ctx, req)
	require.NoError(t, err)
	assert.Empty(t, empty.Msg.Entries)
	assert.Zero(t, empty.Msg.Cursor.Position)
	stream, err := b.FollowTranscript(ctx, streamRequest(b, &pb.FollowTranscriptRequest{After: empty.Msg.Cursor}))
	require.NoError(t, err)
	t.Cleanup(func() { _ = stream.Close() })
	require.True(t, stream.Receive())
	require.Empty(t, stream.Msg().Entries)
	require.NoError(t, b.stop())
	assert.False(t, stream.Receive())
	require.Error(t, stream.Err())
}
