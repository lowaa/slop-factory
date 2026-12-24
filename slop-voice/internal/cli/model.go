package cli

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/devices"
	"github.com/lowaa/slop-factory/slop-voice/internal/manage"
	"github.com/lowaa/slop-factory/slop-voice/internal/models"
)

// modelCommands word what package manage does, whether or not the service runs.
type modelCommands struct {
	*app
	asJSON bool
}

func (a *app) model() *cobra.Command {
	m := &modelCommands{app: a}
	c := &cobra.Command{
		Use: "model", Short: "The models that Slop Voice runs on this machine",
		Long: "Install and look after the models that Slop Voice runs itself. Installing one doesn't use it: a profile " +
			"in the configuration does, from the next `config reload` or restart. Models behind an endpoint are " +
			"looked after by whoever runs that.",
	}
	c.PersistentFlags().BoolVar(&m.asJSON, "json", false, "print the outcome as JSON")
	c.AddCommand(m.list(), m.install(), m.verify(), m.update(), m.remove(), m.devices())
	return c
}

// result is what a command did about, or found out about, one model.
type result struct {
	Model  string `json:"model"`
	Result string `json:"result"`
	Error  string `json:"error,omitempty"`
}

// did words what was done. The rest is worded by outcome.
var did = map[manage.Result]string{
	manage.Installed:    "installed",
	manage.Already:      "already installed, and its files are intact",
	manage.Updated:      "updated, from the next `slop-voice config reload` or restart",
	manage.UpToDate:     "up to date",
	manage.Uncatalogued: "no longer in the catalogue, so there is nothing newer",
	manage.Intact:       "intact",
	manage.Removed:      "removed",
	manage.Failed:       "failed",
}

// advise words what went wrong with a model, with the command that would help.
func advise(o *manage.Outcome) string {
	name, err := o.Model, o.Err
	var leftover *manage.LeftoverError
	switch {
	case errors.As(err, &leftover):
		return did[o.Result] + ", but " + err.Error()
	case errors.Is(err, manage.ErrUnknownModel):
		return err.Error() + ": `slop-voice model list` shows them"
	case errors.Is(err, manage.ErrNothingToUpdate):
		return err.Error() + ". To install it: slop-voice model install " + name
	case errors.Is(err, models.ErrDamaged):
		return err.Error() + ". To replace it: slop-voice model install " + name
	case errors.Is(err, models.ErrInUse):
		return err.Error() + ": run `slop-voice config reload` first"
	}
	return err.Error()
}

// operation is one of manage's.
type operation = func(context.Context, *manage.Request) (*manage.Report, error)

// each runs one of manage's operations on names, says what came of each, and
// fails if any did.
func (m *modelCommands) each(c *cobra.Command, names []string, do operation) (*manage.Report, error) {
	results := []*result{}
	report, err := do(c.Context(), &manage.Request{
		Names:    names,
		Progress: func(model *config.Model) models.Progress { return progress(c, model) },
		Done: func(o *manage.Outcome) {
			r := &result{Model: o.Model, Result: did[o.Result]}
			said := r.Result
			if o.Err != nil {
				r.Result, r.Error = did[manage.Failed], advise(o)
				said = r.Error
			}
			results = append(results, r)
			if !m.asJSON {
				c.Printf("%s: %s\n", o.Model, said)
			}
		},
	})
	if err != nil {
		return nil, err
	}
	if m.asJSON {
		err = printJSON(c, results)
	}
	if failed := report.Failed(); failed > 0 {
		err = errors.Join(err, fmt.Errorf("%d of %d failed", failed, len(report.Names)))
	}
	return report, errors.Join(c.Context().Err(), err)
}

type listed struct {
	Model       string      `json:"model"`
	Kind        config.Kind `json:"kind,omitempty"`
	State       string      `json:"state"`
	Size        int64       `json:"size,omitempty"`
	Licence     string      `json:"licence,omitempty"`
	Description string      `json:"description,omitempty"`
	Devices     []string    `json:"devices,omitempty"`
	SelectedBy  []string    `json:"selected_by,omitempty"`
}

type listing struct {
	Models  []*listed                 `json:"models"`
	Presets map[string]*config.Preset `json:"presets,omitempty"`
}

// states words a model's state.
var states = map[manage.State]string{
	manage.StateNotInstalled: "not installed",
	manage.StateInstalled:    "installed",
	manage.StateOutdated:     "update available",
	manage.StateUncatalogued: "installed, but no longer in the catalogue",
}

func (m *modelCommands) list() *cobra.Command {
	return &cobra.Command{
		Use: "list", Short: "Show the models and presets, and which are installed", Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			found, err := m.models.List()
			if err != nil {
				return err
			}
			l := &listing{Models: []*listed{}, Presets: found.Presets}
			for _, x := range found.Models {
				row := &listed{Model: x.Name, State: states[x.State], SelectedBy: manage.Strings(x.SelectedBy)}
				if model := x.Model; model != nil {
					row.Kind, row.Size, row.Licence = model.Kind, model.Size(), model.Licence
					row.Description, row.Devices = model.Description, model.Devices
				}
				l.Models = append(l.Models, row)
			}
			if m.asJSON {
				return printJSON(c, l)
			}
			return l.print(c)
		},
	}
}

