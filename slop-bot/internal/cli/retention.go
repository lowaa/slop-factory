package cli

import (
	"errors"
	"io"
	"time"

	"github.com/spf13/cobra"

	"github.com/lowaa/slop-factory/slop-bot/internal/retention"
)

func (a *app) retentionCmd() *cobra.Command {
	c := &cobra.Command{Use: "retention", Short: "Inspect local retention", Args: cobra.NoArgs}
	c.AddCommand(&cobra.Command{Use: "preview", Short: "Show what would expire under the config file, without deleting anything", Args: cobra.NoArgs, RunE: a.retentionPreview})
	return c
}

func (a *app) retentionPreview(cmd *cobra.Command, _ []string) error {
	if a.deps.Token != "" {
		return withExit(exitNoPerm, errors.New("only the user may preview retention"))
	}
	p, err := a.paths()
	if err != nil {
		return err
	}
	cfg, err := a.loadConfig(p)
	if err != nil {
		return err
	}
	plan, err := retention.Inspect(cmd.Context(), p, cfg, a.clock().Now())
	if err != nil {
		return err
	}
	return a.emit(cmd, plan, func(w io.Writer) error {
		out := &errWriter{w: w}
		out.printf("Retention preview at %s (config file, no changes)\n", plan.At.Format(time.RFC3339))
		for _, g := range append(append(plan.Tickets, plan.Standalone...), plan.Uploads...) {
			reason := g.Hold
			if g.Eligible {
				reason = "eligible"
			}
			date := ""
			if !g.Deadline.IsZero() {
				date = " " + g.Deadline.Format(time.RFC3339Nano)
			}
			out.printf("%s %s  %s%s  %v\n", g.ID, g.Status, reason, date, g.Records)
		}
		out.printf("Unlinked events past retention: %d of %d\n", plan.ExpiredEvents, plan.UnlinkedEvents)
		if len(plan.Unresolved) > 0 {
			out.printf("Unresolved links kept: %v\n", plan.Unresolved)
		}
		return out.err
	})
}
