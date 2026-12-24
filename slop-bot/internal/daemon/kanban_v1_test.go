package daemon

// The HTTP/JSON routes the kanban page still calls. They go, and this file
// with them, once it has moved to the RPCs.

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/testwait"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

type v1Page struct{ *kanbanPage }

func newV1Page(t *testing.T, cfg string, set func(*config.Config)) *v1Page {
	t.Helper()
	return &v1Page{newKanbanPage(t, cfg, set)}
}

func (k *v1Page) do(method, path string, in any) (int, http.Header, []byte) {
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

func (k *v1Page) call(method, path string, in, out any) {
	k.t.Helper()
	status, _, body := k.do(method, path, in)
	require.Less(k.t, status, 300, string(body))
	if out != nil {
		require.NoError(k.t, json.Unmarshal(body, out))
	}
}

func (k *v1Page) ticket(title string) *api.Ticket {
	k.t.Helper()
	tk := new(api.Ticket)
	k.call(http.MethodPost, "/kanban/v1/tickets", &api.NewTicket{Title: title, Status: "open"}, tk)
	return tk
}

func TestV1AnUploadedImageIsServedUntilItsTicketIsDeleted(t *testing.T) {
	t.Parallel()
	k := newV1Page(t, "", nil)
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

func TestV1AnImageThatCantBeKeptSaysWhy(t *testing.T) {
	t.Parallel()
	k := newV1Page(t, "", func(c *config.Config) { c.Artifacts = config.ArtifactLimits{MaxBytes: 64, TotalBytes: 64} })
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

func TestV1LeftoverWorkflowRowsShowOnlyWhileTheWorkflowIsOn(t *testing.T) {
	t.Parallel()
	for name, on := range map[string]bool{"on": true, "off": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cfg := "workflow: {enabled: false}\n"
			if on {
				cfg = "workflow: {enabled: true}\n"
			}
			k := newV1Page(t, cfg, nil)
			raw, err := k.d.tickets.Create(context.Background(), ident.UserPrincipal(), &tickets.NewTicket{Title: "epic", Status: tickets.StatusOpen})
			require.NoError(t, err)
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
			k.call(http.MethodGet, "/kanban/v1/tickets/"+string(raw.ID), nil, &one)
			for _, got := range []api.Ticket{list[0], one} {
				// A workflow row is with the ticket in ticketing: an explicit
				// workflow ticket uses the chart even when the default is off.
				require.NotNil(t, got.Workflow)
				assert.Equal(t, "in_review", got.Workflow.Stage)
			}
		})
	}
}

func TestV1AnUrgentReasonIsNeverDropped(t *testing.T) {
	t.Parallel()
	k := newV1Page(t, "", nil)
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

func TestV1TheActivityFeedHoldsTicketChanges(t *testing.T) {
	t.Parallel()
	k := newV1Page(t, "", nil)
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
