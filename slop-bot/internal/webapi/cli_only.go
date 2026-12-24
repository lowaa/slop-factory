//go:build cli_only

package webapi

import (
	"io/fs"
	"net/http"
)

func (*service) serveApp(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) }

// Without the bundled app the only page there can be is the kanban, and
// serveRoot sends / straight to it once it is built.
func (*service) serveLanding(w http.ResponseWriter, _ *http.Request) {
	http.Error(w, "No web page is enabled: install a build with the web pages, or set web.ui_dir to a build of the kanban.", http.StatusNotFound)
}

const Bundled = false

// KanbanFiles is nil: this binary has no kanban page.
func KanbanFiles() fs.FS { return nil }

func (*Server) AppAddr() string { return "" }
