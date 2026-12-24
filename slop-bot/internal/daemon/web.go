package daemon

import (
	"cmp"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/githubhook"
	"github.com/lowaa/slop-factory/slop-bot/internal/githubwatch"
	"github.com/lowaa/slop-factory/slop-bot/internal/lifecycle"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// webAPIHandler is the control server's routes for browser clients, behind
// the web listener's Guard, which set the principal. It supplies the API
// version header, so they don't have to know it.
func (d *Daemon) webAPIHandler() http.Handler {
	apiHandler := d.server.Handler(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/activity" {
				d.serveActivity(rw, r)
				return
			}
			next.ServeHTTP(rw, r)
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

// kanbanCalls are the control API's calls the kanban page makes: the only ones
// that can be made from a browser.
var kanbanCalls = []string{
	api.ListTicketsRoute.RPC.Procedure(), api.GetTicketRoute.RPC.Procedure(), api.CreateTicketRoute.RPC.Procedure(),
	api.UpdateTicketRoute.RPC.Procedure(), api.DeleteTicketRoute.RPC.Procedure(), api.AssignRoute.RPC.Procedure(),
	api.CommentRoute.RPC.Procedure(), api.ReviewDecisionRoute.RPC.Procedure(), api.UploadAttachmentRoute.RPC.Procedure(),
	api.StatusRoute.RPC.Procedure(), api.ActivityRoute.RPC.Procedure(), api.TranscriptRoute.RPC.Procedure(),
	api.InboxRoute.RPC.Procedure(), api.InboxLogRoute.RPC.Procedure(), api.InboxAckRoute.RPC.Procedure(), api.TellRoute.RPC.Procedure(),
}

// kanbanStreamWrite is how long a page may take to take what a stream sends
// it, before it counts as gone.
const kanbanStreamWrite = 15 * time.Second

// kanbanAPI is kanbanCalls for the page, held to the same browser checks as
// the management page's. Whoever webGuard lets use the listener is the user.
type kanbanAPI struct{ *control.Web }

func (k kanbanAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	k.Web.ServeHTTP(w, r.WithContext(control.WithPrincipal(r.Context(), ident.UserPrincipal())))
}

func newKanbanAPI(s *control.Server) kanbanAPI {
	return kanbanAPI{s.Web(&control.WebOptions{Procedures: kanbanCalls, Authenticator: webapi.OwnPage{}, StreamWrite: kanbanStreamWrite})}
}

func writeWebError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"code": code, "error": message})
}

// wireWebhook has the web listener receive GitHub's webhook deliveries, when
// a secret to check them with is configured.
func (d *Daemon) wireWebhook() {
	cfg := d.opts.Config
	if !cfg.Web.TakesWebhooks() {
		return
	}
	projects := make([]string, 0, len(cfg.Repos))
	for _, r := range cfg.Repos {
		if r.Project != "" {
			projects = append(projects, r.Project)
		}
	}
	d.webhooks = githubhook.NewQueue(githubhook.QueueOptions{Handle: d.handleGitHub, Logger: d.opts.Logger})
	d.web.WebhookPath = cmp.Or(cfg.Web.GitHubWebhookPath, config.DefaultGitHubWebhookPath)
	d.web.Webhook = githubhook.NewHandler(githubhook.Options{
		Secret:       cfg.Web.GitHubWebhookSecret,
		AllowedRepos: projects,
		Logger:       d.opts.Logger,
		Dispatcher:   d.webhooks.Add,
		Heard: func(ev *githubhook.Event) {
			d.watcher.Delivered(&githubwatch.Delivery{Project: ev.Repo, Kind: ev.Kind, Actor: ev.Actor, Bot: ev.ActorIsBot})
		},
	})
}

// webhookQueue is the queue behind the webhook, or nothing without one. It
// comes before the web listener in the group, to stop after what fills it.
func (d *Daemon) webhookQueue() lifecycle.Component {
	if d.webhooks == nil {
		return &noopComponent{name: "github webhook queue"}
	}
	return d.webhooks
}

// legacyWebHandler serves the kanban REST API and the optional kanban UI
// built from web.ui_dir. It is mounted into the web API's handler and only
// claims its own paths, leaving the upstream web app to serve the root.
func (d *Daemon) legacyWebHandler() func(http.ResponseWriter, *http.Request) bool {
	mux := http.NewServeMux()
	// Attachment files are read straight from <img src>; control API paths
	// stay private to the socket and are only mounted under /kanban/v1/.
	mux.Handle("/v1/attachments/", &imageFiles{dir: d.attachmentsDir, store: d.artifacts})
	apiHandler := http.StripPrefix("/kanban", d.webAPIHandler())
	mux.Handle("/kanban/v1/", apiHandler)
	mux.Handle("/kanban/v1", apiHandler)
	ui := legacyUI{uiDir: d.opts.Config.Web.UIDir}
	mux.Handle("/kanban/", http.StripPrefix("/kanban", ui))
	mux.Handle("/kanban", http.RedirectHandler("/kanban/", http.StatusMovedPermanently))
	owns := func(path string) bool {
		return strings.HasPrefix(path, "/v1/attachments/") || path == "/kanban" || strings.HasPrefix(path, "/kanban/")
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

// built says the kanban is set up and built, so the landing page offers it.
// web.ui_dir waits for a restart, but a build or a removal shows at once.
func (w legacyUI) built() bool {
	if w.uiDir == "" {
		return false
	}
	st, err := os.Stat(filepath.Join(w.uiDir, "index.html")) // #nosec G703 -- fixed index.html under the configured uiDir
	return err == nil && st.Mode().IsRegular()
}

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
		`<p>The API is served under <code>/kanban/v1/</code>; try <a href="/kanban/v1/health">/kanban/v1/health</a>.</p></body>`)
}
