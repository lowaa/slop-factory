package cli

import (
	"fmt"
	"io"
	"strconv"
	"time"

	"github.com/spf13/cobra"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/doctor"
	"github.com/lowaa/slop-factory/slop-bot/internal/textfmt"
)

// harnessCmd is the user's: an agent gets no verb to move new work to
// another harness.
func (a *app) harnessCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "harness",
		Short: "Show the harnesses, and switch the default without restarting the daemon",
		Args:  cobra.NoArgs,
	}
	c.AddCommand(a.harnessListCmd(), a.harnessDefaultCmd())
	return c
}

func (a *app) harnessDefaultCmd() *cobra.Command {
	var reset bool
	c := &cobra.Command{
		Use:   "default [<name>]",
		Short: "Show the default harness, or switch it (--reset: back to the config file's)",
		Long: "With no name, show the harness tickets that leave theirs blank go to, and where that comes from. " +
			"With a name, switch it while the daemon runs: tickets not yet started that leave their harness blank " +
			"go to it from now. Running agents, tickets that named a harness and tickets already started are left " +
			"alone. The switch is kept in state.db, so it outlives a restart; the config file isn't edited. " +
			"--reset goes back to the file's default_harness. Each change is logged in `events`.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var out *api.DefaultHarness
			var err error
			switch {
			case reset && len(args) > 0:
				return withExit(exitUsage, fmt.Errorf("harness default: --reset takes no name"))
			case reset:
				out, err = call(a, cmd, api.ResetDefaultHarnessRoute, nil)
			case len(args) == 1:
				out, err = call(a, cmd, api.SetDefaultHarnessRoute, &api.DefaultHarnessSet{Name: args[0]})
			default:
				out, err = call(a, cmd, api.DefaultHarnessRoute, nil)
			}
			if err != nil {
				return err
			}
			return a.emit(cmd, out, func(w io.Writer) error {
				_, err := fmt.Fprintln(w, "default harness: "+describeDefault(out))
				return err
			})
		},
	}
	c.Flags().BoolVar(&reset, "reset", false, "go back to the config file's default_harness")
	return c
}

// describeDefault is the default harness and where it comes from.
func describeDefault(d *api.DefaultHarness) string {
	s := d.Name
	switch {
	case d.Source == string(config.Override):
		s += fmt.Sprintf(" (switched with `slop-bot harness default`; the config file's is %s)", d.File)
	case d.Source == string(config.FromDefault):
		s += " (slop-bot's default: the config file sets no default_harness)"
	default:
		s += " (the config file's default_harness)"
	}
	if d.Ignored != "" {
		s += fmt.Sprintf("; the switch to %s is ignored, as the config file didn't configure it when the daemon started "+
			"(`slop-bot harness default --reset` drops it)", d.Ignored)
	}
	return s
}

// harnessListing is `harness list`: the daemon's harnesses, with doctor's
// checks of each.
type harnessListing struct {
	Default   api.DefaultHarness `json:"default"`
	Harnesses []harnessRow       `json:"harnesses"`
	FileError string             `json:"file_error,omitempty"`
}

type harnessRow struct {
	api.Harness
	Checks []doctor.ResultJSON `json:"checks,omitempty"`
}

func (a *app) harnessListCmd() *cobra.Command {
	var noCheck bool
	c := &cobra.Command{
		Use:   "list",
		Short: "List the harnesses: loaded, usable (doctor's checks), model, plan-limit hold",
		Long: "List the configured harnesses: whether the daemon has each loaded, its driver and model, which is the " +
			"default, how many agents run on it, and its plan-limit hold. Harnesses the config file adds, removes " +
			"or changes since the daemon last read it are marked, until `slop-bot config reload`. Each is checked as " +
			"`doctor` checks it (installed, a tested version, signed in, its model), which spends no model tokens; " +
			"--no-check leaves that out.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			hs, err := call(a, cmd, api.HarnessesRoute, nil)
			if err != nil {
				return err
			}
			out := &harnessListing{Default: hs.Default, Harnesses: []harnessRow{}, FileError: hs.FileError}
			for _, h := range hs.Harnesses {
				out.Harnesses = append(out.Harnesses, harnessRow{Harness: h})
			}
			if !noCheck {
				a.checkHarnesses(cmd, out)
			}
			return a.emit(cmd, out, func(w io.Writer) error { return writeHarnesses(w, out, a.clock().Now()) })
		},
	}
	c.Flags().BoolVar(&noCheck, "no-check", false, "leave doctor's checks out")
	return c
}

