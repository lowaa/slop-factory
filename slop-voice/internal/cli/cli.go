// Package cli is slop-voice's commands.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/go-server-kit/web/server"
	servicekit "github.com/lowaa/go-service-kit"
	"github.com/spf13/cobra"

	"github.com/lowaa/slop-factory/slop-voice/internal/adminapi"
	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/control"
	"github.com/lowaa/slop-factory/slop-voice/internal/devices"
	"github.com/lowaa/slop-factory/slop-voice/internal/kokoro"
	"github.com/lowaa/slop-factory/slop-voice/internal/manage"
	"github.com/lowaa/slop-factory/slop-voice/internal/metrics"
	"github.com/lowaa/slop-factory/slop-voice/internal/models"
	"github.com/lowaa/slop-factory/slop-voice/internal/onnx"
	"github.com/lowaa/slop-factory/slop-voice/internal/openaispeech"
	"github.com/lowaa/slop-factory/slop-voice/internal/pisummary"
	"github.com/lowaa/slop-factory/slop-voice/internal/placed"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/secretfile"
	voiceserver "github.com/lowaa/slop-factory/slop-voice/internal/server"
	"github.com/lowaa/slop-factory/slop-voice/internal/service"
	"github.com/lowaa/slop-factory/slop-voice/internal/silero"
	"github.com/lowaa/slop-factory/slop-voice/internal/smartturn"
	"github.com/lowaa/slop-factory/slop-voice/internal/summary"
	"github.com/lowaa/slop-factory/slop-voice/internal/transcribecpp"
	"github.com/lowaa/slop-factory/slop-voice/internal/voiceapi"
	"github.com/lowaa/slop-factory/slop-voice/internal/whisper"
)

// Registry is the adapters this build has. Those that run models here look for
// their programs in engines.
func Registry(engines string) provider.Registry {
	// Each has a process of its own, so that no two share a crash.
	engine := func() *onnx.Engine { return onnx.New(&onnx.Options{Dir: engines}) }
	return provider.Registry{
		kokoro.Name:        kokoro.Adapter(&kokoro.Options{Dir: engines}),
		openaispeech.Name:  openaispeech.Adapter(&openaispeech.Options{}),
		pisummary.Name:     pisummary.Adapter(&pisummary.Options{}),
		silero.Name:        silero.Adapter(engine),
		smartturn.Name:     smartturn.Adapter(engine),
		transcribecpp.Name: transcribecpp.Adapter(&placed.Options{Dir: engines}),
		whisper.Name:       whisper.Adapter(&placed.Options{Dir: engines}),
	}
}

type app struct {
	configPath, home, listen, socket string
	modelsDir                        string
	registry                         provider.Registry
	catalogue                        *config.Catalogue
	store                            *models.Store
	models                           *manage.Models
	cards                            *devices.Finder
	prepare                          voiceapi.Preparer
	limits                           *voiceapi.Limits
	pages                            http.Handler
	host                             *servicekit.Host
	runner                           servicekit.Runner
	answerIn                         time.Duration
}

// Options are what tests, and the build they drive, change. The zero value
// is production's.
type Options struct {
	// Listen replaces the config's, and has the metrics at any free port unless
	// the config says where.
	Listen   string
	Registry provider.Registry
	// Sys is where the graphics cards are looked up.
	Sys       string
	Catalogue *config.Catalogue
	// Prepare replaces what decides what is said of a reply.
	Prepare voiceapi.Preparer
	Limits  *voiceapi.Limits
	// Pages answers what no other route does.
	Pages http.Handler
	// Host and Runner are the machine that the service commands install on,
	// and what runs its service manager's commands.
	Host   *servicekit.Host
	Runner servicekit.Runner
	// AnswerIn is how long a started service gets to answer.
	AnswerIn time.Duration
}

