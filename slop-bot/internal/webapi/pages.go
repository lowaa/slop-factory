package webapi

import (
	"context"
	"net/http"

	"connectrpc.com/connect"
	webv1 "github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1"
)

// Page is one web page on the listener's origin that the landing page at /
// can offer. Adding a page is one more entry in Server.Pages.
type Page struct {
	// ID is stable for a page to recognise itself by in ListPages.
	ID string
	// Name and Summary (one line on what the page is for) are what the
	// landing page shows.
	Name, Summary string
	// Path is where the page lives on this origin.
	Path string
	// Available reports whether the page is enabled and built. It runs on
	// every request, so a page built after the daemon started shows up
	// without a restart.
	Available func() bool
}

// consolePath is the management page's home. It answered at / before the
// landing page did, so its old links (/?view=…) are redirected here.
const consolePath = "/manage/"

// The management page's name and line live only here: the user may still
// rename it.
func consolePage() Page {
	return Page{
		ID: "console", Name: "Console", Summary: "Run your agents and answer their questions",
		Path: consolePath, Available: func() bool { return Bundled },
	}
}

func (s *service) availablePages() []Page {
	if s.pages == nil {
		return nil
	}
	var out []Page
	for _, p := range s.pages() {
		if p.Available() {
			out = append(out, p)
		}
	}
	return out
}

func (s *service) ListPages(context.Context, *connect.Request[webv1.ListPagesRequest]) (*connect.Response[webv1.ListPagesResponse], error) {
	res := &webv1.ListPagesResponse{}
	for _, p := range s.availablePages() {
		res.Pages = append(res.Pages, &webv1.WebPage{Id: p.ID, Name: p.Name, Summary: p.Summary, Path: p.Path})
	}
	return connect.NewResponse(res), nil
}

// serveRoot answers /. The landing page takes no query, so one there is an
// old management link. One page needs no choosing. The redirects are 302s:
// where / leads changes as pages are built or the config changes, and a
// browser keeps a permanent redirect.
func (s *service) serveRoot(w http.ResponseWriter, r *http.Request) {
	pages := s.availablePages()
	if r.URL.RawQuery != "" {
		for _, p := range pages {
			if p.ID == "console" {
				http.Redirect(w, r, withQuery(p.Path, r), http.StatusFound) // #nosec G710 -- a registered page's path on this origin; only the query is the request's
				return
			}
		}
	}
	if len(pages) == 1 {
		http.Redirect(w, r, pages[0].Path, http.StatusFound) // #nosec G710 -- a registered page's path on this origin
		return
	}
	serveLanding(w, r, s.exposed)
}

func withQuery(path string, r *http.Request) string {
	if r.URL.RawQuery == "" {
		return path
	}
	return path + "?" + r.URL.RawQuery
}
