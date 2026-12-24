package cli

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/execx"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi"
)

func webURL(addr string) string {
	ap, err := netip.ParseAddrPort(addr)
	if err != nil || ap.Port() == 0 || ap.Addr().Zone() != "" {
		return ""
	}
	ip := ap.Addr()
	if ip.IsUnspecified() {
		ip = netip.IPv6Loopback()
		if ap.Addr().Is4() {
			ip = netip.AddrFrom4([4]byte{127, 0, 0, 1})
		}
	}
	return "http://" + strings.TrimSuffix(netip.AddrPortFrom(ip, ap.Port()).String(), ":80")
}

// everyAddress says that webURL names only one of the addresses the listener
// at addr answers on.
func everyAddress(addr string) string {
	if ap, err := netip.ParseAddrPort(addr); err != nil || !ap.Addr().IsUnspecified() {
		return ""
	}
	return " (and this machine's network addresses)"
}

func (a *app) webCmd() *cobra.Command {
	web := &cobra.Command{Use: "web", Short: "Use the daemon's web interface"}
	web.AddCommand(&cobra.Command{Use: "open", Short: "Open the running web interface in your browser", Args: cobra.NoArgs, RunE: a.openWeb})
	return web
}

func (a *app) openWeb(cmd *cobra.Command, _ []string) error {
	h, err := call(a, cmd, api.HealthRoute, nil)
	if err != nil {
		return err
	}
	url := webURL(h.WebAddr)
	if url == "" {
		return fmt.Errorf("web is disabled or unavailable; check web.enabled in %s and restart the daemon", h.ConfigFile)
	}
	if _, err = fmt.Fprintf(cmd.OutOrStdout(), "web %s\nconfig %s\n", url, h.ConfigFile); err != nil {
		return err
	}
	opener := "xdg-open"
	if a.deps.Env.OS.HasLaunchd() {
		opener = "open"
	}
	res, err := a.deps.Commands.Run(cmd.Context(), &execx.Command{Path: opener, Args: []string{url}})
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("%s exited %d: %s", opener, res.ExitCode, strings.TrimSpace(res.Stderr))
	}
	return nil
}

func (a *app) reportWeb(ctx context.Context, out *errWriter, s *installSummary) {
	if !s.cfg.Web.Enabled || !webapi.Bundled {
		return
	}
	if warning := s.cfg.Web.ExposureWarning(); warning != "" {
		out.printf("%s\n", warning)
	}
	if info := s.cfg.Web.ExposureInfo(); info != "" {
		out.printf("%s\n", info)
	}
	wait := a.deps.healthWait
	if wait == 0 {
		wait = 10 * time.Second
	}
	c := control.NewClient(s.serviceSocket, "")
	h, err := a.waitHealth(ctx, c, wait, func(h *api.Health) error {
		if h.ConfigFile != s.configFile || webURL(h.WebAddr) == "" {
			return errors.New("daemon has not reported its web address")
		}
		return nil
	})
	if err != nil {
		out.printf("web configured at %s, startup unconfirmed (%v). Check slop-bot health.\n", s.cfg.Web.Listen, err)
		return
	}
	out.printf("web %s (slop-bot web open)\n", webURL(h.WebAddr))
}
