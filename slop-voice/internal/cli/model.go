package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/url"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/devices"
	"github.com/lowaa/slop-factory/slop-voice/internal/models"
)

// modelCommands work on the files alone, whether or not the service runs.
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

// each runs do on every name, and fails if any did. One model's trouble
// doesn't keep the others from their turn, except when the user stops it.
func (m *modelCommands) each(c *cobra.Command, names []string, do func(name string) (string, error)) error {
	results := []*result{}
	failed := 0
	for _, name := range names {
		done, err := do(name)
		r := &result{Model: name, Result: done}
		if err != nil {
			failed++
			r.Result, r.Error = "failed", err.Error()
			done = r.Error
		}
		results = append(results, r)
		if !m.asJSON {
			c.Printf("%s: %s\n", name, done)
		}
		if c.Context().Err() != nil {
			break
		}
	}
	var err error
	if m.asJSON {
		err = printJSON(c, results)
	}
	if failed > 0 {
		err = errors.Join(err, fmt.Errorf("%d of %d failed", failed, len(names)))
	}
	return errors.Join(c.Context().Err(), err)
}

// settings is the configuration, or an empty one before there is any: a
// model may well be installed first.
func (m *modelCommands) settings() (*config.Config, error) {
	cfg, err := m.load()
	if errors.Is(err, fs.ErrNotExist) {
		return config.Parse(nil, m.source())
	}
	return cfg, err
}

// expand is names with each preset replaced by its models.
func expand(cat *config.Catalogue, names []string) []string {
	var all []string
	for _, name := range names {
		add := []string{name}
		if p := cat.Presets[name]; p != nil && cat.Models[name] == nil {
			add = p.Models
		}
		for _, n := range add {
			if !slices.Contains(all, n) {
				all = append(all, n)
			}
		}
	}
	return all
}

// find is the model called name, or why there is none.
func find(cfg *config.Config, name string) (*config.Model, error) {
	if model := cfg.Catalogue().Models[name]; model != nil {
		return model, nil
	}
	for _, kind := range config.Kinds() {
		for _, p := range cfg.Profiles(kind) {
			if p.Model == name && p.Endpoint.Host() != "" {
				return nil, fmt.Errorf("belongs to the server at %s, which looks after its own models", p.Endpoint.Host())
			}
		}
	}
	return nil, errors.New("no such model: `slop-voice model list` shows them")
}

// users are the profiles that have model: only the selected ones, or all.
func users(cfg *config.Config, model string, selected bool) []string {
	var found []string
	for _, kind := range config.Kinds() {
		for _, name := range slices.Sorted(maps.Keys(cfg.Profiles(kind))) {
			p := cfg.Profiles(kind)[name]
			if p.Model == model && p.Endpoint.Host() == "" && (!selected || cfg.SelectedName(kind) == name) {
				found = append(found, string(kind)+"."+name)
			}
		}
	}
	return found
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

func (m *modelCommands) list() *cobra.Command {
	return &cobra.Command{
		Use: "list", Short: "Show the models and presets, and which are installed", Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			cfg, err := m.settings()
			if err != nil {
				return err
			}
			l, err := m.listing(cfg)
			if err != nil {
				return err
			}
			if m.asJSON {
				return printJSON(c, l)
			}
			if len(l.Models) == 0 {
				c.Println("there are no models yet: this version comes with none, and the configuration adds none")
				return nil
			}
			return l.print(c)
		},
	}
}

func (m *modelCommands) listing(cfg *config.Config) (*listing, error) {
	cat := cfg.Catalogue()
	l := &listing{Models: []*listed{}, Presets: cat.Presets}
	for _, name := range slices.Sorted(maps.Keys(cat.Models)) {
		model := cat.Models[name]
		status, err := m.store.Status(model)
		if err != nil {
			return nil, err
		}
		state := "not installed"
		switch {
		case status.Outdated:
			state = "update available"
		case status.Installed:
			state = "installed"
		}
		l.Models = append(l.Models, &listed{
			Model: name, Kind: model.Kind, State: state, Size: model.Size(), Licence: model.Licence,
			Description: model.Description, Devices: model.Devices, SelectedBy: users(cfg, name, true),
		})
	}
	installed, err := m.store.Installed()
	if err != nil {
		return nil, err
	}
	for _, name := range installed {
		if cat.Models[name] == nil {
			l.Models = append(l.Models, &listed{Model: name, State: "installed, but no longer in the catalogue"})
		}
	}
	return l, nil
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
			cfg, err := m.settings()
			if err != nil {
				return err
			}
			names = expand(cfg.Catalogue(), names)
			err = m.each(c, names, func(name string) (string, error) {
				model, err := find(cfg, name)
				if err != nil {
					return "", err
				}
				return m.fetch(c, model, "installed")
			})
			if !m.asJSON {
				suggest(c, cfg, names)
			}
			return err
		},
	}
}

