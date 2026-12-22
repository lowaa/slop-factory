package cli

import (
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/statusview"
)

func (a *app) healthCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "health",
		Short: "Check that the daemon is running and answering",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			h, err := call(a, cmd, api.HealthRoute, nil)
			if err != nil {
				return err
			}
			localHealth(h)
			err = a.emit(cmd, h, func(w io.Writer) error { return writeHealth(w, h, a.clock().Now()) })
			if err != nil {
				return err
			}
			if h.TicketFeed != nil {
				if _, err := fmt.Fprintf(cmd.ErrOrStderr(), "slop-bot: warning: the ticket feed can't read its system since %s, "+
					"so no ticket change reaches the agents until it can (it keeps retrying): %s\n",
					h.TicketFeed.Since.Format("2006-01-02 15:04:05"), h.TicketFeed.Error); err != nil {
					return err
				}
			}
			if note := skewOf(h); note != "" {
				_, err = fmt.Fprintf(cmd.ErrOrStderr(), "slop-bot: warning: %s\n", note)
			}
			return err
		},
	}
}

// localHealth puts h's times, sent in UTC, in the user's zone.
func localHealth(h *api.Health) {
	h.StartedAt = h.StartedAt.Local()
	if h.TicketFeed != nil {
		h.TicketFeed.Since = h.TicketFeed.Since.Local()
	}
	if h.Host != nil {
		localHost(h.Host)
	}
}

func writeHealth(w io.Writer, h *api.Health, now time.Time) error {
	o := &errWriter{w: w}
	o.printf("daemon %s running (pid %d) since %s on %s\n", h.Version, h.PID, h.StartedAt.Format("2006-01-02 15:04:05"), h.Socket)
	if h.WebAddr != "" {
		o.printf("web %s\nconfig %s\n", webURL(h.WebAddr), h.ConfigFile)
	}
	if host := statusview.Host(h.Host, now); host != "" {
		o.printf("host %s\n", host)
	}
	return o.err
}
