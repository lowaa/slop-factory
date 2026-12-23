// Package cli is slop-voice's commands.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/go-server-kit/web/server"
	"github.com/spf13/cobra"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/openaispeech"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/secretfile"
	voiceserver "github.com/lowaa/slop-factory/slop-voice/internal/server"
	"github.com/lowaa/slop-factory/slop-voice/internal/service"
	"github.com/lowaa/slop-factory/slop-voice/internal/voiceapi"
)

// Registry is the adapters this build has.
func Registry() provider.Registry {
	return provider.Registry{openaispeech.Name: openaispeech.Adapter()}
}

type app struct {
	configPath, listen string
	registry           provider.Registry
	prepare            voiceapi.Preparer
	limits             *voiceapi.Limits
	pages              http.Handler
}

// Options are what tests, and the build they drive, change. The zero value
// is production's.
type Options struct {
	// Listen replaces the config's.
	Listen   string
	Registry provider.Registry
	// Prepare lets replies be spoken. Without it none are.
	Prepare voiceapi.Preparer
	Limits  *voiceapi.Limits
	// Pages answers what no other route does.
	Pages http.Handler
}

// New is the slop-voice command.
func New(o *Options) *cobra.Command {
	a := &app{listen: o.Listen, registry: o.Registry, prepare: o.Prepare, limits: o.Limits, pages: o.Pages}
	if a.registry == nil {
		a.registry = Registry()
	}
	if a.prepare == nil {
		a.prepare = voiceapi.NotAvailable{}
	}
	root := &cobra.Command{
		Use: "slop-voice", Short: "Speech recognition and synthesis for Slop-bot's Console",
		SilenceUsage: true, Args: cobra.NoArgs,
	}
	home, _ := os.UserHomeDir() // without one, --config is needed
	root.PersistentFlags().StringVar(&a.configPath, "config", config.DefaultPath(os.LookupEnv, home), "path to "+config.FileName)
	cfg := &cobra.Command{Use: "config", Short: "The configuration"}
	cfg.AddCommand(a.configCheck())
	root.AddCommand(a.serve(), a.health(), cfg)
	return root
}

func (a *app) load() (*config.Config, error) {
	home, _ := os.UserHomeDir() // only "~" needs it
	cfg, err := config.Load(&config.Source{Path: a.configPath, Home: home, Adapters: a.registry.Infos()})
	if err != nil {
		return nil, err
	}
	if a.listen != "" {
		cfg.Listen = a.listen
	}
	return cfg, nil
}

func (a *app) serve() *cobra.Command {
	return &cobra.Command{
		Use: "serve", Short: "Run the service", Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			cfg, err := a.load()
			if err != nil {
				return err
			}
			logger := slog.New(slog.NewTextHandler(c.ErrOrStderr(), &slog.HandlerOptions{Level: cfg.Level()}))
			defer silenceLibraries(logger)()
			return a.run(c.Context(), cfg, logger)
		},
	}
}

// run serves from the start, so that a page can see the providers loading.
func (a *app) run(ctx context.Context, cfg *config.Config, logger *slog.Logger) (err error) {
	var secret content.Text
	if cfg.SecretFile != "" {
		if secret, err = secretfile.Read(cfg.SecretFile); err != nil {
			return fmt.Errorf("secret_file: %w", err)
		}
	}
	svc := service.New(&service.Options{Config: cfg, Registry: a.registry, Logger: logger, Clock: clock.Real{}})
	voice, err := voiceapi.New(&voiceapi.Options{
		Voice: svc, Prepare: a.prepare, Origins: cfg.AllowedOrigins, Secret: secret, Logger: logger.Handler(), Limits: a.limits,
	})
	if err != nil {
		return err
	}
	l, err := (&net.ListenConfig{}).Listen(ctx, "tcp", cfg.Listen)
	if err != nil {
		return err
	}
	ctx, stop := context.WithCancelCause(ctx)
	loaded := make(chan struct{})
	go func() {
		defer close(loaded)
		if err := svc.Load(ctx); err != nil && ctx.Err() == nil {
			stop(fmt.Errorf("loading the providers: %w", err))
		}
	}()
	defer func() {
		stop(nil)
		<-loaded
		voice.Close()
		err = errors.Join(err, svc.Close())
	}()
	logger.Info("serving", "address", l.Addr().String(), "local_only", *cfg.LocalOnly)
	if cfg.Exposed() && secret.Empty() {
		logger.Warn("anyone who can reach this address can use slop-voice: it listens beyond this machine and no secret_file is set")
	}
	if len(cfg.AllowedOrigins) == 0 {
		logger.Warn("no page can use slop-voice yet: list Console's address in allowed_origins")
	}
	srv := server.New(cfg.Listen, a.routes(voiceserver.New(svc, voice, logger.Handler())), nil)
	srv.OnShutdown(voice.EndStreams)
	err = srv.Serve(ctx, l)
	if cause := context.Cause(ctx); cause != nil && !errors.Is(cause, context.Canceled) {
		err = errors.Join(cause, err)
	}
	return err
}

// routes puts the test pages, if any, behind the service's own routes.
func (a *app) routes(own http.Handler) http.Handler {
	if a.pages == nil {
		return own
	}
	mux := http.NewServeMux()
	for _, path := range []string{voiceapi.Path, "/healthz", "/readyz"} {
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
			for _, o := range cfg.AllowedOrigins {
				c.Printf("allowed_origins: %s\n", o)
			}
			for _, kind := range config.Kinds() {
				c.Printf("%s: %s\n", kind, describe(cfg.SelectedProfile(kind)))
			}
			return nil
		},
	}
}

func describe(p *config.Profile) string {
	if p == nil {
		return "off"
	}
	to := p.Destination()
	switch {
	case to.OffHost:
		return fmt.Sprintf("%s, model %s. SENDS DATA OFF THIS MACHINE, to or through %s", p.Name, p.Model, to.Host)
	case to.Host != "":
		return fmt.Sprintf("%s, model %s, on this machine at %s", p.Name, p.Model, to.Host)
	}
	return fmt.Sprintf("%s, model %s, on this machine's %s", p.Name, p.Model, p.Device)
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
			r, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+listen+"/readyz", nil)
			if err != nil {
				return err
			}
			res, err := (&http.Client{Transport: &http.Transport{}}).Do(r)
			if err != nil {
				return fmt.Errorf("no service at %s: %w", listen, err)
			}
			defer func() { _ = res.Body.Close() }()
			var ready service.Readiness
			if err := json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&ready); err != nil {
				return fmt.Errorf("what answers at %s isn't slop-voice", listen)
			}
			for _, kind := range config.Kinds() {
				if s := ready.Components[kind]; s != nil {
					c.Printf("%s: %s %s\n", kind, s.State, s.Reason)
				}
			}
			if !ready.Ready {
				return errors.New("not ready")
			}
			return nil
		},
	}
}
