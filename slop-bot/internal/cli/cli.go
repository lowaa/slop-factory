// Package cli is the slop-bot command line: the user's and the agents'
// interface to the daemon. Its command tree is also the source of the CLI
// reference in the agents' built-in briefing.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/lowaa/go-server-kit/clock"
	servicekit "github.com/lowaa/go-service-kit"

	"github.com/lowaa/slop-factory/harness/sessionhost"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/daemon"
	"github.com/lowaa/slop-factory/slop-bot/internal/execx"
	"github.com/lowaa/slop-factory/slop-bot/internal/logx"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/slop-bot/internal/service"
	"github.com/lowaa/slop-factory/slop-bot/internal/upgrade"
	"github.com/lowaa/slop-factory/slop-bot/internal/version"
)

// Deps is what the CLI needs from the outside world, so tests can run it
// against a temp home and an in-process daemon.
type Deps struct {
	Stdout io.Writer
	Stderr io.Writer
	Env    *paths.Env
	// Token is the agent token from the environment, "" for the user.
	Token string
	// ServiceRunner runs systemctl, loginctl and launchctl for `slop-bot
	// service`.
	ServiceRunner servicekit.Runner
	// FindBinary is the slop-bot binary the service should run.
	FindBinary func() (string, error)
	// Commands runs the browser opener and doctor's probes: each harness's version, sign-in and
	// model list.
	Commands execx.Runner
	// Stdin answers `uninstall --purge`'s confirmation, and is the terminal
	// an attached TUI reads.
	Stdin io.Reader
	// EndSessions ends the TUI agents' sessions (slop-bot's tmux server),
	// for `uninstall`; nil leaves them. Only the real outside world sets
	// it: a test must never end the machine's real server.
	EndSessions func(ctx context.Context) error
	// DaemonAnswers reports whether a daemon answers at socket, for
	// `uninstall --purge`; nil dials it.
	DaemonAnswers func(ctx context.Context, socket string) bool
	// Clock is what the CLI's own waits and ages run on: attach's
	// reconnect and hand-back retries, a follow's reconnects, `status`'s
	// times. Nil is the real clock.
	Clock clock.Clock

	// newDaemon builds the daemon `slop-bot daemon` runs: daemon.New when
	// nil. In-package tests set it to run the daemon on fakes (harnesses, a
	// clock, a tmux server of their own) and to see the daemon it built.
	newDaemon func(*daemon.Options) (*daemon.Daemon, error)
	// upgradeOptions adjusts upgrade-build's builder: in-package tests
	// point it at a fixture repo and a git of their own.
	upgradeOptions func(*upgrade.Options)
	// healthWait bounds the wait for the restarted daemon;
	// zero selects the production timeout for install or upgrade.
	healthWait time.Duration
}

// FromOS is the real outside world.
func FromOS() (*Deps, error) {
	env, err := paths.FromOS()
	if err != nil {
		return nil, err
	}
	return &Deps{
		Stdout: os.Stdout, Stderr: os.Stderr, Env: env, Token: os.Getenv(api.AgentTokenEnv),
		ServiceRunner: servicekit.Exec{}, FindBinary: servicekit.NewBinaryFinder(service.Name).Find,
		Commands: execx.Exec{Timeout: probeTimeout}, Stdin: os.Stdin,
		EndSessions: endSessions, DaemonAnswers: dialDaemon,
	}, nil
}

// endSessions ends slop-bot's own tmux server, the daemon's default one.
func endSessions(ctx context.Context) error {
	host, err := sessionhost.NewTmux(&sessionhost.TmuxOptions{})
	if err != nil {
		return nil // no tmux, so no sessions
	}
	return host.KillServer(ctx)
}

// probeTimeout bounds each of doctor's probes. agy's model list and
// Codex's app-server go over the network, so it allows for a slow one.
const probeTimeout = 30 * time.Second

// app holds what commands share once flags are parsed.
type app struct {
	deps       *Deps
	configPath string
	out        outputFlags
}

