package cli

import (
	"io"

	"github.com/spf13/cobra"

	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/slop-bot/internal/service"
	"github.com/lowaa/slop-factory/slop-bot/internal/textfmt"
)

func (a *app) pathsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "paths",
		Short: "Show where slop-bot keeps its files",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := a.paths()
			if err != nil {
				return err
			}
			cfgFile := p.ConfigFile()
			if a.configPath != "" {
				cfgFile = a.configPath
			}
			rows := [][]string{
				{"config file", cfgFile, ""},
				{"config dir", p.Config.Path, origin(p.Config)},
				{"data dir", p.Data.Path, origin(p.Data)},
				{"local tickets db", p.TicketsDB(), ""},
				{"GitHub tickets db", p.GitHubDB(), ""},
				{"conversations db", p.ConversationsDB(), ""},
				{"artifact index", p.ArtifactsDB(), ""},
				{"artifact objects", p.ObjectsDir(), ""},
				{"state dir", p.State.Path, origin(p.State)},
				{"state db", p.StateDB(), ""},
				{"service logs", service.LogsAt(a.deps.Env.OS, p.LogDir()), ""},
				{"cache dir", p.Cache.Path, origin(p.Cache)},
				{"runtime dir", p.Runtime.Path, origin(p.Runtime)},
				{"control socket", p.Socket(), ""},
			}
			if c, err := a.loadConfig(p); err == nil {
				rows = append(rows, []string{"workspace dir", c.WorkspaceDir, "config"})
				briefing := c.BriefingPath
				if briefing == "" {
					briefing = "(none)"
				}
				rows = append(rows, []string{"user briefing", briefing, "config"})
			}
			if a.out.JSON() {
				out := pathsJSON{Paths: []pathJSON{}, Warnings: append(p.Warnings, a.mismatchWarnings(p)...)}
				for _, r := range rows {
					out.Paths = append(out.Paths, pathJSON{What: r[0], Path: r[1], Source: r[2]})
				}
				return printJSON(cmd.OutOrStdout(), out)
			}
			if err := textfmt.Table(cmd.OutOrStdout(), "", rows); err != nil {
				return err
			}
			return a.printMismatches(cmd.OutOrStdout(), p)
		},
	}
}

// printMismatches warns when the installed service resolves a location
// differently from this shell: the 1.4 mismatch warning.
func (a *app) printMismatches(out io.Writer, p *paths.Paths) error {
	w := &errWriter{w: out}
	for _, warn := range append(p.Warnings, a.mismatchWarnings(p)...) {
		w.printf("warning: %s\n", warn)
	}
	return w.err
}

func origin(d paths.Dir) string {
	switch d.Source {
	case paths.FromEnv:
		return "$" + d.Var
	case paths.FromFallback:
		return "fallback ($" + d.Var + " unset)"
	default:
		return "default ($" + d.Var + " unset)"
	}
}

// pathsJSON is `paths -o json`.
type pathsJSON struct {
	Paths    []pathJSON `json:"paths"`
	Warnings []string   `json:"warnings,omitempty"`
}

type pathJSON struct {
	What   string `json:"what"`
	Path   string `json:"path"`
	Source string `json:"source,omitempty"`
}
