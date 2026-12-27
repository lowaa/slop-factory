// Command slop-voice-test is slop-voice with a scripted engine beside its
// models and a page to try it from, for the browser tests and for a phone.
// It says replies as they are written, so it is never installed. After its
// flags it takes one of slop-voice's commands, in place of serve.
package main

import (
	"context"
	"flag"
	"maps"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/lowaa/slop-factory/slop-voice/internal/cli"
	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/voiceapi"
	"github.com/lowaa/slop-factory/slop-voice/internal/voicetest"
)

func main() { os.Exit(run(context.Background(), os.Args[1:])) }

func run(ctx context.Context, args []string) int {
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	limits := voiceapi.DefaultLimits()
	flags := flag.NewFlagSet("slop-voice-test", flag.ContinueOnError)
	file := flags.String("config", "", "the configuration file")
	sys := flags.String("sys", "", "where to look for graphics cards, in place of /sys")
	page := flags.String("page", "", "the built page's directory")
	var script voicetest.Script
	flags.Func("heard", "what the next utterance is heard as (repeat for the ones after it)", func(line string) error {
		script.Heard = append(script.Heard, line)
		return nil
	})
	flags.Func("answers", "what the scripted summariser says next (repeat for more, after which it fails)", func(line string) error {
		script.Answers = append(script.Answers, line)
		return nil
	})
	flags.DurationVar(&limits.Renew, "renew", limits.Renew, "when a page is told to open its next stream")
	flags.DurationVar(&limits.Stream, "stream", limits.Stream, "how long a stream may last")
	flags.DurationVar(&limits.Heartbeat, "heartbeat", limits.Heartbeat, "how often each side says something")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	home, _ := os.UserHomeDir() // without one there are no engines, and tones will do
	registry := cli.Registry(config.EnginesDir(os.LookupEnv, home))
	maps.Copy(registry, voicetest.Scripted(&script))
	c := cli.New(&cli.Options{
		Registry: registry, Prepare: voicetest.AsWritten{}, Limits: limits,
		Sys: *sys, Pages: http.FileServer(http.Dir(*page)),
	})
	command := flags.Args()
	if len(command) == 0 {
		command = []string{"serve"}
	}
	c.SetArgs(append(command, "--config", *file))
	if err := c.ExecuteContext(ctx); err != nil {
		return 1
	}
	return 0
}
