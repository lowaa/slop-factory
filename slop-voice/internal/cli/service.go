package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"

	servicekit "github.com/lowaa/go-service-kit"
	"github.com/spf13/cobra"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/control"
	"github.com/lowaa/slop-factory/slop-voice/internal/service"
)

const (
	unitName = "slop-voice"
	// stopTimeout is past what the service takes at worst: 15 seconds for
	// requests in flight, and then its models to free.
	stopTimeout = 30 * time.Second
	askEvery    = 100 * time.Millisecond
	askTimeout  = 10 * time.Second
)

func (a *app) service() *cobra.Command {
	c := &cobra.Command{
		Use: "service", Short: "Install and control slop-voice as a service of your account",
		Long: "Install and control slop-voice as a systemd user service. It is started at boot or login, and again if it fails.",
	}
	c.AddCommand(a.serviceInstall(), a.serviceUninstall(), a.serviceStatus(), a.serviceStop(),
		a.serviceStart("start", "Start the installed service", servicekit.Manager.Start),
		a.serviceStart("restart", "Restart the installed service, ending conversations", servicekit.Manager.Restart))
	return c
}

// manager is the service manager's view of slop-voice, run from binary with
// the paths this shell resolves. dropped is what was left out of its PATH.
func (a *app) manager(binary string) (m servicekit.Manager, dropped []string, err error) {
	host := a.host
	if host == nil {
		if host, err = servicekit.CurrentHost(); err != nil {
			return nil, nil, err
		}
	}
	if host.OS != servicekit.Linux {
		return nil, nil, errors.New("slop-voice is installed as a service on Linux only: elsewhere, run `slop-voice serve`")
	}
	if binary == "" {
		if binary, err = servicekit.NewBinaryFinder(unitName).Find(); err != nil {
			return nil, nil, fmt.Errorf("finding the slop-voice binary: %w", err)
		}
	}
	path, err := filepath.Abs(a.configPath)
	if err != nil {
		return nil, nil, err
	}
	search, dropped := servicekit.CleanPATH(os.Getenv("PATH"))
	env := []servicekit.EnvVar{{Name: "PATH", Value: search}, {Name: config.PathVariable, Value: path}}
	if data := os.Getenv("XDG_DATA_HOME"); filepath.IsAbs(data) {
		env = append(env, servicekit.EnvVar{Name: "XDG_DATA_HOME", Value: data})
	}
	m, err = servicekit.New(&servicekit.Service{
		Name: unitName, Description: "Slop Voice: speech for Slop-bot's Console",
		Binary: binary, Args: []string{"serve"}, Env: env, StopTimeout: stopTimeout,
		// At boot, a Tailscale address to listen on can be a while in coming.
		Restart: servicekit.RestartPolicy{NoStartLimit: true},
		Systemd: servicekit.Systemd{Settings: []servicekit.Setting{
			{Name: "NoNewPrivileges", Value: "yes"}, {Name: "UMask", Value: "0077"},
		}},
	}, &servicekit.Options{Host: host, Runner: a.runner})
	return m, dropped, err
}

// unit is the manager of the service that is installed, and its environment.
func (a *app) unit() (servicekit.Manager, map[string]string, error) {
	m, _, err := a.manager("")
	if err != nil {
		return nil, nil, err
	}
	env, err := m.InstalledEnv()
	if errors.Is(err, servicekit.ErrNotInstalled) {
		return nil, nil, fmt.Errorf("%w: run `slop-voice service install` first", err)
	}
	return m, env, err
}

// installed is unit for a command that needs the service's config: from here
// on a uses that, whatever this shell's would be.
func (a *app) installed(c *cobra.Command) (servicekit.Manager, map[string]string, error) {
	m, env, err := a.unit()
	if err != nil {
		return nil, nil, err
	}
	path := env[config.PathVariable]
	if path == "" {
		return nil, nil, fmt.Errorf("%s doesn't say which config the service uses: run `slop-voice service install` again", m.UnitPath())
	}
	if c.Flags().Changed("config") {
		if asked, err := filepath.Abs(a.configPath); err != nil || asked != path {
			return nil, nil, fmt.Errorf("the service uses %s, not %s: `slop-voice service install --config` changes that", path, a.configPath)
		}
	}
	a.configPath = path
	return m, env, nil
}

