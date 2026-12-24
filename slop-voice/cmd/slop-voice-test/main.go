// Command slop-voice-test is slop-voice with a scripted engine for its
// models and a page to try it from, for the browser tests and for a phone.
// It says replies as they are written, so it is never installed.
package main

import (
	"context"
	"flag"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/lowaa/slop-factory/slop-voice/internal/cli"
	"github.com/lowaa/slop-factory/slop-voice/internal/voiceapi"
	"github.com/lowaa/slop-factory/slop-voice/internal/voicetest"
)

func main() { os.Exit(run(context.Background(), os.Args[1:])) }

func run(ctx context.Context, args []string) int {
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	limits := voiceapi.DefaultLimits()
	flags := flag.NewFlagSet("slop-voice-test", flag.ContinueOnError)
	config := flags.String("config", "", "the configuration file")
	page := flags.String("page", "", "the built page's directory")
	var script []string
	flags.Func("heard", "what the next utterance is heard as (repeat for the ones after it)", func(line string) error {
		script = append(script, line)
		return nil
	})
	flags.DurationVar(&limits.Renew, "renew", limits.Renew, "when a page is told to open its next stream")
	flags.DurationVar(&limits.Stream, "stream", limits.Stream, "how long a stream may last")
	flags.DurationVar(&limits.Heartbeat, "heartbeat", limits.Heartbeat, "how often each side says something")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	c := cli.New(&cli.Options{
		Registry: voicetest.Registry(script...), Prepare: voicetest.AsWritten{}, Limits: limits,
		Pages: http.FileServer(http.Dir(*page)),
	})
	c.SetArgs([]string{"serve", "--config", *config})
	if err := c.ExecuteContext(ctx); err != nil {
		return 1
	}
	return 0
}
