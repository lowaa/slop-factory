package worktree

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// BranchPrefix namespaces every branch slop-bot cuts. A ticket's branches are
// all under BranchPrefix + "t<ticket>/", which is how Cleanup finds them
// without state.db having to record each one.
const BranchPrefix = "slop-bot/"

// FirstBranch is the leaf name of the branch Create cuts, so a ticket's first
// PR is from slop-bot/t<ticket>/work.
const FirstBranch = "work"

const maxLeafLen = 100

var leafRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]*$`)

// validTicket: every name below spells the ticket ident.PathSafe, which
// has no '-' (the directory name is t<ticket>-<repo>, and a '-' in the
// ticket would make t1-a-b both ticket "1" repo "a-b" and ticket "1-a"
// repo "b") and is always a safe ref component. Local ids (42) are spelt
// as they are.
func validTicket(t ident.TicketID) error {
	if err := ident.CheckTicketID(t); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidName, err)
	}
	return nil
}

func validRepo(name string) error {
	if err := config.CheckRepoName(name); err != nil {
		return fmt.Errorf("%w: repo name %w", ErrInvalidName, err)
	}
	return nil
}

// validLeaf is a first pass; git check-ref-format has the last word on the
// full branch name.
func validLeaf(name string) error {
	if len(name) > maxLeafLen || !leafRe.MatchString(name) || strings.Contains(name, "..") ||
		strings.Contains(name, "//") || strings.HasSuffix(name, "/") ||
		strings.HasSuffix(name, ".") || strings.HasSuffix(name, ".lock") {
		return fmt.Errorf("%w: branch name %q", ErrInvalidName, name)
	}
	return nil
}

// DirName is the worktree's directory under the workspace: t<ticket>-<repo>.
func DirName(ticket ident.TicketID, repo string) string {
	return "t" + ident.PathSafe(ticket) + "-" + repo
}

// TicketBranches is the branch prefix holding all of ticket's branches:
// slop-bot/t<ticket>/. The trailing slash matters: it keeps t4's branches
// from matching t42's.
func TicketBranches(ticket ident.TicketID) string {
	return BranchPrefix + "t" + ident.PathSafe(ticket) + "/"
}

func ticketBranchPrefix(ticket ident.TicketID) string { return "refs/heads/" + TicketBranches(ticket) }

// BranchName is the branch slop-bot cuts for ticket with leaf name leaf.
func BranchName(ticket ident.TicketID, leaf string) string { return TicketBranches(ticket) + leaf }
