package cli

import (
	"context"
	"errors"
	"fmt"
	"runtime"

	servicekit "github.com/lowaa/go-service-kit"
	"github.com/spf13/cobra"
)

const (
	serviceName = "slop-tickets"
	// envFile is where the service's settings are, in systemd's own syntax:
	// %h is the user's home, and the dash lets the file be missing.
	envFile = "-%h/.config/slop-tickets/env"
)

// service is the server's systemd service. open fills it in before each of its
// commands runs.
type service struct {
	servicekit.Manager
	binary string
}

func (a *app) service() *cobra.Command {
	s := &service{}
	c := &cobra.Command{
		Use: "service", Short: "Install and control the server as a systemd user service",
		Long: "Install and control the server as a systemd user service.\n\n" +
			"It takes its settings from ~/.config/slop-tickets/env, which may set\n" +
			"SLOP_TICKETS_LISTEN and SLOP_TICKETS_DB, and nothing from this shell.",
		Args: cobra.NoArgs,
		PersistentPreRunE: func(c *cobra.Command, _ []string) error {
			if c.Flags().Changed("db") {
				return errors.New("the service doesn't take --db: set SLOP_TICKETS_DB in ~/.config/slop-tickets/env")
			}
			return s.open(a.kit)
		},
	}
	c.AddCommand(s.install(), s.status(),
		s.action("uninstall", "Stop and disable the service, and remove its unit. The database and settings stay", servicekit.Manager.Uninstall),
		s.action("start", "Start the service", servicekit.Manager.Start),
		s.action("stop", "Stop the service, until it is started or the next boot", servicekit.Manager.Stop),
		s.action("restart", "Restart the service, to take up a new binary or settings", servicekit.Manager.Restart))
	return c
}

// open describes the service as it is installed from this binary.
func (s *service) open(kit *servicekit.Options) (err error) {
	goos := runtime.GOOS
	if kit != nil && kit.Host != nil {
		goos = kit.Host.OS
	}
	if goos != servicekit.Linux {
		// launchd has no env file, so the server would run without its settings.
		return fmt.Errorf("%w: the service needs systemd; elsewhere, keep `slop-tickets serve` running yourself", servicekit.ErrUnsupported)
	}
	if s.binary, err = servicekit.NewBinaryFinder(serviceName).Find(); err != nil {
		return fmt.Errorf("finding the slop-tickets binary: %w", err)
	}
	s.Manager, err = servicekit.New(&servicekit.Service{
		Name: serviceName, Description: "slop-tickets, the ticket server",
		Binary: s.binary, Args: []string{"serve"},
		// At boot the Tailscale address may be a while in coming, and until
		// it is there the server can't listen on it.
		Restart: servicekit.RestartPolicy{NoStartLimit: true},
		Systemd: servicekit.Systemd{Settings: []servicekit.Setting{
			{Name: "EnvironmentFile", Value: envFile},
			{Name: "UMask", Value: "0077"},
			{Name: "NoNewPrivileges", Value: "yes"},
		}},
	}, kit)
	return err
}

func (s *service) install() *cobra.Command {
	return &cobra.Command{
		Use: "install", Short: "Write the service's unit for this binary, enable it and (re)start it", Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			res, err := s.Install(c.Context())
			if err != nil {
				return err
			}
			c.Printf("installed %s\nit runs %s serve\n", res.UnitPath, s.binary)
			if res.Linger != servicekit.LingerOn {
				c.Printf("linger is %s: to have it run while you are logged out, run `loginctl enable-linger`\n", res.Linger)
			}
			// systemd says that the process started, not that it could listen.
			c.Printf("check that it came up: slop-tickets health --listen <its address>, or %s\n", s.Logs())
			return nil
		},
	}
}

func (s *service) action(use, short string, act func(servicekit.Manager, context.Context) error) *cobra.Command {
	return &cobra.Command{
		Use: use, Short: short, Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			if err := act(s, c.Context()); err != nil {
				return err
			}
			c.Printf("%s: done\n", use)
			return nil
		},
	}
}

func (s *service) status() *cobra.Command {
	return &cobra.Command{
		Use: "status", Short: "Show whether the service is installed, enabled and running", Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			st, err := s.Status(c.Context())
			if err != nil {
				return err
			}
			return table(c.OutOrStdout(), "INSTALLED\tENABLED\tRUNNING\tSTATE\tLINGER\tUNIT", []*servicekit.Status{st}, func(st *servicekit.Status) string {
				return fmt.Sprintf("%t\t%t\t%t\t%s\t%s\t%s", st.Installed, st.Enabled, st.Running, st.State, st.Linger, st.UnitPath)
			})
		},
	}
}
