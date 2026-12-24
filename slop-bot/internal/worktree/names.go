package worktree

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// BranchPrefix namespaces every branch slop-bot cuts. A ticket's branches
// are under BranchPrefix + "<store>/t<ticket>/" (TicketBranches): its store's
// id keeps two stores' ticket 3 apart.
const BranchPrefix = "slop-bot/"

// FirstBranch is the leaf name of the branch Create cuts, so a ticket's first
// PR is from slop-bot/<store>/t<ticket>/work.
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

// TicketBranches is the branch prefix holding ticket's branches:
// slop-bot/<store>/t<ticket>/, or, with no store, the names from before
// store ids, slop-bot/t<ticket>/. A store id never starts with 't', so the
// two can't be read as each other. The trailing slash keeps t4's branches
// from matching t42's.
func TicketBranches(store ident.StoreID, ticket ident.TicketID) string {
	if store == "" {
		return BranchPrefix + "t" + ident.PathSafe(ticket) + "/"
	}
	return BranchPrefix + string(store) + "/t" + ident.PathSafe(ticket) + "/"
}

// Names is what slop-bot knows of a ticket's branches (branchnames.Service).
type Names interface {
	// Prefix is the prefix (TicketBranches) ticket's new branches are cut
	// under, chosen now if it isn't yet. It errors when it can't be told,
	// rather than cut a branch another store's ticket may have.
	Prefix(ctx context.Context, ticket ident.TicketID) (string, error)
	// Branches is ticket's branches in repo, as far as this host knows.
	Branches(ctx context.Context, ticket ident.TicketID, repo string) (*Branches, error)
	// Record records branch as one slop-bot cut for ticket in repo.
	Record(ctx context.Context, ticket ident.TicketID, repo, branch string) error
	// RecordSeen records branch, which existed already, as one a worktree
	// of ticket's was put on in repo: seen, not cut for it.
	RecordSeen(ctx context.Context, ticket ident.TicketID, repo, branch string) error
}

// Branches is a ticket's branches in one repo: every one recorded as its,
// and, in this host's clone, every one under Prefix, which this host cut it
// (or its agent did, as told). Prefix is "" while the ticket has none.
type Branches struct {
	Prefix string
	// Named is a Prefix with the store's id in it. One without (the names
	// from before store ids) another store's ticket of the same number
	// shares, so a branch under it on a remote is nothing to go by.
	Named bool
	// Recorded is every branch the ticket is recorded on: cut for it, or
	// one its worktrees were seen on, which may be another ticket's that an
	// agent only visited.
	Recorded []string
	// Cut is those of Recorded cut for the ticket.
	Cut []string
	// Foreign is the branches in the repo cut for other tickets.
	Foreign []string
}

// Has reports whether branch, a short name, is one the ticket is on here:
// under its prefix, or recorded. Seeing isn't owning (Owns).
func (b *Branches) Has(branch string) bool {
	return branch != "" && (b.under(branch) || slices.Contains(b.Recorded, branch))
}

// Owns reports whether branch is the ticket's to push or delete: under its
// prefix, or cut for it and for no other ticket. A branch its worktree was
// only seen on may be another ticket's; one another ticket has as cut stays
// that ticket's whatever this one's record says, so a wrong record can't
// lose another ticket's only copy.
func (b *Branches) Owns(branch string) bool {
	if branch == "" {
		return false
	}
	if b.under(branch) {
		return true
	}
	return slices.Contains(b.Cut, branch) && !slices.Contains(b.Foreign, branch)
}

// Others reports whether branch is another ticket's here: cut for one, or
// named under a ticket's prefix that isn't this one's.
func (b *Branches) Others(branch string) bool {
	if branch == "" || b.Owns(branch) {
		return false
	}
	return slices.Contains(b.Foreign, branch) || ticketPrefixOf(branch) != ""
}

func (b *Branches) under(branch string) bool {
	return b.Prefix != "" && strings.HasPrefix(branch, b.Prefix)
}

// ticketPrefixOf is the ticket prefix (TicketBranches) branch is under, ""
// when it is under none: slop-bot/t<ticket>/... from before store ids, or
// slop-bot/<store>/t<ticket>/..., which no store id starting with t can be
// mistaken for.
func ticketPrefixOf(branch string) string {
	rest, ok := strings.CutPrefix(branch, BranchPrefix)
	if !ok {
		return ""
	}
	segs := strings.Split(rest, "/")
	switch {
	case len(segs) >= 2 && strings.HasPrefix(segs[0], "t") && len(segs[0]) > 1:
		return BranchPrefix + segs[0] + "/"
	case len(segs) >= 3 && strings.HasPrefix(segs[1], "t") && len(segs[1]) > 1:
		return BranchPrefix + segs[0] + "/" + segs[1] + "/"
	}
	return ""
}

// branches is Names.Branches for ticket in repo, less the repo's default
// branch: a worktree an agent has put on main records main, but main is no
// ticket's to push or delete.
func (m *Manager) branches(ctx context.Context, ticket ident.TicketID, repo, repoPath string) (*Branches, error) {
	b, err := m.names.Branches(ctx, ticket, repo)
	if err != nil {
		return nil, fmt.Errorf("worktree: ticket %s's branches in %s: %w", ticket, repo, err)
	}
	ref, ok, err := m.originHEAD(ctx, repoPath)
	if err != nil {
		// Which branch is the default can't be told: only the prefix's
		// branches are surely the ticket's.
		m.logger.Warn("worktree: the default branch can't be told, so only a ticket's prefixed branches are taken as its", "repo", repo, "err", err)
		outside := func(r string) bool { return !b.under(r) }
		b.Recorded = slices.DeleteFunc(b.Recorded, outside)
		b.Cut = slices.DeleteFunc(b.Cut, outside)
		return b, nil
	}
	// main and master as the merge guard takes them, and the default:
	// origin/HEAD's, or with none set the one the repo's checkout is on,
	// which new branches are cut from (base).
	defaults := []string{"main", "master"}
	if def, found := strings.CutPrefix(ref, "refs/remotes/"+remote+"/"); ok && found {
		defaults = append(defaults, def)
	} else if !ok {
		out, err := m.git.Run(ctx, repoPath, "symbolic-ref", "--quiet", "--short", "HEAD")
		if cur := strings.TrimSpace(out); err == nil && cur != "" {
			defaults = append(defaults, cur)
		}
	}
	isDefault := func(r string) bool { return slices.Contains(defaults, r) }
	b.Recorded = slices.DeleteFunc(b.Recorded, isDefault)
	b.Cut = slices.DeleteFunc(b.Cut, isDefault)
	return b, nil
}
