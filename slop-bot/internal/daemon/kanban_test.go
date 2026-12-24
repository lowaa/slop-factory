package daemon

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/testwait"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	pb "github.com/lowaa/slop-factory/slop-bot/internal/api/gen/slopbot/v1"
	pbconnect "github.com/lowaa/slop-factory/slop-bot/internal/api/gen/slopbot/v1/slopbotv1connect"
	"github.com/lowaa/slop-factory/slop-bot/internal/artifact"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	webv1 "github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1/webv1connect"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi/webapitest"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

const pngHead = "\x89PNG\r\n\x1a\n"

// kanbanPage calls the daemon the way the kanban page does.
type kanbanPage struct {
	t        *testing.T
	d        *Daemon
	p        *paths.Paths
	base     string
	http     *http.Client
	stop     func() error
	tickets  pbconnect.TicketServiceClient
	daemon   pbconnect.DaemonServiceClient
	messages pbconnect.MessageServiceClient
	observe  pbconnect.ObserveServiceClient
	images   pbconnect.AttachmentServiceClient
}

func newKanbanPage(t *testing.T, cfg string, set func(*config.Config)) *kanbanPage {
	t.Helper()
	p := testPaths(t)
	d := newDaemonWithConfig(t, p, []byte("user: ada\nharnesses: {claude-code: {}}\n"+cfg))
	d.opts.Config.Web.Enabled, d.opts.Config.Web.Listen = true, "127.0.0.1:0"
	if set != nil {
		set(d.opts.Config)
	}
	stop := run(t, d, p)
	client := &http.Client{Transport: &http.Transport{}, Timeout: testwait.Limit}
	t.Cleanup(client.CloseIdleConnections)
	base := "http://" + d.WebAddr()
	page := webapitest.Client(client, base)
	return &kanbanPage{
		t: t, d: d, p: p, base: base, http: client, stop: stop,
		tickets: pbconnect.NewTicketServiceClient(page), daemon: pbconnect.NewDaemonServiceClient(page),
		messages: pbconnect.NewMessageServiceClient(page), observe: pbconnect.NewObserveServiceClient(page),
		images: pbconnect.NewAttachmentServiceClient(page),
	}
}

func (k *kanbanPage) do(method, path string) (int, http.Header, []byte) {
	k.t.Helper()
	req, err := http.NewRequestWithContext(k.t.Context(), method, k.base+path, nil)
	require.NoError(k.t, err)
	resp, err := k.http.Do(req)
	require.NoError(k.t, err)
	defer func() { _ = resp.Body.Close() }()
	out, err := io.ReadAll(resp.Body)
	require.NoError(k.t, err)
	return resp.StatusCode, resp.Header, out
}

func (k *kanbanPage) ticket(title string) *pb.Ticket {
	k.t.Helper()
	res, err := k.tickets.CreateTicket(k.t.Context(), &pb.CreateTicketRequest{Title: title, Status: "open"})
	require.NoError(k.t, err)
	return res.GetTicket()
}

func (k *kanbanPage) upload(in *api.NewImage) (*pb.UploadAttachmentResponse, error) {
	return k.images.UploadAttachment(k.t.Context(), &pb.UploadAttachmentRequest{
		Filename: in.Filename, ContentType: in.ContentType, Data: in.Data, Ticket: in.Ticket,
	})
}

func (k *kanbanPage) uploaded(in *api.NewImage) *pb.UploadAttachmentResponse {
	k.t.Helper()
	res, err := k.upload(in)
	require.NoError(k.t, err)
	return res
}

func (k *kanbanPage) remove(ticket string) {
	k.t.Helper()
	_, err := k.tickets.DeleteTicket(k.t.Context(), &pb.DeleteTicketRequest{Id: ticket})
	require.NoError(k.t, err)
}

func image(ticket, data string) *api.NewImage {
	return &api.NewImage{Filename: "shot.png", ContentType: "image/png", Ticket: ticket, Data: base64.StdEncoding.EncodeToString([]byte(data))}
}

