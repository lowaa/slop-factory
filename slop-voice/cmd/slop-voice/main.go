// Command slop-voice turns speech into text and text into speech for
// Slop-bot's Console.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/lowaa/slop-factory/slop-voice/internal/cli"
)

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	c := cli.New(&cli.Options{})
	c.SetArgs(args)
	if err := c.ExecuteContext(ctx); err != nil {
		return 1
	}
	return 0
}
