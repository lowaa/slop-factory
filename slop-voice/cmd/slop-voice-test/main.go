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

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	limits := voiceapi.DefaultLimits()
	flags := flag.NewFlagSet("slop-voice-test", flag.ContinueOnError)
	config := flags.String("config", "", "the configuration file")
	page := flags.String("page", "", "the built page's directory")
	flags.DurationVar(&limits.Renew, "renew", limits.Renew, "when a page is told to open its next stream")
	flags.DurationVar(&limits.Stream, "stream", limits.Stream, "how long a stream may last")
	flags.DurationVar(&limits.Heartbeat, "heartbeat", limits.Heartbeat, "how often each side says something")
	if err := flags.Parse(args); err != nil {
		return err
	}
	c := cli.New(&cli.Options{
		Registry: voicetest.Registry(), Prepare: voicetest.AsWritten{}, Limits: limits,
		Pages: http.FileServer(http.Dir(*page)),
	})
	c.SetArgs([]string{"serve", "--config", *config})
	return c.ExecuteContext(ctx)
}
