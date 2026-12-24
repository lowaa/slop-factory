package daemon

import (
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi"
)

const kanbanIndex = "index.html"

// kanbanUI serves the kanban page's build: the one in the binary, or the one
// in web.ui_dir for working on the page. Nil files is a binary without one.
type kanbanUI struct{ files fs.FS }

func newKanbanUI(cfg *config.Web) kanbanUI {
	if cfg.UIDir != "" {
		return kanbanUI{files: os.DirFS(cfg.UIDir)}
	}
	return kanbanUI{files: webapi.KanbanFiles()}
}

// built says there is a page to serve, so the landing page offers it.
// web.ui_dir waits for a restart, but a build or a removal shows at once.
func (k kanbanUI) built() bool {
	if k.files == nil {
		return false
	}
	st, err := fs.Stat(k.files, kanbanIndex)
	return err == nil && st.Mode().IsRegular()
}

func (k kanbanUI) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Content-Security-Policy", kanbanUIPolicy)
	// Rooting the path before cleaning it leaves no ".." for the files to see.
	name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if k.serveFile(rw, r, name) || k.serveFile(rw, r, kanbanIndex) {
		return
	}
	servePlaceholder(rw)
}

// serveFile reports whether there is such a file, and so an answer.
func (k kanbanUI) serveFile(rw http.ResponseWriter, r *http.Request, name string) bool {
	if k.files == nil {
		return false
	}
	f, err := k.files.Open(name)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return false
	}
	content, ok := f.(io.ReadSeeker)
	if !ok {
		return false
	}
	if ctype := mime.TypeByExtension(path.Ext(name)); ctype != "" {
		rw.Header().Set("Content-Type", ctype)
	}
	// Vite names these after their content.
	if strings.HasPrefix(name, "assets/") {
		rw.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	http.ServeContent(rw, r, path.Base(name), st.ModTime(), content)
	return true
}

// kanbanUIPolicy keeps the web API's frame-ancestors/base-uri lockdown but
// lets the bundled Vite app load its own scripts, styles, fonts and images.
const kanbanUIPolicy = "default-src 'self'; connect-src 'self'; img-src 'self' data: blob:; " +
	"style-src 'self' 'unsafe-inline'; script-src 'self'; frame-ancestors 'none'; base-uri 'none'; " +
	"object-src 'none'; form-action 'none'"

func servePlaceholder(rw http.ResponseWriter) {
	rw.Header().Set("Content-Type", "text/html; charset=utf-8")
	rw.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(rw, `<!doctype html><meta name="viewport" content="width=device-width,initial-scale=1"><title>slop-bot</title><body style="font-family:system-ui;margin:2rem">`+
		`<h1>slop-bot</h1><p>There is no built kanban page in <code>web.ui_dir</code>, or in this binary if that isn't set.</p></body>`)
}