func (l *listing) print(c *cobra.Command) error {
	w := tabwriter.NewWriter(c.OutOrStdout(), 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "MODEL\tKIND\tSIZE\tRUNS ON\tLICENCE\tSTATE\tSELECTED BY")
	for _, x := range l.Models {
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", x.Model, x.Kind, size(x.Size), strings.Join(x.Devices, ", "),
			x.Licence, x.State, strings.Join(x.SelectedBy, ", "))
	}
	if len(l.Presets) > 0 {
		_, _ = fmt.Fprintln(w, "\nPRESET\tMODELS\tFOR")
	}
	for _, name := range slices.Sorted(maps.Keys(l.Presets)) {
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\n", name, strings.Join(l.Presets[name].Models, ", "), l.Presets[name].Description)
	}
	return w.Flush()
}

func size(n int64) string {
	switch {
	case n == 0:
		return ""
	case n < 1_000_000:
		return fmt.Sprintf("%d kB", (n+999)/1000)
	case n < 1_000_000_000:
		return fmt.Sprintf("%d MB", n/1_000_000)
	}
	return fmt.Sprintf("%.1f GB", float64(n)/1e9)
}

func (m *modelCommands) install() *cobra.Command {
	return &cobra.Command{
		Use: "install <model or preset>...", Short: "Download models, without using them yet", Args: cobra.MinimumNArgs(1),
		RunE: func(c *cobra.Command, names []string) error {
			report, err := m.each(c, names, m.models.Install)
			if report != nil && !m.asJSON {
				suggest(c, report.Config, report.Names)
			}
			return err
		},
	}
}

// progress says what is being downloaded, and how far a large file is.
func progress(c *cobra.Command, model *config.Model) models.Progress {
	const large = 100_000_000
	var last *config.File
	var tenths int64
	return func(f *config.File, received int64) {
		if f != last {
			from := ""
			if u, err := url.Parse(f.URL); err == nil {
				from = u.Host
			}
			licence := ""
			if model.Licence != "" {
				licence = ", licence " + model.Licence
			}
			c.PrintErrf("%s: downloading %s, %s, from %s%s\n", model.Name, f.Name, size(f.Size), from, licence)
			last, tenths = f, 0
		}
		if now := received * 10 / f.Size; f.Size >= large && now > tenths {
			tenths = now
			c.PrintErrf("%s: %s %d%%\n", model.Name, f.Name, now*10)
		}
	}
}

// suggest shows what to change in the configuration to use each model.
func suggest(c *cobra.Command, cfg *config.Config, names []string) {
	for _, name := range names {
		model := cfg.Catalogue().Models[name]
		if model == nil || len(manage.Users(cfg, name, true)) > 0 {
			continue
		}
		if by := manage.Users(cfg, name, false); len(by) > 0 {
			c.Printf("\nto use %s, select %s, and run `slop-voice config reload`\n", name, by[0])
			continue
		}
		c.Printf("\nto use %s, add a profile, select it, and run `slop-voice config reload`:\n", name)
		c.Printf("selected:\n  %s: %s\n%s:\n  %s:\n    adapter: %s\n    model: %s\n    device: %s\n",
			model.Kind, name, model.Kind, name, model.Adapter, name, model.Devices[0])
		if len(model.Voices) > 0 {
			c.Printf("    voices: [%s]\n", strings.Join(model.Voices, ", "))
		}
	}
}

func (m *modelCommands) verify() *cobra.Command {
	return &cobra.Command{
		Use: "verify [model or preset]...", Short: "Check installed models' files against their checksums",
		RunE: m.run(m.models.Verify),
	}
}

func (m *modelCommands) update() *cobra.Command {
	return &cobra.Command{
		Use: "update [model or preset]...", Short: "Install the newer versions of installed models",
		Long: "Install the version that this slop-voice's catalogue, or your configuration, now has of each installed " +
			"model. A running service uses it from the next `config reload` or restart, and keeps the old one until then.",
		RunE: m.run(m.models.Update),
	}
}

func (m *modelCommands) remove() *cobra.Command {
	return &cobra.Command{
		Use: "remove <model or preset>...", Short: "Delete installed models that nothing uses", Args: cobra.MinimumNArgs(1),
		RunE: m.run(m.models.Remove),
	}
}

// run is a command that does nothing but do.
func (m *modelCommands) run(do operation) func(*cobra.Command, []string) error {
	return func(c *cobra.Command, names []string) error {
		_, err := m.each(c, names, do)
		return err
	}
}

func (m *modelCommands) devices() *cobra.Command {
	return &cobra.Command{
		Use: "devices", Short: "Show the graphics cards that a profile's device can name", Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			cards, err := m.cards.Cards()
			if err != nil {
				return err
			}
			if m.asJSON {
				return printJSON(c, append([]*devices.Card{}, cards...))
			}
			if len(cards) == 0 {
				c.Println("no graphics card: models run on the cpu")
				return nil
			}
			plain, err := m.cards.Find("gpu")
			for _, card := range cards {
				memory, note := "memory unknown", ""
				if card.Memory > 0 {
					memory = fmt.Sprintf("%.1f GiB", float64(card.Memory)/(1<<30))
				}
				if plain != nil && plain.Number == card.Number {
					note = ", which plain gpu means"
				}
				c.Printf("gpu:%d  %s %s, %s, at %s%s\n", card.Number, card.Vendor, card.ID, memory, card.Address, note)
			}
			if err != nil {
				c.Println("plain gpu is refused here, as it isn't clear which is the largest: use a number")
			}
			return nil
		},
	}
}
