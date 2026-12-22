package cli

import (
	"io"

	"github.com/spf13/cobra"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
)

// configCmd is the user's: what agents run on isn't theirs to reload.
func (a *app) configCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "config",
		Short: "Reload the config file into the running daemon",
		Args:  cobra.NoArgs,
	}
	c.AddCommand(&cobra.Command{
		Use:   "reload",
		Short: "Apply the config file's harnesses, default_harness, repos, debt.enabled, doctor.require and host without a restart",
		Long: "Read the config file the daemon started on again, and apply its live keys: harnesses (added, removed " +
			"or changed), default_harness, repos, debt.enabled, doctor.require and host. Every other key it finds changed is listed, and " +
			"waits for a restart. A reload that removes or changes a harness with agents that haven't ended, or a " +
			"repo agents have worktrees of, or drops the harness `harness default` switched to, is refused, and " +
			"nothing of it is applied. Running agents are never moved. Each reload is logged in `events`.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			out, err := call(a, cmd, api.ReloadConfigRoute, nil)
			if err != nil {
				return err
			}
			return a.emit(cmd, out, func(w io.Writer) error { return writeReload(w, out) })
		},
	})
	return c
}

func writeReload(w io.Writer, r *api.ConfigReload) error {
	out := &errWriter{w: w}
	if len(r.Applied) == 0 {
		out.printf("applied: nothing changed\n")
	} else {
		out.printf("applied:\n")
		for _, a := range r.Applied {
			out.printf("  %s\n", a)
		}
	}
	if len(r.Pending) > 0 {
		out.printf("not applied, needs a restart:\n")
		rows := make([][]string, 0, len(r.Pending))
		for _, p := range r.Pending {
			rows = append(rows, []string{p.Key, p.Running + " → " + p.File})
		}
		writeTable(out, rows)
	}
	return out.err
}
