package daemon

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/githubhook"
	"github.com/lowaa/slop-factory/slop-bot/internal/logx"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// webAPIHandler wraps the control server's routes with the web listener's
// shared-token auth and supplies the API version header, so browser clients
// don't have to know it.
func (d *Daemon) webAPIHandler() http.Handler {
	apiHandler := d.server.Handler(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/activity" {
				d.serveWebAPI(http.HandlerFunc(d.serveActivity), rw, r)
				return
			}
			d.serveWebAPI(next, rw, r)
		})
	})
	// Fill the API version header when a browser client leaves it out; the
	// control server's version check still applies to everyone else.
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Header.Get(control.APIVersionHeader) == "" {
			r2 := r.Clone(r.Context())
			r2.Header.Set(control.APIVersionHeader, strconv.Itoa(api.Version))
			r = r2
		}
		apiHandler.ServeHTTP(rw, r)
	})
}

// serveWebAPI checks the web listener's shared token (or an agent token) and
// sets the principal the control routes see.
func (d *Daemon) serveWebAPI(next http.Handler, rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if r.URL.Path == "/v1/health" {
		next.ServeHTTP(rw, r.WithContext(control.WithPrincipal(ctx, ident.UserPrincipal())))
		return
	}
	token := bearerToken(r)
	want := d.live.Current().Web.Token
	if token == "" && want == "" {
		next.ServeHTTP(rw, r.WithContext(control.WithPrincipal(ctx, ident.UserPrincipal())))
		return
	}
	if token == "" {
		writeWebError(rw, http.StatusUnauthorized, "unauthorized", "a bearer token is required")
		return
	}
	if want != "" && subtle.ConstantTimeCompare([]byte(token), []byte(want)) == 1 {
		next.ServeHTTP(rw, r.WithContext(control.WithPrincipal(ctx, ident.UserPrincipal())))
		return
	}
	p, err := tokenResolver{d.state.Agents}.AgentForTokenHash(ctx, control.HashToken(token))
	if err != nil {
		if errors.Is(err, control.ErrUnknownToken) {
			writeWebError(rw, http.StatusUnauthorized, "unauthorized", "unknown bearer token")
			return
		}
		d.opts.Logger.Warn("web: looking up a bearer token", logx.Err, err)
		writeWebError(rw, http.StatusInternalServerError, "internal", "could not check the token")
		return
	}
	next.ServeHTTP(rw, r.WithContext(control.WithPrincipal(ctx, p)))
}

func bearerToken(r *http.Request) string {
	const prefix = "Bearer "
	h := r.Header.Get("Authorization")
	if !strings.HasPrefix(h, prefix) {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(h, prefix))
}

func writeWebError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"code": code, "error": message})
}

// legacyWebHandler serves the kanban REST API, the GitHub webhook receiver
// and the optional kanban UI built from web.ui_dir. It is mounted into the
// web API's handler and only claims its own paths, leaving the upstream web
// app to serve the root.
func (d *Daemon) legacyWebHandler() func(http.ResponseWriter, *http.Request) bool {
	cfg := d.opts.Config
	mux := http.NewServeMux()
	webhookPath := cfg.Web.GitHubWebhookPath
	if webhookPath == "" {
		webhookPath = config.DefaultGitHubWebhookPath
	}
	if cfg.Web.GitHubWebhookSecret != "" {
		projects := make([]string, 0, len(cfg.Repos))
		for _, r := range cfg.Repos {
			if r.Project != "" {
				projects = append(projects, r.Project)
			}
		}
		mux.Handle(webhookPath, githubhook.NewHandler(githubhook.Options{
			Secret:       cfg.Web.GitHubWebhookSecret,
			AllowedRepos: projects,
			Logger:       d.opts.Logger,
			Dispatcher:   d.dispatchGitHub,
		}))
	}
	// Attachment files are read straight from <img src>; control API paths
	// stay private to the socket and are only mounted under /kanban/v1/.
	mux.Handle("/v1/attachments/", &imageFiles{dir: d.attachmentsDir, store: d.artifacts})
	apiHandler := http.StripPrefix("/kanban", d.webAPIHandler())
	mux.Handle("/kanban/v1/", apiHandler)
	mux.Handle("/kanban/v1", apiHandler)
	uiDir := cfg.Web.UIDir
	ui := legacyUI{uiDir: uiDir}
	mux.Handle("/kanban/", http.StripPrefix("/kanban", ui))
	mux.Handle("/kanban", http.RedirectHandler("/kanban/", http.StatusMovedPermanently))
	owns := func(path string) bool {
		return strings.HasPrefix(path, "/v1/attachments/") || path == webhookPath ||
			path == "/kanban" || strings.HasPrefix(path, "/kanban/")
	}
	return func(rw http.ResponseWriter, r *http.Request) bool {
		if !owns(r.URL.Path) {
			return false
		}
		mux.ServeHTTP(rw, r)
		return true
	}
}