func TestAnUploadedImageIsServedUntilItsTicketIsDeleted(t *testing.T) {
	t.Parallel()
	k := newKanbanPage(t, "", nil)
	tk, other := k.ticket("one"), k.ticket("two")
	big := pngHead + strings.Repeat("x", 2<<20)
	mine := k.uploaded(image(tk.GetId(), big))
	theirs := k.uploaded(image(other.GetId(), pngHead))
	loose := k.uploaded(image("", pngHead))

	status, h, body := k.do(http.MethodGet, mine.GetUrl())
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, big, string(body))
	assert.Equal(t, "image/png", h.Get("Content-Type"))
	assert.Contains(t, h.Get("Content-Security-Policy"), "sandbox")

	k.remove(tk.GetId())
	status, _, _ = k.do(http.MethodGet, mine.GetUrl())
	assert.Equal(t, http.StatusNotFound, status, "it goes with its ticket")
	for _, kept := range []string{theirs.GetUrl(), loose.GetUrl()} {
		status, _, _ = k.do(http.MethodGet, kept)
		assert.Equal(t, http.StatusOK, status)
	}
}

func TestAnAgentsImageGoesOnItsOwnTicket(t *testing.T) {
	t.Parallel()
	k := newKanbanPage(t, "", nil)
	tk, other := k.ticket("one"), k.ticket("two")
	agent := liveAgent(t, k.d, k.p, tk.GetId())
	img, err := control.Call(t.Context(), agent, api.UploadAttachmentRoute, image("", pngHead))
	require.NoError(t, err)
	stored, err := k.d.artifacts.Show(t.Context(), ident.UserPrincipal(), strings.TrimSuffix(img.ID, ".png"))
	require.NoError(t, err)
	assert.Equal(t, tk.GetId(), stored.Ticket)
	_, err = control.Call(t.Context(), agent, api.UploadAttachmentRoute, image(other.GetId(), pngHead))
	require.ErrorIs(t, err, artifact.ErrScope)
}

// deletedMeanwhile is the artifact store, with the image's ticket deleted
// just before the image is stored.
type deletedMeanwhile struct {
	*artifact.Store
	remove func()
}

func (s *deletedMeanwhile) AttachToTicket(ctx context.Context, by ident.Principal, ticket ident.TicketID, u *artifact.Upload) (*artifact.Revision, error) {
	s.remove()
	return s.Store.AttachToTicket(ctx, by, ticket, u)
}

// ticketReader is the ticket system, read as the service reads it.
type ticketReader struct{ system tickets.TicketingSystem }

func (r ticketReader) Get(ctx context.Context, id ident.TicketID) (*tickets.Ticket, *tickets.BlockerSet, error) {
	t, err := r.system.Get(ctx, id)
	return t, nil, err
}

