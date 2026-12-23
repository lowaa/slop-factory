// Command slop-tickets is the ticket server that several slop-bots work
// from, and the commands that look after it on its own host.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/lowaa/slop-factory/slop-tickets/internal/cli"
)

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	c := cli.New(nil)
	c.SetArgs(args)
	if err := c.ExecuteContext(ctx); err != nil {
		return 1
	}
	return 0
}