// startable is the config, once nothing in it would stop the service from
// starting. The service manager would try such a service again for ever.
func (a *app) startable(ctx context.Context, m servicekit.Manager) (*config.Config, error) {
	cfg, err := a.load()
	if err != nil {
		return nil, err
	}
	if _, err := readSecrets(cfg); err != nil {
		return nil, err
	}
	if err := m.Preflight(ctx); err != nil {
		return nil, err
	}
	st, err := m.Status(ctx)
	if err != nil {
		return nil, err
	}
	if st.Running && a.has(ctx, cfg.Listen) {
		return cfg, nil
	}
	// The service couldn't have it, and what does would be taken for the
	// service.
	if conn, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "tcp", cfg.Listen); err == nil {
		_ = conn.Close()
		return nil, fmt.Errorf("something else is listening at %s: stop it first, or change `listen`", cfg.Listen)
	}
	return cfg, nil
}

// has reports whether the running service is what holds listen. The port
// decides, as 0.0.0.0 has every address's. One that can't be asked has it, so
// that it can still be restarted.
func (a *app) has(ctx context.Context, listen string) bool {
	ctx, cancel := context.WithTimeout(ctx, askTimeout)
	defer cancel()
	now, err := control.Address(ctx, a.socket)
	if err != nil {
		return true
	}
	_, held, _ := net.SplitHostPort(now)
	_, wanted, _ := net.SplitHostPort(listen)
	return held == wanted
}

// waiting is how long a command waits for voice.
type waiting struct {
	ready   bool
	timeout time.Duration
}

func (w *waiting) flags(c *cobra.Command) {
	c.Flags().BoolVar(&w.ready, "wait", false, "wait until voice is ready, and fail if it doesn't get there")
	c.Flags().DurationVar(&w.timeout, "timeout", 2*time.Minute, "how long --wait waits")
}

// started waits for the service to answer, or to be ready, and says how it
// is. A service that has only just started is seldom ready.
func (a *app) started(c *cobra.Command, m servicekit.Manager, listen string, w *waiting) error {
	limit := a.answerIn
	if w.ready {
		limit = w.timeout
	}
	ctx, cancel := context.WithTimeout(c.Context(), limit)
	defer cancel()
	ready := a.ask(ctx, listen, w.ready)
	if err := c.Context().Err(); err != nil {
		return err
	}
	if ready == nil {
		return fmt.Errorf("started, but it doesn't answer at %s after %s. It is started again for as long as it fails: see %s",
			listen, limit, m.Logs())
	}
	printReadiness(c, ready)
	switch {
	case ready.Ready:
		c.Println("voice is ready")
	case w.ready:
		return fmt.Errorf("running, but not ready after %s", limit)
	default:
		c.Println("running, but voice isn't ready yet: `slop-voice health` says when it is")
	}
	return nil
}

// ask is the service's last answer before ctx ends: its first, or its first
// as ready.
func (a *app) ask(ctx context.Context, listen string, untilReady bool) *service.Readiness {
	again := time.NewTicker(askEvery)
	defer again.Stop()
	var last *service.Readiness
	for {
		if ready, err := readiness(ctx, listen); err == nil {
			if last = ready; ready.Ready || !untilReady {
				return last
			}
		}
		select {
		case <-ctx.Done():
			return last
		case <-again.C:
		}
	}
}

func (a *app) serviceInstall() *cobra.Command {
	var binary string
	var w waiting
	c := &cobra.Command{
		Use: "install", Short: "Install the service, and start it", Args: cobra.NoArgs,
		Long: "Write the service's unit, enable it and start it, or restart it if it runs. Run it again after moving " +
			"slop-voice or its config, or after changing PATH or XDG_DATA_HOME. It never changes the config or the models.",
		RunE: func(c *cobra.Command, _ []string) error {
			m, dropped, err := a.manager(binary)
			if err != nil {
				return err
			}
			cfg, err := a.startable(c.Context(), m)
			if err != nil {
				return err
			}
			done, err := m.Install(c.Context())
			if err != nil {
				return err
			}
			c.Printf("installed %s\nconfig: %s\nmodels: %s\nlogs: %s\n", done.UnitPath, a.configPath, a.modelsDir, m.Logs())
			for _, dir := range dropped {
				c.Printf("left out of the service's PATH, as it isn't absolute: %s\n", dir)
			}
			if done.Linger != servicekit.LingerOn {
				c.Printf("linger: %s. Unless it is on, the service stops when you log out and waits for you to log in after a boot. "+
					"To turn it on: loginctl enable-linger\n", done.Linger)
			}
			return a.started(c, m, cfg.Listen, &w)
		},
	}
	c.Flags().StringVar(&binary, "binary", "", "absolute path of the slop-voice that the service runs (default: this one)")
	w.flags(c)
	return c
}

