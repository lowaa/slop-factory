package daemon

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi"
	webv1 "github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1/webv1connect"
)

// The kanban joins the landing page once it is built, with no restart.
func TestLandingOffersKanbanOnceBuilt(t *testing.T) {
	t.Parallel()
	if !webapi.Bundled {
		t.Skip("the landing page is part of the bundled web app")
	}
	p := testPaths(t)
	d := newDaemon(t, p)
	ui := t.TempDir()
	d.opts.Config.Web = config.Web{Enabled: true, Listen: "127.0.0.1:0", UIDir: ui}
	run(t, d, p)
	base := "http://" + d.web.Addr()
	client := &http.Client{
		Transport:     &http.Transport{},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	t.Cleanup(client.CloseIdleConnections)
	root := func(query string) *http.Response {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, base+"/"+query, nil)
		require.NoError(t, err)
		res, err := client.Do(req)
		require.NoError(t, err)
		require.NoError(t, res.Body.Close())
		return res
	}
	rpc := webv1connect.NewWebServiceClient(client, base+"/api")
	pageIDs := func() []string {
		req := connect.NewRequest(&webv1.ListPagesRequest{})
		req.Header().Set("Origin", base)
		res, err := rpc.ListPages(t.Context(), req)
		require.NoError(t, err)
		var ids []string
		for _, page := range res.Msg.GetPages() {
			ids = append(ids, page.GetId())
		}
		return ids
	}

	assert.Equal(t, []string{"console"}, pageIDs())
	res := root("")
	assert.Equal(t, http.StatusFound, res.StatusCode)
	assert.Equal(t, "/manage/", res.Header.Get("Location"))

	require.NoError(t, os.WriteFile(filepath.Join(ui, "index.html"), []byte("<!doctype html><title>Kanban</title>"), 0o600))
	assert.Equal(t, []string{"console", "kanban"}, pageIDs())
	assert.Equal(t, http.StatusOK, root("").StatusCode)
	res = root("?view=attention&item=q-3")
	assert.Equal(t, http.StatusFound, res.StatusCode)
	assert.Equal(t, "/manage/?view=attention&item=q-3", res.Header.Get("Location"))
}
