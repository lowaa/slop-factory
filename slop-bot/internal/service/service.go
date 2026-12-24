// Package service is slop-bot's daemon as a per-user service: what
// go-service-kit is told to install, and how the CLI's paths compare with
// the installed service's.
//
// The daemon under a service manager doesn't see the user's shell profile,
// so the installer resolves every path at install time and writes it into
// the unit or plist explicitly; the daemon then resolves the same paths the
// CLI does.
package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"time"

	servicekit "github.com/lowaa/go-service-kit"

	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/slop-bot/internal/platform"
	"github.com/lowaa/slop-factory/slop-bot/internal/shutdown"
)

const (
	// Name is the systemd unit's name, without ".service".
	Name = "slop-bot"
	// Label is the launchd job label, and the plist's file name. Reverse-DNS
	// as launchd asks, so it can't collide with another vendor's agent; it
	// names the project, not a domain anyone resolves.
	Label = "dev.slop-bot.daemon"
)

// stopMargin is how much longer than the daemon's worst-case stop the
// service manager waits before it kills: the stop is bounded, but closing
// stores and exiting after it takes a moment too.
const stopMargin = 15 * time.Second

// StopTimeout is how long the service manager waits after SIGTERM before it
// SIGKILLs what is left: the daemon's whole stop budget (its drain, the
// drain's grace, the exit wait), plus a margin.
const StopTimeout = shutdown.Worst + stopMargin

// Options are what a Manager needs.
type Options struct {
	Paths *paths.Paths
	Home  string
	UID   int
	// RunUser is logind's root of per-user runtime dirs, where systemd
	// puts the service's: /run/user when empty (paths.Env.RunUser).
	RunUser string
	// OS picks the service manager: systemd on Linux, launchd on macOS.
	OS platform.OS
	// Binary is the absolute path of the slop-bot binary to run. Only
	// Install needs it.
	Binary string
	// PATH is the PATH at install time. The daemon and its agents need the
	// user's toolchains (go, node, gh, ~/.local/bin), which a service
	// manager's minimal PATH lacks.
	PATH string
	// ConfigFile, when set, is an absolute config path the daemon is run
	// with (`daemon --config`); otherwise it reads the default one.
	ConfigFile string
	Runner     servicekit.Runner
	Logger     *slog.Logger
}

// Manager installs, removes and controls the slop-bot service.
type Manager struct {
	// The kit's Manager knows the service only by identity, which is all
	// that the methods other than Install use.
	servicekit.Manager
	set *settings
	kit *servicekit.Options
}

// settings is what a Manager keeps from Options. It copies the resolved
// directories rather than holding *paths.Paths: the kit renders through
// text/template, whose reflection would then make deadcode count every
// Paths method as used.
type settings struct {
	Home                                string
	UID                                 int
	RunUser                             string
	OS                                  platform.OS
	Binary, PATH, ConfigFile            string
	Config, Data, State, Cache, Runtime paths.Dir
	LogDir                              string
}

// New returns the Manager for opts.OS.
func New(opts *Options) (*Manager, error) {
	if opts == nil || opts.Paths == nil || opts.Runner == nil || opts.Logger == nil || opts.Home == "" {
		return nil, errors.New("service: New needs Paths, Home, Runner and Logger")
	}
	p := opts.Paths
	m := &Manager{
		set: &settings{
			Home: opts.Home, UID: opts.UID, RunUser: opts.RunUser, OS: opts.OS,
			Binary: opts.Binary, PATH: opts.PATH, ConfigFile: opts.ConfigFile,
			Config: p.Config, Data: p.Data, State: p.State, Cache: p.Cache, Runtime: p.Runtime,
			LogDir: p.LogDir(),
		},
		kit: &servicekit.Options{
			Host: &servicekit.Host{
				OS: string(opts.OS), Home: opts.Home, UID: opts.UID,
				ConfigHome: filepath.Dir(p.Config.Path), RuntimeRoot: opts.RunUser,
			},
			Runner: opts.Runner, Logger: opts.Logger,
		},
	}
	var err error
	if m.Manager, err = servicekit.New(m.set.identity(), m.kit); err != nil {
		return nil, err
	}
	return m, nil
}