func TestAnImageForATicketDeletedMeanwhileIsNotKept(t *testing.T) {
	t.Parallel()
	k := newKanbanPage(t, "", func(c *config.Config) {
		c.Artifacts = config.ArtifactLimits{MaxBytes: 64, TotalBytes: int64(len(pngHead))}
	})
	tk := k.ticket("one")
	routes := &attachmentRoutes{tickets: ticketReader{k.d.tickets}, store: &deletedMeanwhile{Store: k.d.artifacts, remove: func() {
		k.remove(tk.GetId())
	}}}
	r := &control.Request{Request: httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/attachments", nil), By: ident.UserPrincipal()}
	_, err := routes.upload(r, image(tk.GetId(), pngHead))
	require.ErrorIs(t, err, tickets.ErrNotFound)
	// The quota holds one image, so this fits only if that one is gone.
	k.uploaded(image("", pngHead))
}

func TestAnImageThatCantBeKeptSaysWhy(t *testing.T) {
	t.Parallel()
	k := newKanbanPage(t, "", func(c *config.Config) { c.Artifacts = config.ArtifactLimits{MaxBytes: 64, TotalBytes: 64} })
	tk := k.ticket("one")
	for name, c := range map[string]struct {
		in   *api.NewImage
		code connect.Code
		says string
	}{
		"not an image":      {image(tk.GetId(), "<svg onload='x'/>"), connect.CodeInvalidArgument, "only png, jpeg, gif and webp"},
		"empty":             {image(tk.GetId(), ""), connect.CodeInvalidArgument, "only png, jpeg, gif and webp"},
		"not base64":        {&api.NewImage{Filename: "a.png", Data: "%"}, connect.CodeInvalidArgument, "base64"},
		"too large":         {image(tk.GetId(), pngHead+strings.Repeat("x", api.MaxAttachmentBytes)), connect.CodeInvalidArgument, "larger than 8 MiB"},
		"no such ticket":    {image("999", pngHead), connect.CodeNotFound, "999"},
		"over a file limit": {image(tk.GetId(), pngHead+strings.Repeat("x", 64)), connect.CodeInvalidArgument, "64 bytes"},
	} {
		_, err := k.upload(c.in)
		assert.Equal(t, c.code, connect.CodeOf(err), name)
		assert.ErrorContains(t, err, c.says, name)
	}
	k.uploaded(image(tk.GetId(), pngHead+strings.Repeat("x", 40)))
	_, err := k.upload(image(tk.GetId(), pngHead+strings.Repeat("x", 40)))
	assert.Equal(t, connect.CodeResourceExhausted, connect.CodeOf(err))
	assert.ErrorContains(t, err, "quota")
}

func TestTheImagePathServesOnlyImages(t *testing.T) {
	t.Parallel()
	k := newKanbanPage(t, "", nil)
	private, err := k.d.artifacts.Attach(t.Context(), ident.UserPrincipal(), &artifact.Upload{Title: "notes", Size: 5, Body: strings.NewReader("hello")})
	require.NoError(t, err)
	published, err := control.Call(t.Context(), liveAgent(t, k.d, k.p, k.ticket("one").GetId()), api.ArtifactAddRoute,
		&api.Upload{Body: strings.NewReader(pngHead)}, control.Query(url.Values{"title": {"shot"}, "size": {strconv.Itoa(len(pngHead))}}))
	require.NoError(t, err)
	// Uploaded before images went into the store.
	old := "0123456789abcdef0123456789abcdef.png"
	require.NoError(t, os.MkdirAll(k.d.attachmentsDir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(k.d.attachmentsDir, old), []byte(pngHead), 0o600))
	for path, want := range map[string]int{
		old:                   http.StatusOK,
		private.ID + ".png":   http.StatusNotFound,
		private.ID:            http.StatusNotFound,
		published.ID + ".png": http.StatusNotFound,
		"00000000-0000-4000-8000-000000000000.png": http.StatusNotFound,
		"..%2fstate.db": http.StatusNotFound,
	} {
		status, _, _ := k.do(http.MethodGet, "/v1/attachments/"+path)
		assert.Equal(t, want, status, path)
	}
	status, _, _ := k.do(http.MethodPost, "/v1/attachments/"+old)
	assert.Equal(t, http.StatusNotFound, status)
}

func TestLeftoverWorkflowRowsShowOnlyWhileTheWorkflowIsOn(t *testing.T) {
	t.Parallel()
	for name, on := range map[string]bool{"on": true, "off": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cfg := "workflow: {enabled: false}\n"
			if on {
				cfg = "workflow: {enabled: true}\n"
			}
			k := newKanbanPage(t, cfg, nil)
			raw, err := k.d.tickets.Create(context.Background(), ident.UserPrincipal(), &tickets.NewTicket{Title: "epic", Status: tickets.StatusOpen})
			require.NoError(t, err)
			_, err = k.d.tickets.ImportWorkflow(context.Background(), ident.UserPrincipal(), &tickets.Workflow{
				Ticket: raw.ID, Stage: tickets.StageInReview,
				Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic},
			})
			require.NoError(t, err)
			st, err := k.daemon.GetStatus(t.Context(), &pb.GetStatusRequest{})
			require.NoError(t, err)
			assert.Equal(t, on, st.GetStatus().GetWorkflow())
			list, err := k.tickets.ListTickets(t.Context(), &pb.ListTicketsRequest{})
			require.NoError(t, err)
			require.Len(t, list.GetTickets(), 1)
			one, err := k.tickets.GetTicket(t.Context(), &pb.GetTicketRequest{Id: string(raw.ID)})
			require.NoError(t, err)
			for _, got := range []*pb.Ticket{list.GetTickets()[0], one.GetTicket()} {
				// A workflow row is with the ticket in ticketing: an explicit
				// workflow ticket uses the chart even when the default is off.
				require.NotNil(t, got.GetWorkflow())
				assert.Equal(t, "in_review", got.GetWorkflow().GetStage())
			}
		})
	}
}

func TestAnUrgentReasonIsNeverDropped(t *testing.T) {
	t.Parallel()
	k := newKanbanPage(t, "", nil)
	id := k.ticket("one").GetId()
	_, err := k.tickets.UpdateTicket(t.Context(), &pb.UpdateTicketRequest{Id: id, UrgentReason: "main is red"})
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	assert.ErrorContains(t, err, "needs urgent")
	for _, why := range []string{"main is red", "the build is broken"} {
		got, err := k.tickets.UpdateTicket(t.Context(), &pb.UpdateTicketRequest{Id: id, Urgent: new(true), UrgentReason: why})
		require.NoError(t, err)
		assert.Equal(t, why, got.GetTicket().GetUrgentReason())
	}
}