// root builds the command tree.
func (a *app) root() *cobra.Command {
	deps := a.deps
	root := &cobra.Command{
		Use:           "slop-bot",
		Short:         "Run coding agents on tickets, one agent per ticket",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.SetOut(deps.Stdout)
	root.SetErr(deps.Stderr)
	if deps.Stdin != nil {
		root.SetIn(deps.Stdin)
	}
	root.PersistentFlags().StringVar(&a.configPath, "config", "",
		"path to slop-bot-config.yaml (default: under $XDG_CONFIG_HOME/slop-bot)")
	a.out.register(root)
	root.PersistentPreRunE = func(*cobra.Command, []string) error { return a.out.check() }
	root.AddCommand(
		a.versionCmd(),
		a.pathsCmd(),
		a.daemonCmd(),
		a.healthCmd(),
		a.cordonCmd(),
		a.drainCmd(),
		a.uncordonCmd(),
		a.webCmd(),
		a.serviceCmd(),
		a.doctorCmd(),
		a.installCmd(),
		a.uninstallCmd(),
		a.upgradeCmd(),
		a.ticketCmd(),
		a.mcpCmd(),
		a.attachmentCmd(),
		a.debtCmd(),
		a.artifactCmd(),
		a.worktreesCmd(),
		a.branchesCmd(),
		a.harnessCmd(),
		a.configCmd(),
		a.retentionCmd(),
		a.ticketingCmd(),
		a.tuiCmd(),
		a.hookCmd(),
		a.rpcHostCmd(),
	)
	root.AddCommand(a.agentCmds()...)
	classUsage(root)
	return root
}

// Execute runs the CLI and returns the process exit code.
func Execute(ctx context.Context, deps *Deps, args []string) int {
	a := &app{deps: deps}
	root := a.root()
	root.SetArgs(args)
	if err := root.ExecuteContext(ctx); err != nil {
		_, _ = fmt.Fprintln(deps.Stderr, "slop-bot:", err)
		var notRunning *control.NotRunningError
		if errors.As(err, &notRunning) {
			if note := a.unreachableNote(notRunning.Socket); note != "" {
				_, _ = fmt.Fprintln(deps.Stderr, "slop-bot: note:", note)
			}
		}
		return exitCode(err)
	}
	return exitOK
}

// paths resolves where slop-bot's files are; one that can't resolve (no
// runtime dir) is a configuration error.
func (a *app) clock() clock.Clock { return clock.Or(a.deps.Clock) }

func (a *app) paths() (*paths.Paths, error) {
	p, err := paths.Resolve(a.deps.Env)
	return p, withExit(exitConfig, err)
}

// loadConfig reads the config, falling back to the defaults when there is no
// file yet: a first run before `slop-bot install` still works.
func (a *app) loadConfig(p *paths.Paths) (*config.Config, error) {
	path := a.configPath
	if path == "" {
		path = p.ConfigFile()
	}
	c, err := config.Load(path, a.deps.Env.Home)
	if errors.Is(err, fs.ErrNotExist) && a.configPath == "" {
		c, err = config.Parse(nil, p.Config.Path, a.deps.Env.Home)
	}
	return c, withExit(exitConfig, err)
}

func (a *app) client() (*control.Client, error) {
	p, err := a.paths()
	if err != nil {
		return nil, err
	}
	return control.NewClient(p.Socket(), a.deps.Token, control.WithErrors(daemon.ErrorCodes()), control.WithVersion(version.String())), nil
}

func (a *app) versionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print slop-bot's version",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			v := struct {
				Version string `json:"version"`
			}{version.String()}
			return a.emit(cmd, v, func(w io.Writer) error { _, err := fmt.Fprintln(w, v.Version); return err })
		},
	}
}

func (a *app) daemonCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "daemon",
		Short: "Run the slop-bot daemon in the foreground",
		Long: "Run the daemon in the foreground until interrupted. The installed " +
			"service (systemd or launchd) runs exactly this.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := a.paths()
			if err != nil {
				return err
			}
			cfg, err := a.loadConfig(p)
			if err != nil {
				return err
			}
			level, err := logx.Level(cfg.LogLevel, a.deps.Env.Lookup)
			if err != nil {
				return err
			}
			logger := logx.New(cmd.ErrOrStderr(), level)
			newDaemon := a.deps.newDaemon
			if newDaemon == nil {
				newDaemon = daemon.New
			}
			configFile, err := a.serviceConfigFile()
			if err != nil {
				return err
			}
			if configFile == "" {
				configFile = p.ConfigFile()
			}
			d, err := newDaemon(&daemon.Options{
				ConfigFile: configFile, Config: cfg, Paths: p, Logger: logger, Clock: clock.Real{},
				CLIReference: AgentReference(cmd.Root()), Doctor: a.daemonDoctor(p),
				// A reload reads the file the daemon started on, as it did.
				LoadConfig: func() (*config.Config, error) { return a.loadConfig(p) },
			})
			if err != nil {
				return err
			}
			return d.Run(cmd.Context())
		},
	}
}
