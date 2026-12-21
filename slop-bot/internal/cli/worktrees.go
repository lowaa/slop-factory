package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/worktree"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

func (a *app) worktreesCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "worktrees",
		Short: "List every ticket's worktrees: whether each is kept, and why",
		Long: "List the worktrees slop-bot made for tickets, as recorded in its state: a live agent's are in " +
			"use; an ended agent's are kept when removing them would lose work (uncommitted or untracked files, " +
			"commits on no remote that haven't landed, an operation in progress, a lock, a worktree inside it), and " +
			"otherwise removable. Commits on no remote have landed when the forge says a PR merged them, or merging " +
			"them would change nothing; those are listed as landed. `slop-bot worktrees clean <ticket>` removes them.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			got, err := call(a, cmd, api.WorktreesRoute, nil)
			if err != nil {
				return err
			}
			wts := *got
			if a.out.JSON() {
				return printJSON(cmd.OutOrStdout(), wts)
			}
			if len(wts) == 0 {
				return a.printOK(cmd, "no worktrees recorded")
			}
			out := &errWriter{w: cmd.OutOrStdout()}
			for i := range wts {
				printWorktree(out, &wts[i])
			}
			return out.err
		},
	}
	c.AddCommand(a.worktreesCleanCmd())
	return c
}

func printWorktree(out *errWriter, w *api.Worktree) {
	out.printf("ticket %s, %s: %s (agent %s, %s)\n", w.Ticket, w.Repo, strings.ReplaceAll(w.Status, "_", " "), w.Agent, w.AgentState)
	out.printf("  %s", w.Path)
	if w.Branch != "" {
		out.printf(" on %s", w.Branch)
	}
	out.printf("\n")
	for _, r := range w.Reasons {
		out.printf("  %s: %s\n", r.Kind, r.Detail)
	}
	printLanded(out, w.Landed)
	if w.Error != "" {
		out.printf("  couldn't check it: %s\n", w.Error)
	}
	switch w.Status {
	case api.WorktreeRemovable:
		out.printf("  remove it: slop-bot worktrees clean %s\n", w.Ticket)
	case api.WorktreeKept, api.WorktreeReleased, api.WorktreeUnchecked:
		out.printf("  once you've looked, %s\n", discardAdvice(w.Ticket, w.Reasons))
	}
	out.printf("\n")
}

// printLanded lists what landed, with the commit each branch is at: once
// the branch is deleted, `git branch <name> <commit>` brings it back.
func printLanded(out *errWriter, landed []api.WorktreeLanding) {
	for _, l := range landed {
		out.printf("  landed: %s; its tip is %s\n", l.Detail, l.Commit)
	}
}

// discardAdvice is how to discard a kept worktree. --force refuses one
// holding another worktree, whose files it would delete with it.
func discardAdvice(ticket string, reasons []api.WorktreeReason) string {
	force := fmt.Sprintf("`slop-bot worktrees clean %s --force` discards it", ticket)
	for _, r := range reasons {
		if r.Kind == "nested" {
			return "deal with the worktree inside it first (" + r.Detail + "); then " + force
		}
	}
	return force
}

func (a *app) worktreesCleanCmd() *cobra.Command {
	var force bool
	c := &cobra.Command{
		Use:   "clean <ticket>",
		Short: "Remove a ticket's worktrees that hold no work; --force discards them whatever they hold",
		Long: "Remove the ticket's recorded worktrees and its local slop-bot/t<ticket>/ branches, keeping any that " +
			"would lose work, as at the ticket's end. With --force, after you confirm, they go whatever they " +
			"hold: uncommitted files, unpushed commits, a lock. Without --force, a worktree released to you by " +
			"attach --no-resume is left alone. A worktree holding another worktree is still refused, and so is " +
			"a ticket whose agent is live.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ticket := args[0]
			out := &errWriter{w: cmd.OutOrStdout()}
			if force {
				if err := a.confirmDiscard(cmd, out, ticket); err != nil {
					return err
				}
			}
			results, err := call(a, cmd, api.CleanWorktreesRoute, &api.CleanWorktrees{Force: force}, control.Params(ticket))
			if err != nil {
				return err
			}
			failed := printCleaned(out, ticket, force, *results)
			if out.err != nil {
				return out.err
			}
			if failed > 0 {
				return fmt.Errorf("%d of ticket %s's worktrees couldn't be cleaned up", failed, ticket)
			}
			return nil
		},
	}
	c.Flags().BoolVar(&force, "force", false, "discard the worktrees and branches whatever they hold, once you confirm")
	return c
}

// printCleaned says what a clean did with each worktree, and returns how
// many it couldn't clean up.
func printCleaned(out *errWriter, ticket string, force bool, results []api.CleanedWorktree) int {
	var failed int
	for _, r := range results {
		switch {
		case r.Error != "":
			failed++
			out.printf("couldn't clean up %s: %s\n", r.Path, r.Error)
			printLanded(out, r.Landed)
			if !force {
				// git can't remove some worktrees that hold nothing at
				// risk (initialised submodules).
				out.printf("  once you've looked, `slop-bot worktrees clean %s --force` discards it\n", ticket)
			}
		case r.Removed:
			out.printf("removed %s\n", r.Path)
			printLanded(out, r.Landed)
		default:
			why := make([]string, 0, len(r.Reasons))
			for _, reason := range r.Reasons {
				why = append(why, reason.Kind+": "+reason.Detail)
			}
			out.printf("kept %s, which holds work: %s. Once you've looked, %s\n",
				r.Path, strings.Join(why, "; "), discardAdvice(ticket, r.Reasons))
			printLanded(out, r.Landed)
		}
	}
	return failed
}

// errNotDiscarded is a forced clean the user didn't confirm.
var errNotDiscarded = errors.New("not confirmed; nothing was discarded")

// confirmDiscard shows what a forced clean of ticket loses and has the user
// confirm it: nothing a remote doesn't have comes back.
func (a *app) confirmDiscard(cmd *cobra.Command, out *errWriter, ticket string) error {
	got, err := call(a, cmd, api.WorktreesRoute, nil)
	if err != nil {
		return err
	}
	wts := *got
	var mine []*api.Worktree
	for i := range wts {
		if wts[i].Ticket == ticket {
			mine = append(mine, &wts[i])
		}
	}
	out.printf("--force discards ticket %s's worktrees, and its %s branches, whatever they hold:\n", ticket, worktree.TicketBranches(ident.TicketID(ticket)))
	for _, w := range mine {
		out.printf("  %s\n", w.Path)
		for _, r := range w.Reasons {
			out.printf("    %s: %s\n", r.Kind, r.Detail)
		}
		if w.Error != "" {
			out.printf("    couldn't check it (%s), so whatever it holds is unknown: its files and any unpushed commits go too\n", w.Error)
		}
	}
	// A start that failed before its agent was recorded leaves a worktree
	// only the ticket's repos name; the daemon finds those.
	out.printf("  and any worktree of the ticket's repos that nothing records\n")
	out.printf("type 'discard' to discard them: ")
	if out.err != nil {
		return out.err
	}
	if !confirmed(cmd.Context(), a.deps.Stdin, "discard") {
		return errNotDiscarded
	}
	return nil
}