func (m *modelCommands) fetch(c *cobra.Command, model *config.Model, done string) (string, error) {
	fresh, err := m.store.Install(c.Context(), model, progress(c, model))
	if err != nil {
		return "", err
	}
	if err := m.store.Prune(model); err != nil {
		return "", fmt.Errorf("%s, but its older version is still there: %w", done, err)
	}
	if !fresh {
		return "already installed, and its files are intact", nil
	}
	return done, nil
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
		if model == nil || len(users(cfg, name, true)) > 0 {
			continue
		}
		if by := users(cfg, name, false); len(by) > 0 {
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
		RunE: func(c *cobra.Command, names []string) error {
			cfg, err := m.settings()
			if err != nil {
				return err
			}
			if names, err = m.named(cfg, names); err != nil {
				return err
			}
			return m.each(c, names, func(name string) (string, error) {
				model := cfg.Catalogue().Models[name]
				if model == nil {
					model = &config.Model{Name: name} // installed, and no longer in the catalogue
				}
				return "intact", m.check(c.Context(), cfg, model)
			})
		},
	}
}

func (m *modelCommands) check(ctx context.Context, cfg *config.Config, model *config.Model) error {
	h, err := m.store.Open(model)
	if errors.Is(err, models.ErrNotInstalled) {
		if _, unknown := find(cfg, model.Name); unknown != nil {
			return unknown
		}
	}
	if err != nil {
		return err
	}
	defer h.Close()
	err = h.Verify(ctx)
	if errors.Is(err, models.ErrDamaged) {
		err = fmt.Errorf("%w. To replace it: slop-voice model install %s", err, model.Name)
	}
	return err
}

// named is names' models, or every installed one for none.
func (m *modelCommands) named(cfg *config.Config, names []string) ([]string, error) {
	if len(names) > 0 {
		return expand(cfg.Catalogue(), names), nil
	}
	return m.store.Installed()
}

func (m *modelCommands) update() *cobra.Command {
	return &cobra.Command{
		Use: "update [model or preset]...", Short: "Install the newer versions of installed models",
		Long: "Install the version that this slop-voice's catalogue, or your configuration, now has of each installed " +
			"model. A running service uses it from the next `config reload` or restart, and keeps the old one until then.",
		RunE: func(c *cobra.Command, names []string) error {
			cfg, err := m.settings()
			if err != nil {
				return err
			}
			asked := len(names) > 0
			if names, err = m.named(cfg, names); err != nil {
				return err
			}
			return m.each(c, names, func(name string) (string, error) {
				model, err := find(cfg, name)
				if err != nil {
					if !asked {
						return "no longer in the catalogue, so there is nothing newer", nil
					}
					return "", err
				}
				status, err := m.store.Status(model)
				if err != nil {
					return "", err
				}
				if !status.Installed {
					return "", fmt.Errorf("%w. To install it: slop-voice model install %s", models.ErrNotInstalled, name)
				}
				if !status.Outdated {
					return "up to date", m.store.Prune(model)
				}
				return m.fetch(c, model, "updated, from the next `slop-voice config reload` or restart")
			})
		},
	}
}

func (m *modelCommands) remove() *cobra.Command {
	return &cobra.Command{
		Use: "remove <model or preset>...", Short: "Delete installed models that nothing uses", Args: cobra.MinimumNArgs(1),
		RunE: func(c *cobra.Command, names []string) error {
			cfg, err := m.settings()
			if err != nil {
				return err // whether it is selected can't be told
			}
			return m.each(c, expand(cfg.Catalogue(), names), func(name string) (string, error) {
				if by := users(cfg, name, true); len(by) > 0 {
					return "", fmt.Errorf("selected by %s: select another, or none, first", strings.Join(by, ", "))
				}
				err := m.store.Remove(name)
				switch {
				case errors.Is(err, models.ErrInUse):
					return "", fmt.Errorf("%w: run `slop-voice config reload` first", err)
				case errors.Is(err, models.ErrNotInstalled):
					if _, unknown := find(cfg, name); unknown != nil {
						return "", unknown
					}
				}
				return "removed", err
			})
		},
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
