package daemon

import (
	"bytes"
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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/artifact"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/slop-bot/internal/testwait"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

const pngHead = "\x89PNG\r\n\x1a\n"

// kanbanPage calls the daemon the way the kanban page does.
type kanbanPage struct {
	t    *testing.T
	d    *Daemon
	p    *paths.Paths
	base string
	http *http.Client
}

func newKanbanPage(t *testing.T, cfg string, set func(*config.Config)) *kanbanPage {
	t.Helper()
	p := testPaths(t)
	d := newDaemonWithConfig(t, p, []byte("user: ada\nharnesses: {claude-code: {}}\n"+cfg))
	d.opts.Config.Web.Enabled, d.opts.Config.Web.Listen = true, "127.0.0.1:0"
	if set != nil {
		set(d.opts.Config)
	}
	run(t, d, p)
	client := &http.Client{Transport: &http.Transport{}, Timeout: testwait.Limit}
	t.Cleanup(client.CloseIdleConnections)
	return &kanbanPage{t: t, d: d, p: p, base: "http://" + d.WebAddr(), http: client}
}

func (k *kanbanPage) do(method, path string, in any) (int, http.Header, []byte) {
	k.t.Helper()
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		require.NoError(k.t, err)
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(k.t.Context(), method, k.base+path, body)
	require.NoError(k.t, err)
	req.Header.Set("Content-Type", "application/json")
	resp, err := k.http.Do(req)
	require.NoError(k.t, err)
	defer func() { _ = resp.Body.Close() }()
	out, err := io.ReadAll(resp.Body)
	require.NoError(k.t, err)
	return resp.StatusCode, resp.Header, out
}

func (k *kanbanPage) call(method, path string, in, out any) {
	k.t.Helper()
	status, _, body := k.do(method, path, in)
	require.Less(k.t, status, 300, string(body))
	if out != nil {
		require.NoError(k.t, json.Unmarshal(body, out))
	}
}

func (k *kanbanPage) ticket(title string) *api.Ticket {
	k.t.Helper()
	tk := new(api.Ticket)
	k.call(http.MethodPost, "/kanban/v1/tickets", &api.NewTicket{Title: title, Status: "open"}, tk)
	return tk
}

func image(ticket, data string) *api.NewImage {
	return &api.NewImage{Filename: "shot.png", ContentType: "image/png", Ticket: ticket, Data: base64.StdEncoding.EncodeToString([]byte(data))}
}

func TestAnUploadedImageIsServedUntilItsTicketIsDeleted(t *testing.T) {
	t.Parallel()
	k := newKanbanPage(t, "", nil)
	tk, other := k.ticket("one"), k.ticket("two")
	big := pngHead + strings.Repeat("x", 2<<20)
	var mine, theirs, loose api.Image
	k.call(http.MethodPost, "/kanban/v1/attachments", image(tk.ID, big), &mine)
	k.call(http.MethodPost, "/kanban/v1/attachments", image(other.ID, pngHead), &theirs)
	k.call(http.MethodPost, "/kanban/v1/attachments", image("", pngHead), &loose)

	status, h, body := k.do(http.MethodGet, mine.URL, nil)
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, big, string(body))
	assert.Equal(t, "image/png", h.Get("Content-Type"))
	assert.Contains(t, h.Get("Content-Security-Policy"), "sandbox")

	k.call(http.MethodDelete, "/kanban/v1/tickets/"+tk.ID, nil, nil)
	status, _, _ = k.do(http.MethodGet, mine.URL, nil)
	assert.Equal(t, http.StatusNotFound, status, "it goes with its ticket")
	for _, kept := range []string{theirs.URL, loose.URL} {
		status, _, _ = k.do(http.MethodGet, kept, nil)
		assert.Equal(t, http.StatusOK, status)
	}
}

func TestAnAgentsImageGoesOnItsOwnTicket(t *testing.T) {
	t.Parallel()
	k := newKanbanPage(t, "", nil)
	tk, other := k.ticket("one"), k.ticket("two")
	agent := liveAgent(t, k.d, k.p, tk.ID)
	img, err := control.Call(t.Context(), agent, api.UploadAttachmentRoute, image("", pngHead))
	require.NoError(t, err)
	stored, err := k.d.artifacts.Show(t.Context(), ident.UserPrincipal(), strings.TrimSuffix(img.ID, ".png"))
	require.NoError(t, err)
	assert.Equal(t, tk.ID, stored.Ticket)
	_, err = control.Call(t.Context(), agent, api.UploadAttachmentRoute, image(other.ID, pngHead))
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
		k.call(http.MethodDelete, "/kanban/v1/tickets/"+tk.ID, nil, nil)
	}}}
	r := &control.Request{Request: httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/attachments", nil), By: ident.UserPrincipal()}
	_, err := routes.upload(r, image(tk.ID, pngHead))
	require.ErrorIs(t, err, tickets.ErrNotFound)
	// The quota holds one image, so this fits only if that one is gone.
	k.call(http.MethodPost, "/kanban/v1/attachments", image("", pngHead), nil)
}

