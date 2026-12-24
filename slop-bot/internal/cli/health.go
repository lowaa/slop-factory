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
				if _, err := fmt.Fprintf(cmd.ErrOrStderr(), "slop-bot: warning: the tickets can't be read since %s, "+
					"so no new ticket starts and no change to one reaches its agent until they can (it keeps retrying): %s\n",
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
	localFeed(h.TicketFeed)
	if h.Host != nil {
		localHost(h.Host)
	}
}

// shortRevision truncates a full VCS revision for display; a revision
// already short enough is shown whole.
func shortRevision(rev string) string {
	const shortLen = 12
	if len(rev) <= shortLen {
		return rev
	}
	return rev[:shortLen]
}

func writeHealth(w io.Writer, h *api.Health, now time.Time) error {
	o := &errWriter{w: w}
	o.printf("daemon %s running (pid %d) since %s on %s\n", h.Version, h.PID, h.StartedAt.Format("2006-01-02 15:04:05"), h.Socket)
	if h.Revision != "" {
		o.printf("revision %s\n", shortRevision(h.Revision))
	}
	if h.WebAddr != "" {
		o.printf("web %s%s\n", webURL(h.WebAddr), everyAddress(h.WebAddr))
		if h.WebExternalOrigin != "" {
			o.printf("web %s\n", h.WebExternalOrigin)
		}
		o.printf("config %s\n", h.ConfigFile)
	}
	if h.Machine != "" {
		o.printf("machine %s\n", h.Machine)
	}
	if host := statusview.Host(h.Host, now); host != "" {
		o.printf("host %s\n", host)
	}
	return o.err
}

// localFeed puts a feed problem's time, sent in UTC, as the user reads it.
func localFeed(p *api.FeedProblem) {
	if p != nil {
		p.Since = p.Since.Local()
	}
}