func TestTheActivityListHoldsWhatHappenedToTicketsAndAgents(t *testing.T) {
	t.Parallel()
	k := newKanbanPage(t, "", nil)
	k.ticket("one")
	k.ticket("two")
	list := func(limit int64) ([]*pb.Event, error) {
		res, err := k.daemon.ListActivity(t.Context(), &pb.ListActivityRequest{Limit: limit})
		return res.GetEvents(), err
	}
	require.Eventually(t, func() bool {
		evs, err := list(0)
		return err == nil && len(evs) == 2
	}, testwait.Limit, 20*time.Millisecond)

	asked, err := k.d.state.Events.Append(t.Context(), &state.NewEvent{Type: state.EventType(api.EventAsked), Agent: "a1", Payload: json.RawMessage(`{"question":"?"}`)})
	require.NoError(t, err)
	// Enough of what the list leaves out to fill it, were that counted.
	for range maxActivity {
		_, err = k.d.state.Events.Append(t.Context(), &state.NewEvent{Type: "message.queued", Agent: "a1"})
		require.NoError(t, err)
	}
	evs, err := list(0)
	require.NoError(t, err)
	require.Len(t, evs, 3)
	assert.Equal(t, asked, evs[0].GetSeq(), "newest first")
	assert.Greater(t, evs[1].GetSeq(), evs[2].GetSeq())
	assert.JSONEq(t, `{"question":"?"}`, string(evs[0].GetPayload()))
	one, err := list(1)
	require.NoError(t, err)
	require.Len(t, one, 1)
	assert.Equal(t, asked, one[0].GetSeq())
	_, err = list(-1)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
}

// What the page has no use for can't be called from a browser at all.
func TestTheWebServesOnlyThePagesCalls(t *testing.T) {
	t.Parallel()
	k := newKanbanPage(t, "", nil)
	served := map[string]bool{}
	for _, r := range k.d.server.Routes() {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, k.base+"/api"+r.Procedure, strings.NewReader("not a message"))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", k.base)
		req.Header.Set("Connect-Protocol-Version", "1")
		res, err := k.http.Do(req)
		require.NoError(t, err)
		require.NoError(t, res.Body.Close())
		if res.StatusCode != http.StatusNotFound {
			served[r.Procedure] = true
		}
	}
	want := map[string]bool{}
	for _, name := range []string{
		"TicketService/ListTickets", "TicketService/GetTicket", "TicketService/CreateTicket", "TicketService/UpdateTicket",
		"TicketService/DeleteTicket", "TicketService/AssignTicket", "TicketService/CommentOnTicket", "TicketService/ReviewDecision",
		"DaemonService/GetStatus", "DaemonService/ListActivity", "MessageService/GetInbox", "MessageService/GetInboxLog",
		"MessageService/AckInbox", "MessageService/Tell", "ObserveService/StreamTranscript", "AttachmentService/UploadAttachment",
	} {
		want["/slopbot.v1."+name] = true
	}
	assert.Equal(t, want, served)
}

// Another site's page can't make the kanban's calls, nor can a form post.
func TestTheKanbansCallsAreForItsOwnPage(t *testing.T) {
	t.Parallel()
	k := newKanbanPage(t, "", nil)
	post := func(headers map[string]string) int {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, k.base+"/api"+pbconnect.TicketServiceCreateTicketProcedure, strings.NewReader(`{"title":"x"}`))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		for name, v := range headers {
			req.Header.Set(name, v)
		}
		res, err := k.http.Do(req)
		require.NoError(t, err)
		require.NoError(t, res.Body.Close())
		return res.StatusCode
	}
	for name, headers := range map[string]map[string]string{
		"another site":       {"Origin": "http://evil.example", "Connect-Protocol-Version": "1"},
		"a cross-site fetch": {"Origin": k.base, "Sec-Fetch-Site": "cross-site", "Connect-Protocol-Version": "1"},
		"no origin":          {"Connect-Protocol-Version": "1"},
		"no preflight":       {"Origin": k.base},
	} {
		assert.Equal(t, http.StatusForbidden, post(headers), name)
	}
	list, err := k.tickets.ListTickets(t.Context(), &pb.ListTicketsRequest{})
	require.NoError(t, err)
	assert.Empty(t, list.GetTickets())
	assert.Equal(t, http.StatusOK, post(map[string]string{"Origin": k.base, "Connect-Protocol-Version": "1"}))
	list, err = k.tickets.ListTickets(t.Context(), &pb.ListTicketsRequest{})
	require.NoError(t, err)
	require.Len(t, list.GetTickets(), 1)
	assert.Equal(t, "user", list.GetTickets()[0].GetCreatedBy().GetKind())
}

