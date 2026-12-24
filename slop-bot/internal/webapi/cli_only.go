//go:build cli_only

package webapi

import "net/http"

func (*service) serveApp(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) }

// Without the bundled app the only page there can be is the kanban, and
// serveRoot sends / straight to it once it is built.
func (*service) serveLanding(w http.ResponseWriter, _ *http.Request) {
	http.Error(w, "No web page is enabled: set web.ui_dir to a built kanban UI.", http.StatusNotFound)
}

const Bundled = false

func (*Server) AppAddr() string { return "" }
