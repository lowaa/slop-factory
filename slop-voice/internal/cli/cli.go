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
	"github.com/lowaa/slop-factory/slop-voice/internal/openaispeech"
	"github.com/lowaa/slop-factory/slop-voice/internal/pisummary"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	voiceserver "github.com/lowaa/slop-factory/slop-voice/internal/server"
	"github.com/lowaa/slop-factory/slop-voice/internal/service"
)

// listenAddress is where the service listens. It is loopback only because
// there is nothing for other machines to call yet, not as a rule.
const listenAddress = "127.0.0.1:7440"

// Registry is the adapters this build has.
func Registry() provider.Registry {
	return provider.Registry{
		openaispeech.Name: openaispeech.Adapter(),
		pisummary.Name:    pisummary.Adapter(&pisummary.Options{}),
	}
}

type app struct {
	configPath, listen string
	registry           provider.Registry
}

// Options are what tests change. The zero value is production's.
type Options struct {
	Listen   string
	Registry provider.Registry
}

// New is the slop-voice command.
func New(o *Options) *cobra.Command {
	a := &app{listen: listenAddress, registry: Registry()}
	if o.Listen != "" {
		a.listen = o.Listen
	}
	if o.Registry != nil {
		a.registry = o.Registry
	}
	root := &cobra.Command{
		Use: "slop-voice", Short: "Speech recognition and synthesis for Slop-bot's Console",
		SilenceUsage: true, Args: cobra.NoArgs,
	}
	home, _ := os.UserHomeDir() // without one, --config is needed
	root.PersistentFlags().StringVar(&a.configPath, "config", config.DefaultPath(os.LookupEnv, home), "path to "+config.FileName)
	cfg := &cobra.Command{Use: "config", Short: "The configuration"}
	cfg.AddCommand(a.configCheck())
	root.AddCommand(a.serve(), a.health(), a.summarise(), cfg)
	return root
}

func (a *app) load() (*config.Config, error) {
	home, _ := os.UserHomeDir() // only "~" needs it
	return config.Load(&config.Source{Path: a.configPath, Home: home, Adapters: a.registry.Infos()})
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
	l, err := (&net.ListenConfig{}).Listen(ctx, "tcp", a.listen)
	if err != nil {
		return err
	}
	svc := service.New(&service.Options{Config: cfg, Registry: a.registry, Logger: logger, Clock: clock.Real{}})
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
		err = errors.Join(err, svc.Close())
	}()
	logger.Info("serving", "address", l.Addr().String(), "local_only", *cfg.LocalOnly)
	err = server.New(a.listen, voiceserver.New(svc, logger.Handler()), nil).Serve(ctx, l)
	if cause := context.Cause(ctx); cause != nil && !errors.Is(cause, context.Canceled) {
		err = errors.Join(cause, err)
	}
	return err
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

func (a *app) health() *cobra.Command {
	return &cobra.Command{
		Use: "health", Short: "Show whether the running service is ready", Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
			defer cancel()
			r, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+a.listen+"/readyz", nil)
			if err != nil {
				return err
			}
			res, err := (&http.Client{Transport: &http.Transport{}}).Do(r)
			if err != nil {
				return fmt.Errorf("no service at %s: %w", a.listen, err)
			}
			defer func() { _ = res.Body.Close() }()
			var ready service.Readiness
			if err := json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&ready); err != nil {
				return fmt.Errorf("what answers at %s isn't slop-voice", a.listen)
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