// checkHarnesses runs doctor's checks of each harness, as this shell sees
// it: the daemon's environment may differ, as `doctor` says of the
// service.
func (a *app) checkHarnesses(cmd *cobra.Command, out *harnessListing) {
	p, perr := a.paths()
	d := a.newDoctor(cmd, p, perr, &loadedConfig{cfg: &config.Config{DefaultHarness: out.Default.Name}}, false)
	for i := range out.Harnesses {
		h := &out.Harnesses[i]
		res := d.Harness(cmd.Context(), h.Name, &config.HarnessConfig{Driver: h.Driver, Model: h.Model, APIKeyOptIn: h.APIKeyOptIn})
		h.Checks = (&doctor.Report{Results: res}).JSON("").Results
	}
}

func writeHarnesses(w io.Writer, l *harnessListing, now time.Time) error {
	out := &errWriter{w: w}
	out.printf("default harness: %s\n", describeDefault(&l.Default))
	rows := [][]string{{"HARNESS", "DEFAULT", "LOADED", "DRIVER", "MODEL", "AGENTS", "HOLD", "CHECKS"}}
	var notes []string
	for _, h := range l.Harnesses {
		def := ""
		if h.Default {
			def = "*"
		}
		rows = append(rows, []string{h.Name, def, loadedCell(&h), h.Driver, textfmt.Dash(h.Model), strconv.Itoa(h.LiveAgents),
			holdCell(&h.Harness, now), checksCell(h.Checks)})
		notes = append(notes, harnessNotes(&h)...)
	}
	_ = textfmt.Table(out, "", rows) // out keeps the error
	if l.FileError != "" {
		notes = append(notes, "the config file couldn't be read, so what it changes isn't shown: "+l.FileError)
	}
	for _, n := range notes {
		out.printf("%s\n", n)
	}
	return out.err
}

func loadedCell(h *harnessRow) string {
	switch {
	case h.File == config.Added:
		return "no (reload)"
	case h.Loaded:
		return "yes"
	}
	return "no"
}

func holdCell(h *api.Harness, now time.Time) string {
	if h.HeldUntil.IsZero() {
		return "-"
	}
	return "held " + textfmt.Duration(h.HeldUntil.Sub(now))
}

// checksCell is the worst of doctor's checks; "-" when none ran.
func checksCell(checks []doctor.ResultJSON) string {
	worst := "-"
	for _, c := range checks {
		switch {
		case c.Level == "fail":
			return "FAIL"
		case c.Level == "warn":
			worst = "warn"
		case worst == "-":
			worst = "ok"
		}
	}
	return worst
}

// harnessNotes say what the table can't: why a harness isn't loaded, what
// the file changes, and each check that didn't pass, with its fix.
func harnessNotes(h *harnessRow) []string {
	var out []string
	switch h.File {
	case config.Added:
		out = append(out, fmt.Sprintf("%s: added in the config file; `slop-bot config reload` loads it", h.Name))
	case config.Removed:
		out = append(out, fmt.Sprintf("%s: removed from the config file; `slop-bot config reload` unloads it", h.Name))
	case config.Changed:
		out = append(out, fmt.Sprintf("%s: changed in the config file; `slop-bot config reload` applies it", h.Name))
	}
	if h.NotLoaded != "" {
		out = append(out, fmt.Sprintf("%s: not loaded: %s", h.Name, h.NotLoaded))
	}
	for _, c := range h.Checks {
		if c.Level != "warn" && c.Level != "fail" {
			continue
		}
		n := fmt.Sprintf("%s: %s %s: %s", h.Name, c.Level, c.Name, c.Detail)
		if c.Fix != "" {
			n += " (fix: " + c.Fix + ")"
		}
		out = append(out, n)
	}
	return out
}