func (a *app) serviceStart(use, short string, act func(servicekit.Manager, context.Context) error) *cobra.Command {
	var w waiting
	c := &cobra.Command{
		Use: use, Short: short, Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			m, _, err := a.installed(c)
			if err != nil {
				return err
			}
			cfg, err := a.startable(c.Context(), m)
			if err != nil {
				return err
			}
			if err := act(m, c.Context()); err != nil {
				return err
			}
			return a.started(c, m, cfg.Listen, &w)
		},
	}
	w.flags(c)
	return c
}

func (a *app) serviceStop() *cobra.Command {
	return &cobra.Command{
		Use: "stop", Short: "Stop the service until it is started, or the next boot or login", Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			m, _, err := a.unit()
			if err != nil {
				return err
			}
			if err := m.Stop(c.Context()); err != nil {
				return err
			}
			c.Println("stopped")
			return nil
		},
	}
}

func (a *app) serviceUninstall() *cobra.Command {
	return &cobra.Command{
		Use: "uninstall", Short: "Stop the service and remove it, but not its config or models", Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			m, env, err := a.unit()
			if err != nil {
				return err
			}
			if err := m.Uninstall(c.Context()); err != nil {
				return err
			}
			c.Printf("removed %s\nkept: %s and %s\n", m.UnitPath(), cmp.Or(env[config.PathVariable], "the config"), a.modelsOf(env))
			return nil
		},
	}
}

// modelsOf is where a service with env looks for models.
func (a *app) modelsOf(env map[string]string) string {
	return config.ModelsDir(func(name string) (string, bool) { v, ok := env[name]; return v, ok }, a.home)
}

// serviceState is what `service status` says.
type serviceState struct {
	Unit      string `json:"unit"`
	Installed bool   `json:"installed"`
	Enabled   bool   `json:"enabled"`
	Running   bool   `json:"running"`
	// State is systemd's word for it.
	State  string `json:"state"`
	Logs   string `json:"logs"`
	Linger string `json:"linger"`
	Config string `json:"config,omitempty"`
	// Readiness is a running service's own answer, and Problem why there is
	// none.
	Readiness *service.Readiness `json:"readiness,omitempty"`
	Problem   string             `json:"problem,omitempty"`
	// Models is the service's, if this shell's commands use another place.
	Models string `json:"other_models,omitempty"`
}

func (a *app) serviceStatus() *cobra.Command {
	var asJSON bool
	c := &cobra.Command{
		Use: "status", Short: "Show whether the service is installed, running and ready", Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			s, err := a.state(c)
			if err != nil {
				return err
			}
			if asJSON {
				return printJSON(c, s)
			}
			c.Printf("unit: %s\ninstalled: %t\nenabled: %t\nrunning: %t (%s)\nlinger: %s\n",
				s.Unit, s.Installed, s.Enabled, s.Running, s.State, s.Linger)
			if s.Config != "" {
				c.Printf("config: %s\nlogs: %s\n", s.Config, s.Logs)
			}
			if s.Readiness != nil {
				c.Printf("ready: %t\n", s.Readiness.Ready)
				printReadiness(c, s.Readiness)
			}
			if s.Problem != "" {
				c.Printf("problem: %s\n", s.Problem)
			}
			if s.Models != "" {
				c.Printf("models: the service's are in %s, and this shell's commands use %s, as XDG_DATA_HOME differs\n", s.Models, a.modelsDir)
			}
			return nil
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "print it as JSON")
	return c
}

func (a *app) state(c *cobra.Command) (*serviceState, error) {
	m, _, err := a.manager("")
	if err != nil {
		return nil, err
	}
	st, err := m.Status(c.Context())
	if err != nil {
		return nil, err
	}
	s := &serviceState{
		Unit: st.UnitPath, Installed: st.Installed, Enabled: st.Enabled, Running: st.Running,
		State: st.State, Logs: m.Logs(), Linger: string(st.Linger),
	}
	if !st.Installed {
		return s, nil
	}
	_, env, err := a.installed(c)
	if err != nil {
		return nil, err
	}
	s.Config = a.configPath
	if models := a.modelsOf(env); models != a.modelsDir {
		s.Models = models
	}
	cfg, err := a.load()
	if err == nil && st.Running {
		ctx, cancel := context.WithTimeout(c.Context(), askTimeout)
		defer cancel()
		s.Readiness, err = readiness(ctx, cfg.Listen)
	}
	if err != nil {
		s.Problem = err.Error()
	}
	return s, nil
}
