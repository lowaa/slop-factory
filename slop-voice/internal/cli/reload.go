package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/lowaa/slop-factory/slop-voice/internal/control"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/service"
)

func (a *app) configReload() *cobra.Command {
	var asJSON bool
	c := &cobra.Command{
		Use: "reload", Short: "Apply the configuration to the running service", Args: cobra.NoArgs,
		Long: "Have the running service read its configuration again and load what has changed. What is being said or " +
			"spoken at the time finishes as it began, and whatever comes next uses the new providers. If anything is " +
			"wrong, nothing changes: the service goes on with the configuration and models it has.",
		RunE: func(c *cobra.Command, _ []string) error {
			path := ""
			if c.Flags().Changed("config") {
				var err error
				if path, err = filepath.Abs(a.configPath); err != nil {
					return err
				}
			}
			answer, err := control.Reload(c.Context(), a.socket, path)
			if err != nil {
				return err
			}
			if asJSON {
				err = printJSON(c, answer)
			}
			if answer.Error != "" {
				return errors.Join(err, notReloaded(answer))
			}
			if !asJSON {
				c.Printf("reloaded %s\n", answer.Config)
				for _, k := range answer.Applied {
					c.Println(applied(k))
				}
				for _, key := range answer.NeedsRestart {
					c.Printf("%s: changed, and needs a restart of the service\n", key)
				}
			}
			return err
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "print the outcome as JSON")
	return c
}

func applied(k *service.Applied) string {
	switch {
	case k.Change == service.Off:
		return fmt.Sprintf("%s: off", k.Kind)
	case k.Change == service.Loaded:
		return fmt.Sprintf("%s: now %s", k.Kind, k.Uses)
	case k.Reason != "":
		return fmt.Sprintf("%s: unchanged, %s (not ready: %s)", k.Kind, k.Uses, k.Reason)
	}
	return fmt.Sprintf("%s: unchanged, %s", k.Kind, k.Uses)
}

func notReloaded(answer *control.Answer) error {
	text := "not reloaded, so the service goes on as it was:\n" + answer.Error
	for _, p := range answer.Problems {
		if hint := hint(p); hint != "" {
			text += "\n" + hint
		}
	}
	return errors.New(text + "\nput the configuration right before the service next restarts: it would start with this one")
}

func hint(p *service.Problem) string {
	switch p.Reason {
	case provider.ReasonModelNotInstalled, provider.ReasonModelDamaged:
		return "to install it: slop-voice model install " + p.Model
	case provider.ReasonDeviceUnavailable:
		return "to see the graphics cards: slop-voice model devices"
	default:
		return ""
	}
}

func printJSON(c *cobra.Command, v any) error {
	e := json.NewEncoder(c.OutOrStdout())
	e.SetIndent("", "  ")
	return e.Encode(v)
}