// identity is the service without what only an install writes. The kit
// checks all it is given, and a shell whose PATH or home a unit couldn't
// carry must still be able to stop and uninstall the service.
func (s *settings) identity() *servicekit.Service {
	return &servicekit.Service{
		Name:        Name,
		Description: "slop-bot: coding agents on tickets",
		// Stand-ins: the kit requires both, and only Install reads them.
		Binary:      "/" + Name,
		WorkingDir:  "/",
		StopTimeout: StopTimeout,
		Systemd: servicekit.Systemd{
			// For the control socket. It's kept when the service stops: it
			// also holds the instance lock, and removing it under a daemon
			// started by hand would let a second one start.
			RuntimeDirectory:         paths.App,
			PreserveRuntimeDirectory: true,
			// SIGTERM goes to the daemon alone, so it can stop its agents in
			// order. The tmux server the TUI agents run in isn't in the unit:
			// the daemon starts it in a scope of its own, so their sessions
			// outlive a restart and are taken back by the next daemon.
			KillMode: servicekit.KillMixed,
		},
		Launchd: servicekit.Launchd{Label: Label, LogFile: filepath.Join(s.LogDir, "daemon.log")},
	}
}

// installable is the service as Install writes it, with what the user
// should know about it.
func (s *settings) installable() (svc *servicekit.Service, warnings []string, err error) {
	svc = s.identity()
	svc.Binary, svc.WorkingDir, svc.Args = s.Binary, s.Home, []string{"daemon"}
	if s.ConfigFile != "" {
		if !filepath.IsAbs(s.ConfigFile) {
			return nil, nil, fmt.Errorf("service: the config path must be absolute, got %q", s.ConfigFile)
		}
		svc.Args = append(svc.Args, "--config", s.ConfigFile)
	}
	dirs := []paths.Dir{s.Config, s.Data, s.State, s.Cache}
	if s.OS.HasLaunchd() {
		// systemd sets XDG_RUNTIME_DIR itself.
		dirs = append(dirs, s.Runtime)
	}
	for _, d := range dirs {
		// Each Dir is <base>/slop-bot; the variable names the base.
		svc.Env = append(svc.Env, servicekit.EnvVar{Name: d.Var, Value: filepath.Dir(d.Path)})
	}
	path, dropped := servicekit.CleanPATH(s.PATH)
	if len(dropped) > 0 {
		warnings = append(warnings, fmt.Sprintf(
			"dropped PATH entries that aren't absolute (the service would resolve them against its working directory): %q",
			dropped))
	}
	if path == "" {
		warnings = append(warnings,
			"PATH is empty, so the service gets the service manager's default PATH and may not find your toolchains")
	} else {
		svc.Env = append(svc.Env, servicekit.EnvVar{Name: "PATH", Value: path})
	}
	return svc, warnings, nil
}

// Installed is what Install wrote.
type Installed struct {
	servicekit.Installed
	Binary string
	Args   []string
	Env    []servicekit.EnvVar
	// Warnings are things the user should know but that didn't stop the
	// install, e.g. PATH entries that were dropped.
	Warnings []string
}

// Install writes the unit or plist, then enables and (re)starts the
// service, so a reinstall picks up the new environment.
func (m *Manager) Install(ctx context.Context) (*Installed, error) {
	svc, warnings, err := m.set.installable()
	if err != nil {
		return nil, err
	}
	// A CLI resolving the runtime dir somewhere else than the daemon
	// would never find the socket.
	if got, want := m.set.Runtime.Path, m.ExpectedRuntimeDir(); got != want {
		warnings = append(warnings, fmt.Sprintf(
			"your runtime dir is %s, but the service's will be %s: the CLI won't find the daemon's socket "+
				"until XDG_RUNTIME_DIR is %s in your shell", got, want, filepath.Dir(want)))
	}
	installer, err := servicekit.New(svc, m.kit)
	if err != nil {
		return nil, err
	}
	res, err := installer.Install(ctx)
	if err != nil {
		return nil, err
	}
	return &Installed{Installed: *res, Binary: svc.Binary, Args: svc.Args, Env: svc.Env, Warnings: warnings}, nil
}

// ExpectedRuntimeDir is the runtime directory the service's daemon gets, so
// where its control socket lives: logind's for systemd, which ignores the
// shell's, and the one Install resolves for launchd, whose plist writes it.
func (m *Manager) ExpectedRuntimeDir() string {
	if dir := m.RuntimeDir(); dir != "" {
		return dir
	}
	return m.set.Runtime.Path
}

// ServicePATH is the PATH Install writes for a shell's PATH.
func ServicePATH(shell string) string {
	clean, _ := servicekit.CleanPATH(shell)
	return clean
}

// LogsAt is where the installed service's daemon logs go on goos: the
// launchd plist sends them to logDir, and the systemd unit leaves them to
// the journal.
func LogsAt(goos platform.OS, logDir string) string {
	if goos.HasLaunchd() {
		return logDir
	}
	return "journalctl --user -u " + Name + ".service"
}
