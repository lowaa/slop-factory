package cli

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/spf13/cobra"
)

// outputFlags are the global -o/--output and --json: how a command that
// prints data prints it.
type outputFlags struct {
	format string
	json   bool
}

func (o *outputFlags) register(root *cobra.Command) {
	root.PersistentFlags().StringVarP(&o.format, "output", "o", "text",
		"how to print data: text, or json for a script")
	root.PersistentFlags().BoolVar(&o.json, "json", false, "print data as JSON (the same as -o json)")
}

// check refuses an output the CLI can't print, before the command runs.
func (o *outputFlags) check() error {
	if o.format != "text" && o.format != "json" {
		return withExit(exitUsage, fmt.Errorf("--output: %q isn't text or json", o.format))
	}
	return nil
}

// JSON reports whether data is to be printed as JSON.
func (o *outputFlags) JSON() bool { return o.json || o.format == "json" }

// emit prints v: as indented JSON in JSON mode, else as text writes it.
func (a *app) emit(cmd *cobra.Command, v any, text func(w io.Writer) error) error {
	if a.out.JSON() {
		return printJSON(cmd.OutOrStdout(), v)
	}
	return text(cmd.OutOrStdout())
}

// emitLine prints one value of a stream: a compact JSON line in JSON mode
// (raw, as the daemon sent it, when there is one), else as text writes it.
func (a *app) emitLine(cmd *cobra.Command, v any, raw []byte, text func(w io.Writer) error) error {
	if !a.out.JSON() {
		return text(cmd.OutOrStdout())
	}
	if raw == nil {
		var err error
		if raw, err = json.Marshal(v); err != nil {
			return err
		}
	}
	_, err := fmt.Fprintf(cmd.OutOrStdout(), "%s\n", raw)
	return err
}

func printJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
