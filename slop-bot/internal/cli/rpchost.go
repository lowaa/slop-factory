package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness/rpchost"
)

// rpcHostCmd is the wrapper a programmatic harness runs under in its tmux
// session (rpchost.Wrap): the daemon starts it, never a person.
func (a *app) rpcHostCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "rpc-host <dir>",
		Short:  "Run a harness in a session that outlives the daemon (not for direct use)",
		Hidden: true,
		Args:   cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if code := rpchost.Wrap(args[0], cmd.ErrOrStderr(), &rpchost.WrapOptions{}); code != 0 {
				return withExit(code, fmt.Errorf("the harness exited with status %d", code))
			}
			return nil
		},
	}
}
