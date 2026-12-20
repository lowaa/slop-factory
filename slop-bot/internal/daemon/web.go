package daemon

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/githubhook"
	"github.com/lowaa/slop-factory/slop-bot/internal/logx"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// webServer is the optional TCP HTTP server: the kanban/API listener and
// the GitHub webhook receiver. It serves the same /v1 routes as the control
// socket, with a shared bearer token (or none on a trusted LAN), and the
// built web UI from web.ui_dir when present.
type webServer struct {
	logger         *slog.Logger
	listen         string
	uiDir          string
	token          string
	webhookPath    string
	api            http.Handler
	webhooks       http.Handler
	attachmentsDir string
	srv            *http.Server
	ln             net.Listener
}

type webOptions struct {
	Logger         *slog.Logger
	Listen         string
	UIDir          string
	Token          string
	API            http.Handler
	Webhooks       http.Handler
	WebhookPath    string
	AttachmentsDir string
}

func newWebServer(o *webOptions) *webServer {
	w := &webServer{
		logger: o.Logger, listen: o.Listen, uiDir: o.UIDir, token: o.Token,
		api: o.API, webhooks: o.Webhooks, webhookPath: o.WebhookPath,
		attachmentsDir: o.AttachmentsDir,
	}
	return w
}

// webAPIHandler wraps the control server's routes with the web listener's
// shared-token auth and supplies the API version header, so browser clients
// don't have to know it.
func (d *Daemon) webAPIHandler() http.Handler {
	apiHandler := d.server.Handler(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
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

func (w *webServer) handler() http.Handler {
	mux := http.NewServeMux()
	if w.webhooks != nil {
		path := w.webhookPath
		if path == "" {
			path = "/hooks/github"
		}
		mux.Handle(path, w.webhooks)
	}
	if w.attachmentsDir != "" {
		mux.Handle("/v1/attachments/", serveAttachment(w.attachmentsDir))
		// ServeMux redirects /v1/attachments to the subtree pattern; POST
		// there is the control API's upload route, not a redirect.
		mux.Handle("/v1/attachments", http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost {
				w.api.ServeHTTP(rw, r)
				return
			}
			http.NotFound(rw, r)
		}))
	}
	mux.Handle("/v1/", w.api)
	mux.Handle("/", w.uiHandler())
	return mux
}

func (w *webServer) uiHandler() http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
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
			w.serveFile(rw, r, full)
			return
		}
		index := filepath.Join(w.uiDir, "index.html") // #nosec G703 -- fixed name under the configured uiDir
		if _, err := os.Stat(index); err == nil {     // #nosec G703 -- fixed index.html under uiDir
			w.serveFile(rw, r, index)
			return
		}
		w.servePlaceholder(rw)
	})
}

func (w *webServer) serveFile(rw http.ResponseWriter, r *http.Request, name string) {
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

func (w *webServer) servePlaceholder(rw http.ResponseWriter) {
	rw.Header().Set("Content-Type", "text/html; charset=utf-8")
	rw.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(rw, `<!doctype html><meta name="viewport" content="width=device-width,initial-scale=1"><title>slop-bot</title><body style="font-family:system-ui;margin:2rem">`+
		`<h1>slop-bot</h1><p>The web server is up. The kanban UI isn't built or <code>web.ui_dir</code> isn't set yet.</p>`+
		`<p>The API is served under <code>/v1/</code>; try <a href="/v1/health">/v1/health</a>.</p></body>`)
}

func (w *webServer) start() error {
	if w.listen == "" {
		return nil
	}
	ln, err := net.Listen("tcp", w.listen)
	if err != nil {
		return fmt.Errorf("web: listening on %s: %w", w.listen, err)
	}
	w.ln = ln
	w.srv = &http.Server{
		Handler:           w.handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ErrorLog:          slog.NewLogLogger(w.logger.Handler(), slog.LevelWarn),
		BaseContext:       func(net.Listener) context.Context { return context.Background() },
	}
	w.logger.Info("slop-bot web listening", "addr", ln.Addr().String(), "ui", w.uiDir)
	go func() {
		if err := w.srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			w.logger.Error("web: server stopped", "err", err)
		}
	}()
	return nil
}

func (w *webServer) stop(ctx context.Context) error {
	if w.srv == nil {
		return nil
	}
	return w.srv.Shutdown(ctx)
}

// buildWeb builds the optional TCP web server from the startup config.
func (d *Daemon) buildWeb() *webServer {
	cfg := d.opts.Config
	if cfg.Web.Listen == "" {
		return newWebServer(&webOptions{})
	}
	var hooks http.Handler
	if cfg.Web.GitHubWebhookSecret != "" {
		projects := make([]string, 0, len(cfg.Repos))
		for _, r := range cfg.Repos {
			if r.Project != "" {
				projects = append(projects, r.Project)
			}
		}
		hooks = githubhook.NewHandler(githubhook.Options{
			Secret:       cfg.Web.GitHubWebhookSecret,
			AllowedRepos: projects,
			Logger:       d.opts.Logger,
			Dispatcher:   d.dispatchGitHub,
		})
	}
	return newWebServer(&webOptions{
		Logger: d.opts.Logger, Listen: cfg.Web.Listen, UIDir: cfg.Web.UIDir,
		Token: cfg.Web.Token, API: d.webAPIHandler(), Webhooks: hooks,
		WebhookPath: cfg.Web.GitHubWebhookPath, AttachmentsDir: d.attachmentsDir,
	})
}
