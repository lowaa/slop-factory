package cli

import (
	"errors"
	"fmt"
	"io"
	"log/slog"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/spf13/cobra"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/speakable"
	"github.com/lowaa/slop-factory/slop-voice/internal/summary"
)

// maxReply is the longest reply that is read.
const maxReply = 1 << 20

func (a *app) summarise() *cobra.Command {
	var o summary.Options
	var progress bool
	c := &cobra.Command{
		Use: "summarise", Short: "Show what would be said of a reply given on standard input", Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			kind := summary.Reply
			if progress {
				kind = summary.Progress
			}
			return a.summariseReply(c, kind, &o)
		},
	}
	f := c.Flags()
	f.StringVar((*string)(&o.Preset), "preset", string(summary.Concise), "concise, coach, pair_programmer or status_only")
	f.StringVar((*string)(&o.Verbosity), "verbosity", string(summary.Normal), "brief, normal or detailed")
	f.StringVar((*string)(&o.Tone), "tone", string(summary.Neutral), "neutral, friendly or formal")
	f.StringVar((*string)(&o.Code), "code", string(summary.Cue), "cue, or described for a sentence on what code does")
	f.BoolVar(&o.MoreDetail, "more-detail", false, "say more, as when asked to")
	f.BoolVar(&progress, "progress", false, "the text is a message sent while working, not a finished reply")
	return c
}

func (a *app) summariseReply(c *cobra.Command, kind summary.Kind, o *summary.Options) (err error) {
	cfg, err := a.load()
	if err != nil {
		return err
	}
	// The other kinds aren't needed, and could take long to load.
	cfg.Selected, cfg.Offered = config.Selected{Summary: cfg.SelectedName(config.Summary)}, config.Offered{}
	raw, err := io.ReadAll(io.LimitReader(c.InOrStdin(), maxReply+1))
	if err != nil {
		return err
	}
	if len(raw) > maxReply {
		return errors.New("the reply is longer than 1 MiB")
	}
	logger := slog.New(slog.NewTextHandler(c.ErrOrStderr(), &slog.HandlerOptions{Level: cfg.Level()}))
	defer silenceLibraries(logger)()
	set, err := (&provider.Builder{Registry: a.registry, Models: a.store, Cards: a.cards}).Build(c.Context(), cfg, nil)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, set.Close()) }()
	speaker := summary.New(&provider.Caller{Logger: logger, Clock: clock.Real{}})
	src := &summary.Source{Kind: kind, Text: content.NewText(string(raw)), Options: o}
	if p := cfg.SelectedProfile(config.Summary); p != nil {
		src.Consents = []string{p.Consent()} // whoever runs this has the config at hand
	}
	said, err := speaker.Prepare(c.Context(), set, src)
	if err != nil {
		return err
	}
	c.PrintErrf("class: %s\n", said.Class)
	if said.Fallback != "" {
		c.PrintErrf("no summary: %s\n", said.Fallback)
	}
	if said.Class == speakable.None {
		c.PrintErrln("nothing to say")
		return nil
	}
	_, err = fmt.Fprintln(c.OutOrStdout(), said.Text.Reveal())
	return err
}
