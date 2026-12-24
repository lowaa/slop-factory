package cli

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/spf13/cobra"

	sbharness "github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/registry"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/gitx"
	"github.com/lowaa/slop-factory/slop-bot/internal/mergeguard"

	// The harnesses whose tool names a hook reads, in registry.Builtin.
	_ "github.com/lowaa/slop-factory/harness/builtin"
)

// hookAskTimeout bounds the hook's question to the daemon, which answers
// from memory and state.db, but for a merge of a pull request not linked yet
// asks the forge, within mergeguard.DefaultProveTimeout. Past it the hook
// decides alone rather than holding the agent's tool call.
const hookAskTimeout = 10 * time.Second

// hookCmd is what harnesses run from their hooks. It isn't an agent verb:
// the harness runs it, so it stays out of the briefing's CLI reference.
func (a *app) hookCmd() *cobra.Command {
	c := &cobra.Command{Use: "hook", Short: "Run from a harness's hooks (not for direct use)", Hidden: true}
	var harnessName string
	preTool := &cobra.Command{
		Use:   "pre-tool",
		Short: "The merge guard: a PreToolUse hook that refuses unauthorised merges",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			stdin := a.deps.Stdin
			if stdin == nil {
				stdin = strings.NewReader("")
			}
			cl := offlineClassifier()
			return mergeguard.RunHook(cmd.Context(), &mergeguard.HookOptions{
				Ask: func(ctx context.Context, call *api.PreTool) (*api.PreToolVerdict, error) {
					c, err := a.client()
					if err != nil {
						return nil, err
					}
					ctx, cancel := context.WithTimeout(ctx, hookAskTimeout)
					defer cancel()
					return control.Call(ctx, c, api.PreToolRoute, call)
				},
				Classifier: cl,
				Call:       hookCall(harnessName),
				Stdin:      stdin, Stdout: cmd.OutOrStdout(), Stderr: cmd.ErrOrStderr(),
			})
		},
	}
	preTool.Flags().StringVar(&harnessName, "harness", "", "the harness whose hook this is, whose tool names it reads")
	c.AddCommand(preTool, a.hookTUICmd())
	return c
}

// hookCall reads a hook's tool call by the named harness's tool names. A
// hook that names none, or one this build doesn't know (installed by
// another slop-bot), is read by every harness's.
func hookCall(name string) func(tool, command, cwd string) *sbharness.Call {
	if d, ok := registry.Builtin.Lookup(name); ok {
		return d.Call
	}
	return registry.Builtin.AnyCall
}

// offlineClassifier is the merge guard's classifier for a hook to decide
// with when the daemon can't be asked.
func offlineClassifier() *mergeguard.Classifier {
	git, err := gitx.New(&gitx.Options{Bin: "git", Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		// No git: the push checks lose the current branch, the rest still
		// works.
		return mergeguard.NewClassifier(nil)
	}
	return mergeguard.NewClassifier(git)
}
