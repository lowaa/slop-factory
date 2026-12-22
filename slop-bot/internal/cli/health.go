package cli

import (
	"fmt"
	"io"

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
			// Times are sent in UTC; this one is the user's to read.
			h.StartedAt = h.StartedAt.Local()
			if h.TicketFeed != nil {
				h.TicketFeed.Since = h.TicketFeed.Since.Local()
			}
			if h.Host != nil {
				localHost(h.Host)
			}
			err = a.emit(cmd, h, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "daemon %s running (pid %d) since %s on %s\n",
					h.Version, h.PID, h.StartedAt.Format("2006-01-02 15:04:05"), h.Socket)
				if err == nil && h.WebAddr != "" {
					_, err = fmt.Fprintf(w, "web %s\nconfig %s\n", webURL(h.WebAddr), h.ConfigFile)
				}
				if host := statusview.Host(h.Host, a.clock().Now()); err == nil && host != "" {
					_, err = fmt.Fprintln(w, "host "+host)
				}
				return err
			})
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