// New is the slop-voice command.
func New(o *Options) *cobra.Command {
	home, _ := os.UserHomeDir() // without one, --config is needed
	a := &app{
		home: home, listen: o.Listen, registry: Registry(config.EnginesDir(os.LookupEnv, home)), catalogue: o.Catalogue,
		socket: config.SocketPath(os.LookupEnv, home),
		host:   o.Host, runner: o.Runner, answerIn: o.AnswerIn,
		modelsDir: config.ModelsDir(os.LookupEnv, home),
		cards:     &devices.Finder{Sys: o.Sys},
		prepare:   o.Prepare, limits: o.Limits, pages: o.Pages,
	}
	a.store = models.New(&models.Options{Dir: a.modelsDir})
	a.models = manage.NewModels(&manage.Options{Settings: a.settings, Store: a.store})
	if a.answerIn == 0 {
		a.answerIn = 10 * time.Second
	}
	if o.Registry != nil {
		a.registry = o.Registry
	}
	root := &cobra.Command{
		Use: "slop-voice", Short: "Speech recognition and synthesis for Slop-bot's Console",
		SilenceUsage: true, Args: cobra.NoArgs,
	}
	root.SetOut(os.Stdout) // cobra's own default for Printf is stderr
	root.PersistentPreRunE = func(*cobra.Command, []string) (err error) {
		if a.catalogue == nil {
			a.catalogue, err = models.Builtin()
		}
		return err
	}
	root.PersistentFlags().StringVar(&a.configPath, "config", config.DefaultPath(os.LookupEnv, home),
		"path to "+config.FileName+" ($"+config.PathVariable+")")
	cfg := &cobra.Command{Use: "config", Short: "The configuration"}
	cfg.AddCommand(a.configCheck(), a.configReload())
	root.AddCommand(a.serve(), a.health(), a.summarise(), cfg, a.model(), a.service())
	return root
}

func (a *app) source() *config.Source {
	return &config.Source{Path: a.configPath, Home: a.home, Adapters: a.registry.Infos(), Catalogue: a.catalogue}
}

func (a *app) load() (*config.Config, error) {
	cfg, err := config.Load(a.source())
	if err != nil {
		return nil, err
	}
	if a.listen != "" {
		cfg.Listen = a.listen
		if cfg.Metrics.Listen == config.DefaultMetricsListen {
			cfg.Metrics.Listen = "127.0.0.1:0"
		}
	}
	return cfg, nil
}

// settings is the configuration, or an empty one before there is any: a
// model may well be installed first.
func (a *app) settings() (*config.Config, error) {
	cfg, err := a.load()
	if errors.Is(err, fs.ErrNotExist) {
		return config.Parse(nil, a.source())
	}
	return cfg, err
}

func (a *app) serve() *cobra.Command {
	return &cobra.Command{
		Use: "serve", Short: "Run the service", Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			cfg, err := a.load()
			if err != nil {
				return err
			}
			level := &slog.LevelVar{}
			level.Set(cfg.Level())
			logger := slog.New(slog.NewTextHandler(c.ErrOrStderr(), &slog.HandlerOptions{Level: level}))
			defer silenceLibraries(logger)()
			return a.run(c.Context(), cfg, logger, level)
		},
	}
}