type legacyUI struct{ uiDir string }

func (w legacyUI) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	if w.uiDir == "" {
		w.servePlaceholder(rw)
		return
	}
	clean := filepath.Clean("/" + r.URL.Path)
	full := filepath.Join(w.uiDir, clean) // #nosec G703 -- clean starts with / and full is checked against uiDir below
	if !strings.HasPrefix(full, filepath.Clean(w.uiDir)+string(os.PathSeparator)) && filepath.Clean(w.uiDir) != full {
		http.NotFound(rw, r)
		return
	}
	if st, err := os.Stat(full); err == nil && !st.IsDir() { // #nosec G703 -- full is checked under uiDir above
		serveLegacyFile(rw, r, full)
		return
	}
	index := filepath.Join(w.uiDir, "index.html") // #nosec G703 -- fixed name under the configured uiDir
	if _, err := os.Stat(index); err == nil {     // #nosec G703 -- fixed index.html under uiDir
		serveLegacyFile(rw, r, index)
		return
	}
	w.servePlaceholder(rw)
}

// kanbanUIPolicy keeps the web API's frame-ancestors/base-uri lockdown but
// lets the bundled Vite app load its own scripts, styles, fonts and images.
const kanbanUIPolicy = "default-src 'self'; connect-src 'self'; img-src 'self' data: blob:; " +
	"style-src 'self' 'unsafe-inline'; script-src 'self'; frame-ancestors 'none'; base-uri 'none'; " +
	"object-src 'none'; form-action 'none'"

func serveLegacyFile(rw http.ResponseWriter, r *http.Request, name string) {
	rw.Header().Set("Content-Security-Policy", kanbanUIPolicy)
	f, err := os.Open(name) // #nosec G304 G703 -- name is resolved under uiDir with a path guard, or the fixed index.html
	if err != nil {
		http.NotFound(rw, r)
		return
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		http.NotFound(rw, r)
		return
	}
	if ctype := mime.TypeByExtension(filepath.Ext(name)); ctype != "" {
		rw.Header().Set("Content-Type", ctype)
	}
	http.ServeContent(rw, r, filepath.Base(name), st.ModTime(), f)
}

func (w legacyUI) servePlaceholder(rw http.ResponseWriter) {
	rw.Header().Set("Content-Security-Policy", kanbanUIPolicy)
	rw.Header().Set("Content-Type", "text/html; charset=utf-8")
	rw.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(rw, `<!doctype html><meta name="viewport" content="width=device-width,initial-scale=1"><title>slop-bot</title><body style="font-family:system-ui;margin:2rem">`+
		`<h1>slop-bot</h1><p>The kanban UI isn't built or <code>web.ui_dir</code> isn't set yet.</p>`+
		`<p>The API is served under <code>/v1/</code>; try <a href="/v1/health">/v1/health</a>.</p></body>`)
}