func TestAnImageThatCantBeKeptSaysWhy(t *testing.T) {
	t.Parallel()
	k := newKanbanPage(t, "", func(c *config.Config) { c.Artifacts = config.ArtifactLimits{MaxBytes: 64, TotalBytes: 64} })
	tk := k.ticket("one")
	for name, c := range map[string]struct {
		in     *api.NewImage
		status int
		says   string
	}{
		"not an image":      {image(tk.ID, "<svg onload='x'/>"), http.StatusBadRequest, "only png, jpeg, gif and webp"},
		"empty":             {image(tk.ID, ""), http.StatusBadRequest, "only png, jpeg, gif and webp"},
		"not base64":        {&api.NewImage{Filename: "a.png", Data: "%"}, http.StatusBadRequest, "base64"},
		"too large":         {image(tk.ID, pngHead+strings.Repeat("x", api.MaxAttachmentBytes)), http.StatusBadRequest, "larger than 8 MiB"},
		"no such ticket":    {image("999", pngHead), http.StatusNotFound, "999"},
		"over a file limit": {image(tk.ID, pngHead+strings.Repeat("x", 64)), http.StatusBadRequest, "64 bytes"},
	} {
		status, _, body := k.do(http.MethodPost, "/kanban/v1/attachments", c.in)
		assert.Equal(t, c.status, status, name)
		assert.Contains(t, string(body), c.says, name)
	}
	k.call(http.MethodPost, "/kanban/v1/attachments", image(tk.ID, pngHead+strings.Repeat("x", 40)), nil)
	status, _, body := k.do(http.MethodPost, "/kanban/v1/attachments", image(tk.ID, pngHead+strings.Repeat("x", 40)))
	assert.Equal(t, http.StatusRequestEntityTooLarge, status)
	assert.Contains(t, string(body), "quota")
}

func TestTheImagePathServesOnlyImages(t *testing.T) {
	t.Parallel()
	k := newKanbanPage(t, "", nil)
	private, err := k.d.artifacts.Attach(t.Context(), ident.UserPrincipal(), &artifact.Upload{Title: "notes", Size: 5, Body: strings.NewReader("hello")})
	require.NoError(t, err)
	published, err := control.Call(t.Context(), liveAgent(t, k.d, k.p, k.ticket("one").ID), api.ArtifactAddRoute,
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
		status, _, _ := k.do(http.MethodGet, "/v1/attachments/"+path, nil)
		assert.Equal(t, want, status, path)
	}
	status, _, _ := k.do(http.MethodPost, "/v1/attachments/"+old, nil)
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
			tk := api.Ticket{ID: string(raw.ID)}
			_, err = k.d.tickets.ImportWorkflow(context.Background(), ident.UserPrincipal(), &tickets.Workflow{
				Ticket: raw.ID, Stage: tickets.StageInReview,
				Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic},
			})
			require.NoError(t, err)
			var st api.Status
			k.call(http.MethodGet, "/kanban/v1/status", nil, &st)
			assert.Equal(t, on, st.Workflow)
			var list []api.Ticket
			k.call(http.MethodGet, "/kanban/v1/tickets", nil, &list)
			require.Len(t, list, 1)
			var one api.Ticket
			k.call(http.MethodGet, "/kanban/v1/tickets/"+tk.ID, nil, &one)
			for _, got := range []api.Ticket{list[0], one} {
				// A workflow row is with the ticket in ticketing: an explicit
				// workflow ticket uses the chart even when the default is off.
				require.NotNil(t, got.Workflow)
				assert.Equal(t, "in_review", got.Workflow.Stage)
			}
		})
	}
}

func TestAnUrgentReasonIsNeverDropped(t *testing.T) {
	t.Parallel()
	k := newKanbanPage(t, "", nil)
	tk := k.ticket("one")
	path := "/kanban/v1/tickets/" + tk.ID
	status, _, body := k.do(http.MethodPatch, path, &api.TicketChange{UrgentReason: "main is red"})
	assert.Equal(t, http.StatusBadRequest, status)
	assert.Contains(t, string(body), "needs urgent")
	var got api.Ticket
	k.call(http.MethodPatch, path, &api.TicketChange{Urgent: new(true), UrgentReason: "main is red"}, &got)
	k.call(http.MethodPatch, path, &api.TicketChange{Urgent: new(true), UrgentReason: "the build is broken"}, &got)
	assert.Equal(t, "the build is broken", got.UrgentReason)
}

func TestTheActivityFeedHoldsTicketChanges(t *testing.T) {
	t.Parallel()
	k := newKanbanPage(t, "", nil)
	k.ticket("one")
	k.ticket("two")
	require.Eventually(t, func() bool {
		var evs []api.Event
		k.call(http.MethodGet, "/kanban/v1/activity", nil, &evs)
		return len(evs) == 2 && evs[0].Seq > evs[1].Seq
	}, testwait.Limit, 20*time.Millisecond)
	var one []api.Event
	k.call(http.MethodGet, "/kanban/v1/activity?limit=1", nil, &one)
	assert.Len(t, one, 1)
	status, _, _ := k.do(http.MethodGet, "/kanban/v1/activity?limit=x", nil)
	assert.Equal(t, http.StatusBadRequest, status)
	status, _, _ = k.do(http.MethodPost, "/kanban/v1/activity", nil)
	assert.Equal(t, http.StatusMethodNotAllowed, status)
}

func TestTheKanbanPageIsServedFromItsBuild(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "index.html"), []byte("the page"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.js"), []byte("the code"), 0o600))
	k := newKanbanPage(t, "", func(c *config.Config) { c.Web.UIDir = dir })
	for path, want := range map[string]string{"/kanban/": "the page", "/kanban": "the page", "/kanban/app.js": "the code", "/kanban/nope": "the page"} {
		status, h, body := k.do(http.MethodGet, path, nil)
		assert.Equal(t, http.StatusOK, status, path)
		assert.Equal(t, want, string(body), path)
		assert.Contains(t, h.Get("Content-Security-Policy"), "script-src 'self'", path)
	}
	bare := newKanbanPage(t, "", nil)
	_, _, body := bare.do(http.MethodGet, "/kanban/", nil)
	assert.Contains(t, string(body), "isn't built")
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
