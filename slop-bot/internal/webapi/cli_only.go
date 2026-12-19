//go:build cli_only

package webapi

import "net/http"

func serveApp(w http.ResponseWriter, r *http.Request, _ bool) { http.NotFound(w, r) }

const Bundled = false

func (*Server) AppAddr() string { return "" }