// run serves from the start, so that a page can see the providers loading.
func (a *app) run(ctx context.Context, cfg *config.Config, logger *slog.Logger, level *slog.LevelVar) (err error) {
	path, err := filepath.Abs(a.configPath)
	if err != nil {
		return err
	}
	keys, err := readSecrets(cfg)
	if err != nil {
		return err
	}
	var applied atomic.Pointer[config.Config]
	applied.Store(cfg)
	svc := service.New(&service.Options{
		Config: cfg, Builder: &provider.Builder{Registry: a.registry, Models: a.store, Cards: a.cards},
		Logger: logger, Clock: clock.Real{}, Reread: a.load,
		Applied: func(c *config.Config) { applied.Store(c); level.Set(c.Level()) },
	})
	speaker := summary.New(&provider.Caller{Logger: logger, Clock: clock.Real{}})
	prepare := a.prepare
	if prepare == nil {
		prepare = speaker
	}
	measured := metrics.New(&metrics.Options{Readiness: svc.Readiness, Cards: a.cards})
	voice, err := voiceapi.New(&voiceapi.Options{
		Voice: svc, Prepare: prepare, Names: speaker, Origins: cfg.AllowedOrigins, Secret: keys.voice, Logger: logger.Handler(), Limits: a.limits, Metrics: measured,
	})
	if err != nil {
		return err
	}
	needsRestart := func() []string { return cfg.NeedsRestart(applied.Load()) }
	jobs := manage.NewJobs(&manage.JobsOptions{Models: a.models, Reloader: svc, NeedsRestart: needsRestart, Logger: logger, Clock: clock.Real{}})
	admin, err := adminapi.New(&adminapi.Options{
		Service: svc, Models: a.models, Jobs: jobs, Cards: a.cards, Adapters: a.registry.Infos(), Reread: a.load, NeedsRestart: cfg.NeedsRestart,
		Origins: cfg.AllowedOrigins, Secret: keys.admin, Logger: logger.Handler(),
	})
	if err != nil {
		return err
	}
	l, err := (&net.ListenConfig{}).Listen(ctx, "tcp", cfg.Listen)
	if err != nil {
		return err
	}
	commands, err := control.Listen(ctx, &control.Options{
		Socket: a.socket, Config: path, Address: l.Addr().String(), Reloader: svc, Logger: logger,
		NeedsRestart: needsRestart,
	})
	if err != nil {
		return errors.Join(err, l.Close())
	}
	ctx, stop := context.WithCancelCause(ctx)
	loaded := make(chan struct{})
	go func() {
		defer close(loaded)
		if err := svc.Load(ctx); err != nil && ctx.Err() == nil {
			stop(fmt.Errorf("loading the providers: %w", err))
		}
	}()
	scraped := a.serveMetrics(ctx, cfg, measured, logger)
	defer func() {
		stop(nil)
		<-loaded
		<-scraped
		voice.Close()
		jobs.Close()
		err = errors.Join(err, commands.Close(), svc.Close())
	}()
	logger.Info("serving", "address", l.Addr().String(), "local_only", *cfg.LocalOnly)
	warn(logger, cfg, keys.voice)
	srv := server.New(cfg.Listen, a.routes(voiceserver.New(svc, voice, admin, logger.Handler())), nil)
	srv.OnShutdown(voice.EndStreams)
	err = srv.Serve(ctx, l)
	if cause := context.Cause(ctx); cause != nil && !errors.Is(cause, context.Canceled) {
		err = errors.Join(cause, err)
	}
	return err
}

// serveMetrics answers scrapes until ctx ends, and closes what it returns once
// it has stopped. Voice goes on without it: not being watched is no reason to
// stop working, and whoever watches will see that nothing answers.
func (a *app) serveMetrics(ctx context.Context, cfg *config.Config, m *metrics.Metrics, logger *slog.Logger) <-chan struct{} {
	done := make(chan struct{})
	l, err := (&net.ListenConfig{}).Listen(ctx, "tcp", cfg.Metrics.Listen)
	if err != nil {
		logger.Error("the metrics can't be read: metrics.listen isn't available", "address", cfg.Metrics.Listen, "err", err)
		close(done)
		return done
	}
	logger.Info("serving metrics", "address", l.Addr().String())
	go func() {
		defer close(done)
		if err := server.New(cfg.Metrics.Listen, m.Handler(cfg.Metrics.Clients()), nil).Serve(ctx, l); err != nil {
			logger.Error("the metrics can no longer be read", "err", err)
		}
	}()
	return done
}

// secrets are what callers of each API must send. An empty one asks for
// nothing of who talks, and lets nobody administer.
type secrets struct{ voice, admin content.Text }

// minAdminSecret is long enough that a random one can't be guessed.
const minAdminSecret = 32

func readSecrets(cfg *config.Config) (*secrets, error) {
	s := &secrets{}
	for _, one := range []struct {
		setting, path string
		into          *content.Text
	}{{"secret_file", cfg.SecretFile, &s.voice}, {"admin_secret_file", cfg.AdminSecretFile, &s.admin}} {
		if one.path == "" {
			continue
		}
		var err error
		if *one.into, err = secretfile.Read(one.path); err != nil {
			return nil, fmt.Errorf("%s: %w", one.setting, err)
		}
	}
	if s.admin.Empty() {
		return s, nil
	}
	if len(s.admin.Reveal()) < minAdminSecret {
		return nil, fmt.Errorf("admin_secret_file: the key needs at least %d characters: `openssl rand -hex 32` makes one", minAdminSecret)
	}
	if s.admin.Reveal() == s.voice.Reveal() {
		return nil, errors.New("admin_secret_file: holds the same as secret_file, so whoever may talk would be an administrator too")
	}
	return s, nil
}