func TestTheLargestImageCanBeUploaded(t *testing.T) {
	t.Parallel()
	k := newKanbanPage(t, "", nil)
	got := k.uploaded(image("", pngHead+strings.Repeat("x", api.MaxAttachmentBytes-len(pngHead))))
	assert.Equal(t, int64(api.MaxAttachmentBytes), got.GetSize())
	_, err := k.upload(&api.NewImage{Filename: "a.png", Data: strings.Repeat("A", 13<<20)})
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	assert.ErrorContains(t, err, "larger than the limit", "more than any image needs isn't read")
}

func (k *kanbanPage) follow(agent string) *webapitest.Stream[pb.StreamTranscriptResponse] {
	k.t.Helper()
	from, err := k.observe.StreamTranscript(k.t.Context(), &pb.StreamTranscriptRequest{Target: agent, Follow: true})
	require.NoError(k.t, err)
	s := webapitest.Read[pb.StreamTranscriptResponse](from)
	require.True(k.t, s.Receive(), "the stream opens before there is anything to send: %v", s.Err())
	require.NotNil(k.t, s.Msg().GetOpened())
	return s
}

func TestAFollowedTranscriptEndsWithItsAgent(t *testing.T) {
	t.Parallel()
	k := newKanbanPage(t, "", nil)
	liveAgent(t, k.d, k.p, k.ticket("one").GetId())
	s := k.follow("a1")
	_, err := k.d.state.Events.Append(t.Context(), &state.NewEvent{Type: state.EventType(api.EventFinished), Agent: "a1"})
	require.NoError(t, err)
	assert.False(t, s.Receive())
	assert.NoError(t, s.Err(), "a clean end: there is no more to come")
}

func TestTheDaemonStopsWithAPageFollowing(t *testing.T) {
	t.Parallel()
	k := newKanbanPage(t, "", nil)
	liveAgent(t, k.d, k.p, k.ticket("one").GetId())
	s := k.follow("a1")
	require.NoError(t, k.stop())
	assert.False(t, s.Receive())
	assert.Equal(t, connect.CodeUnavailable, connect.CodeOf(s.Err()), "so the page resumes it")
}

func TestTheKanbanPageIsServedFromItsBuild(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "index.html"), []byte("the page"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.js"), []byte("the code"), 0o600))
	k := newKanbanPage(t, "", func(c *config.Config) { c.Web.UIDir = dir })
	for path, want := range map[string]string{"/kanban/": "the page", "/kanban": "the page", "/kanban/app.js": "the code", "/kanban/nope": "the page"} {
		status, h, body := k.do(http.MethodGet, path)
		assert.Equal(t, http.StatusOK, status, path)
		assert.Equal(t, want, string(body), path)
		assert.Contains(t, h.Get("Content-Security-Policy"), "script-src 'self'", path)
	}
}

func TestTheKanbanCanBeTurnedOff(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "index.html"), []byte("the page"), 0o600))
	off := false
	k := newKanbanPage(t, "", func(c *config.Config) { c.Web.Kanban, c.Web.UIDir = &off, dir })
	for _, path := range []string{"/kanban/", "/kanban", "/kanban/app.js"} {
		status, _, _ := k.do(http.MethodGet, path)
		assert.Equal(t, http.StatusNotFound, status, path)
	}
	_, err := k.tickets.ListTickets(t.Context(), &pb.ListTicketsRequest{})
	require.Error(t, err, "its calls go with it")
	pages, err := webv1connect.NewWebServiceClient(webapitest.Client(k.http, k.base)).ListPages(t.Context(), &webv1.ListPagesRequest{})
	require.NoError(t, err)
	for _, page := range pages.GetPages() {
		assert.NotEqual(t, "kanban", page.GetId())
	}
}

func TestGitHubTicketsLinkToTheirIssue(t *testing.T) {
	t.Parallel()
	v := &views{githubProjects: map[string]string{"app": "ada/app"}}
	ts := []api.Ticket{{ID: "app:7"}, {ID: "lib:8"}, {ID: "9"}, {ID: "app:x"}}
	v.withWorkflow(t.Context(), ts)
	assert.Equal(t, &api.GitHubIssue{Repo: "ada/app", Number: 7, URL: "https://github.com/ada/app/issues/7"}, ts[0].GitHubIssue)
	assert.Equal(t, &api.GitHubIssue{Repo: "lib", Number: 8}, ts[1].GitHubIssue)
	assert.Nil(t, ts[2].GitHubIssue)
	assert.Nil(t, ts[3].GitHubIssue)
}
