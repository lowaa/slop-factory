//go:build !cli_only

package webapi

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1/webv1connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// pageSet stands in for the daemon's registry: each page is there or not as
// the test sets it, read on every request like the real checks.
type pageSet struct{ console, kanban bool }

func (p *pageSet) pages() []Page {
	return []Page{
		{ID: "console", Name: "Console", Summary: "Run agents", Path: consolePath, Available: func() bool { return p.console }},
		{ID: "kanban", Name: "Kanban", Summary: "See tickets", Path: "/kanban/", Available: func() bool { return p.kanban }},
	}
}

func pagesHandler(set *pageSet) http.Handler {
	return handler(&service{feed: &feed{}, pages: set.pages}, slog.New(slog.DiscardHandler))
}

func getPath(t *testing.T, h http.Handler, target string) *httptest.ResponseRecorder {
	t.Helper()
	r := browserRequest(t, "")
	r.Method = http.MethodGet
	r.Header.Del("Origin")
	u, err := r.URL.Parse(target)
	require.NoError(t, err)
	r.URL = u
	r.RequestURI = target
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestRootChoosesByAvailablePages(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		set      pageSet
		location string
	}{
		{name: "neither", set: pageSet{}},
		{name: "console only", set: pageSet{console: true}, location: "/manage/"},
		{name: "kanban only", set: pageSet{kanban: true}, location: "/kanban/"},
		{name: "both", set: pageSet{console: true, kanban: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := getPath(t, pagesHandler(&tc.set), "/")
			if tc.location != "" {
				assert.Equal(t, http.StatusFound, w.Code)
				assert.Equal(t, tc.location, w.Header().Get("Location"))
				return
			}
			require.Equal(t, http.StatusOK, w.Code)
			assert.Contains(t, w.Body.String(), "landing")
			assert.NotContains(t, w.Body.String(), "terminal-style")
		})
	}
}

func TestRootFollowsPagesBuiltLater(t *testing.T) {
	t.Parallel()
	set := &pageSet{console: true}
	h := pagesHandler(set)
	assert.Equal(t, http.StatusFound, getPath(t, h, "/").Code)
	set.kanban = true
	assert.Equal(t, http.StatusOK, getPath(t, h, "/").Code)
}

func TestOldConsoleLinksKeepTheirQuery(t *testing.T) {
	t.Parallel()
	h := pagesHandler(&pageSet{console: true, kanban: true})
	w := getPath(t, h, "/?view=work&ticket=12&part=review")
	assert.Equal(t, http.StatusFound, w.Code)
	assert.Equal(t, "/manage/?view=work&ticket=12&part=review", w.Header().Get("Location"))
	// Without the console a query has nowhere to go but the usual choice.
	w = getPath(t, pagesHandler(&pageSet{kanban: true}), "/?view=work")
	assert.Equal(t, "/kanban/", w.Header().Get("Location"))
}

func TestConsoleOnlyAtItsOwnPath(t *testing.T) {
	t.Parallel()
	h := pagesHandler(&pageSet{console: true})
	w := getPath(t, h, "/manage")
	assert.Equal(t, http.StatusMovedPermanently, w.Code)
	assert.Equal(t, "/manage/", w.Header().Get("Location"))
	assert.Equal(t, "/manage/?view=debt", getPath(t, h, "/manage?view=debt").Header().Get("Location"))
	for _, path := range []string{"/manage/", "/manage/?view=settings"} {
		w := getPath(t, h, path)
		require.Equal(t, http.StatusOK, w.Code, path)
		assert.Contains(t, w.Body.String(), "terminal-style", path)
	}
	for _, path := range []string{"/index.html", "/landing.html", "/manage/index.html"} {
		assert.Equal(t, http.StatusNotFound, getPath(t, h, path).Code, path)
	}
}

func TestLandingCarriesExposedWarning(t *testing.T) {
	t.Parallel()
	set := &pageSet{console: true, kanban: true}
	h := handler(&service{feed: &feed{}, pages: set.pages, exposed: true}, slog.New(slog.DiscardHandler))
	assert.Contains(t, getPath(t, h, "/").Body.String(), `data-exposed="true"`)
}

func TestListPagesListsOnlyAvailableInOrder(t *testing.T) {
	t.Parallel()
	list := func(set *pageSet) []map[string]string {
		r := browserRequest(t, "{}")
		r.URL.Path = "/api" + webv1connect.WebServiceListPagesProcedure
		w := httptest.NewRecorder()
		pagesHandler(set).ServeHTTP(w, r)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var res struct{ Pages []map[string]string }
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &res))
		return res.Pages
	}
	assert.Empty(t, list(&pageSet{}))
	assert.Equal(t, []map[string]string{
		{"id": "console", "name": "Console", "summary": "Run agents", "path": "/manage/"},
		{"id": "kanban", "name": "Kanban", "summary": "See tickets", "path": "/kanban/"},
	}, list(&pageSet{console: true, kanban: true}))
	assert.Equal(t, "kanban", list(&pageSet{kanban: true})[0]["id"])
}
