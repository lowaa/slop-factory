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

func (a *app) service() *cobra.Command {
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
			return nil
		},
	}
	c.AddCommand(a.serviceInstall(), a.serviceStatus(),
		a.serviceAction("uninstall", "Stop and disable the service, and remove its unit. The database and settings stay", servicekit.Manager.Uninstall),
		a.serviceAction("start", "Start the service", servicekit.Manager.Start),
		a.serviceAction("stop", "Stop the service, until it is started or the next boot", servicekit.Manager.Stop),
		a.serviceAction("restart", "Restart the service, to take up a new binary or settings", servicekit.Manager.Restart))
	return c
}

// manager is the service as it is installed from this binary.
func (a *app) manager() (servicekit.Manager, error) {
	goos := runtime.GOOS
	if a.kit != nil && a.kit.Host != nil {
		goos = a.kit.Host.OS
	}
	if goos != servicekit.Linux {
		// launchd has no env file, so the server would run without its settings.
		return nil, fmt.Errorf("%w: the service needs systemd; elsewhere, keep `slop-tickets serve` running yourself", servicekit.ErrUnsupported)
	}
	binary, err := servicekit.NewBinaryFinder(serviceName).Find()
	if err != nil {
		return nil, fmt.Errorf("finding the slop-tickets binary: %w", err)
	}
	return servicekit.New(&servicekit.Service{
		Name: serviceName, Description: "slop-tickets, the ticket server",
		Binary: binary, Args: []string{"serve"},
		// At boot the Tailscale address may be a while in coming, and until
		// it is there the server can't listen on it.
		Restart: servicekit.RestartPolicy{NoStartLimit: true},
		Systemd: servicekit.Systemd{Settings: []servicekit.Setting{
			{Name: "EnvironmentFile", Value: envFile},
			{Name: "UMask", Value: "0077"},
			{Name: "NoNewPrivileges", Value: "yes"},
		}},
	}, a.kit)
}

func (a *app) serviceInstall() *cobra.Command {
	return &cobra.Command{
		Use: "install", Short: "Write the service's unit for this binary, enable it and (re)start it", Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			m, err := a.manager()
			if err != nil {
				return err
			}
			res, err := m.Install(c.Context())
			if err != nil {
				return err
			}
			binary, err := m.InstalledBinary()
			if err != nil {
				return err
			}
			c.Printf("installed %s\nit runs %s serve\n", res.UnitPath, binary)
			if res.Linger != servicekit.LingerOn {
				c.Printf("linger is %s: to have it run while you are logged out, run `loginctl enable-linger`\n", res.Linger)
			}
			// systemd says that the process started, not that it could listen.
			c.Printf("check that it came up: slop-tickets health --listen <its address>, or %s\n", m.Logs())
			return nil
		},
	}
}

func (a *app) serviceAction(use, short string, act func(servicekit.Manager, context.Context) error) *cobra.Command {
	return &cobra.Command{
		Use: use, Short: short, Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			m, err := a.manager()
			if err != nil {
				return err
			}
			if err := act(m, c.Context()); err != nil {
				return err
			}
			c.Printf("%s: done\n", use)
			return nil
		},
	}
}

func (a *app) serviceStatus() *cobra.Command {
	return &cobra.Command{
		Use: "status", Short: "Show whether the service is installed, enabled and running", Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			m, err := a.manager()
			if err != nil {
				return err
			}
			st, err := m.Status(c.Context())
			if err != nil {
				return err
			}
			return table(c.OutOrStdout(), "INSTALLED\tENABLED\tRUNNING\tSTATE\tLINGER\tUNIT", []*servicekit.Status{st}, func(s *servicekit.Status) string {
				return fmt.Sprintf("%t\t%t\t%t\t%s\t%s\t%s", s.Installed, s.Enabled, s.Running, s.State, s.Linger, s.UnitPath)
			})
		},
	}
}
