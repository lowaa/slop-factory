package cli

import (
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/textfmt"
)

// concurrencyCmd is the user's: agents get no verb to change how many of
// them run.
func (a *app) concurrencyCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "concurrency",
		Short: "Show or change the concurrency limits without restarting the daemon",
		Long: "Show or change max_active and max_live while the daemon runs. An override is kept in state.db, " +
			"so it outlives a restart, and is checked as the config file is; the file itself is left alone. " +
			"A change gates only new admissions: no running agent is stopped, and below what is in use nothing " +
			"new starts until there is room. Each change is logged in `events`.",
		Args: cobra.NoArgs,
	}
	c.AddCommand(&cobra.Command{
		Use:   "show",
		Short: "Show the limits in force, and where each came from (file, default, derived or override)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			out, err := call(a, cmd, api.ConcurrencyRoute, nil)
			return a.emitConcurrency(cmd, out, err)
		},
	}, a.concurrencySetCmd(), a.concurrencyResetCmd())
	return c
}

func (a *app) concurrencySetCmd() *cobra.Command {
	var urgent bool
	c := &cobra.Command{
		Use:   "set max_active=N [max_live=N]",
		Short: "Override limits; --urgent makes max_active the urgent pool's",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			values := map[string]int{}
			for _, arg := range args {
				name, raw, ok := strings.Cut(arg, "=")
				n, err := strconv.Atoi(raw)
				if !ok || err != nil {
					return withExit(exitUsage, fmt.Errorf("concurrency set: %q isn't key=N", arg))
				}
				key, err := concurrencyKey(name, urgent)
				if err != nil {
					return err
				}
				values[key] = n
			}
			out, err := call(a, cmd, api.SetConcurrencyRoute, &api.ConcurrencySet{Set: values})
			return a.emitConcurrency(cmd, out, err)
		},
	}
	c.Flags().BoolVar(&urgent, "urgent", false, "max_active is the urgent pool's (max_live is every pool's)")
	return c
}

func (a *app) concurrencyResetCmd() *cobra.Command {
	var urgent bool
	c := &cobra.Command{
		Use:   "reset [max_active|max_live]",
		Short: "Drop an override, or every one, back to the config file's value",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			in := &api.ConcurrencyReset{}
			switch {
			case len(args) == 1:
				key, err := concurrencyKey(args[0], urgent)
				if err != nil {
					return err
				}
				in.Keys = []string{key}
			case urgent:
				in.Keys = []string{config.KeyUrgentMaxActive}
			}
			out, err := call(a, cmd, api.ResetConcurrencyRoute, in)
			return a.emitConcurrency(cmd, out, err)
		},
	}
	c.Flags().BoolVar(&urgent, "urgent", false, "the urgent pool's max_active")
	return c
}

// concurrencyKey is the config key name stands for: max_active is the
// urgent pool's with --urgent; max_live counts every pool's processes, so
// --urgent leaves it alone.
func concurrencyKey(name string, urgent bool) (string, error) {
	switch {
	case name == "max_active" && urgent:
		return config.KeyUrgentMaxActive, nil
	case name == "max_active":
		return config.KeyMaxActive, nil
	case name == "max_live":
		return config.KeyMaxLive, nil
	case name == "lead" || name == "leads" || name == config.KeyLeadsMaxActive:
		return config.KeyLeadsMaxActive, nil
	case name == "dev" || name == "devs" || name == config.KeyDevsMaxActive:
		return config.KeyDevsMaxActive, nil
	case name == "review" || name == "reviewer" || name == "reviewers" || name == config.KeyReviewMaxActive:
		return config.KeyReviewMaxActive, nil
	}
	return "", withExit(exitUsage, fmt.Errorf("concurrency: %q isn't max_active, max_live, lead, dev, review or reviewers", name))
}

func (a *app) emitConcurrency(cmd *cobra.Command, out *api.Concurrency, err error) error {
	if err != nil {
		return err
	}
	return a.emit(cmd, out, func(w io.Writer) error {
		o := &errWriter{w: w}
		writeSettings(o, out.Settings)
		return o.err
	})
}

// writeSettings is settings as a table: key, value, source and note.
func writeSettings(out *errWriter, settings []api.Setting) {
	rows := make([][]string, 0, len(settings))
	for _, s := range settings {
		rows = append(rows, []string{s.Key, textfmt.Dash(s.Value), s.Source, s.Note})
	}
	writeTable(out, rows)
}
