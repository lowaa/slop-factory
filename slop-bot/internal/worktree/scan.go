package worktree

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/lowaa/slop-factory/ticketing/ident"
)

// Scan lists the ticket worktrees in the workspace: each t<ticket>-<repo>
// directory that is a registered worktree of a repo in the lookup. It is
// how a caller finds the ones it has no record of. Anything else there (a
// directory of the user's, a resume file) is left out, and so is a repo
// git can't be asked about, which is logged.
func (m *Manager) Scan(ctx context.Context) ([]*Worktree, error) {
	entries, err := os.ReadDir(m.workspace)
	if err != nil {
		return nil, fmt.Errorf("worktree: reading the workspace: %w", err)
	}
	ops := map[string]*repoOp{}
	var out []*Worktree
	for _, e := range entries {
		ticket, repo, ok := parseDirName(e.Name())
		if !ok || !e.IsDir() {
			continue
		}
		r, ok := m.repos.Repo(repo)
		if !ok {
			continue
		}
		op, seen := ops[r.Path]
		if !seen {
			if op, err = m.op(ctx, r.Path); err != nil {
				m.logger.Warn("worktree: can't scan a repo's worktrees", "repo", repo, "err", err)
			}
			ops[r.Path] = op
		}
		if op == nil {
			continue
		}
		path := m.path(ticket, repo)
		reg, err := op.registration(ctx, path)
		if err != nil {
			return nil, err
		}
		if reg == nil {
			continue
		}
		out = append(out, &Worktree{Ticket: ticket, Repo: repo, RepoPath: r.Path, Path: path, Branch: reg.branch})
	}
	return out, nil
}

// holderDescription names the worktree holding a branch: its path, plus
// the ticket when the holder is a slop-bot workspace worktree, whose
// directory is t<ticket>-<repo> directly under the workspace. Anything
// else (the main checkout, a hand-made worktree, a rebase admin dir) is
// named by path alone: a ticket is never guessed from a name that merely
// looks like one outside the workspace.
func (m *Manager) holderDescription(path string) string {
	if filepath.Dir(path) == m.workspace {
		if ticket, _, ok := parseDirName(filepath.Base(path)); ok {
			return fmt.Sprintf("%s (ticket %s)", path, ticket)
		}
	}
	return path
}

// parseDirName is DirName backwards. A path-safe ticket id has no '-', so
// the first one ends it.
func parseDirName(name string) (ident.TicketID, string, bool) {
	rest, ok := strings.CutPrefix(name, "t")
	if !ok {
		return "", "", false
	}
	safe, repo, ok := strings.Cut(rest, "-")
	if !ok || validRepo(repo) != nil {
		return "", "", false
	}
	ticket, err := ident.ParsePathSafe(safe)
	if err != nil {
		return "", "", false
	}
	return ticket, repo, true
}

// Existing resolves a ticket checkout for a visitor. Never repair or
// recreate a stale checkout on behalf of someone who doesn't own it.
func (m *Manager) Existing(ctx context.Context, ticket ident.TicketID, name string) (string, error) {
	if err := validTicket(ticket); err != nil {
		return "", err
	}
	repo, err := m.repoPath(ctx, name)
	if err != nil {
		return "", err
	}
	op, err := m.op(ctx, repo)
	if err != nil {
		return "", err
	}
	path := m.path(ticket, name)
	reg, err := op.registration(ctx, path)
	if err != nil {
		return "", err
	}
	if reg == nil {
		return "", ErrNotOurs
	}
	return path, op.checkWorktree(ctx, path)
}