// warn says, once, what the owner may not have meant.
func warn(logger *slog.Logger, cfg *config.Config, secret content.Text) {
	if cfg.Exposed() && secret.Empty() {
		logger.Warn("anyone who can reach this address can use slop-voice: it listens beyond this machine and no secret_file is set")
	}
	if len(cfg.AllowedOrigins) == 0 {
		logger.Warn("no page can use slop-voice yet: list Console's address in allowed_origins")
	}
}

// routes puts the test pages, if any, behind the service's own routes.
func (a *app) routes(own http.Handler) http.Handler {
	if a.pages == nil {
		return own
	}
	mux := http.NewServeMux()
	for _, path := range []string{voiceapi.Path, adminapi.Path, "/healthz", "/readyz"} {
		mux.Handle(path, own)
	}
	mux.Handle("/", a.pages)
	return mux
}

// silenceLibraries keeps the standard logger's text out of our log until
// the function it returns is run. net/http, for one, quotes what a provider
// sends unasked, which can be a transcript.
func silenceLibraries(logger *slog.Logger) func() {
	was := log.Writer()
	log.SetOutput(&muted{log: logger})
	return func() { log.SetOutput(was) }
}

type muted struct{ log *slog.Logger }

func (m *muted) Write(p []byte) (int, error) {
	m.log.Warn("a library logged something, withheld as it may quote a conversation", "bytes", len(p))
	return len(p), nil
}

func (a *app) configCheck() *cobra.Command {
	return &cobra.Command{
		Use: "check", Short: "Validate the configuration, and show where voice data would go", Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			cfg, err := a.load()
			if err != nil {
				return err
			}
			c.Printf("listen: %s\n", cfg.Listen)
			c.Printf("metrics.listen: %s\n", cfg.Metrics.Listen)
			for _, client := range cfg.Metrics.AllowedClients {
				c.Printf("metrics.allowed_clients: %s\n", client)
			}
			for _, o := range cfg.AllowedOrigins {
				c.Printf("allowed_origins: %s\n", o)
			}
			for _, kind := range config.Kinds() {
				if cfg.SelectedProfile(kind) == nil {
					c.Printf("%s: off\n", kind)
				}
				for i, p := range cfg.InUse(kind) {
					offered := ""
					if i > 0 {
						offered = "also offered, "
					}
					c.Printf("%s: %s%s\n", kind, offered, p.Describe())
				}
			}
			return nil
		},
	}
}

// address is where the service listens: the config's, which needn't exist.
func (a *app) address() (string, error) {
	if a.listen != "" {
		return a.listen, nil
	}
	cfg, err := a.load()
	if errors.Is(err, os.ErrNotExist) {
		return config.DefaultListen, nil
	}
	if err != nil {
		return "", err
	}
	return cfg.Listen, nil
}

func (a *app) health() *cobra.Command {
	return &cobra.Command{
		Use: "health", Short: "Show whether the running service is ready", Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
			defer cancel()
			listen, err := a.address()
			if err != nil {
				return err
			}
			ready, err := readiness(ctx, listen)
			if err != nil {
				return err
			}
			printReadiness(c, ready)
			if !ready.Ready {
				return errors.New("not ready")
			}
			return nil
		},
	}
}

// readiness asks the service at listen how it is.
func readiness(ctx context.Context, listen string) (*service.Readiness, error) {
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+listen+"/readyz", nil)
	if err != nil {
		return nil, err
	}
	res, err := (&http.Client{Transport: &http.Transport{DisableKeepAlives: true}}).Do(r)
	if err != nil {
		return nil, fmt.Errorf("no service at %s: %w", listen, err)
	}
	defer func() { _ = res.Body.Close() }()
	ready := &service.Readiness{}
	if err := json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(ready); err != nil {
		return nil, fmt.Errorf("what answers at %s isn't slop-voice", listen)
	}
	return ready, nil
}

func printReadiness(c *cobra.Command, ready *service.Readiness) {
	for _, kind := range config.Kinds() {
		if s := ready.Components[kind]; s != nil {
			c.Printf("%s: %s %s\n", kind, s.State, s.Reason)
		}
	}
}
