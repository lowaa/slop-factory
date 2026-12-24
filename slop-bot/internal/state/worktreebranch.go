package state

import (
	"context"
	"fmt"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
)

// SetWorktreeBranch records that the branch of agent id's worktree on repo
// changed from old to branch. It works on ended agents too, since a kept
// worktree can still switch branch. If the record is no longer on old and
// isn't already on branch, it is ErrConflict, so a snapshot cannot overwrite
// a branch another writer just recorded. The ticket learns of the branch
// with it (recordWorktreeBranch).
func (a *Agents) SetWorktreeBranch(ctx context.Context, id ident.AgentID, repo, old, branch string) error {
	return a.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		res, err := tx.NewUpdate().Model((*worktreeRow)(nil)).
			Set("branch = ?", branch).
			Where("agent_id = ?", string(id)).Where("repo = ?", repo).
			Where("branch = ?", old).Exec(ctx)
		if err != nil {
			return fmt.Errorf("state: setting branch of worktree %s of agent %s: %w", repo, id, err)
		}
		if n, err := res.RowsAffected(); err != nil {
			return fmt.Errorf("state: setting branch of worktree %s of agent %s: %w", repo, id, err)
		} else if n > 0 {
			return recordWorktreeBranch(ctx, tx, id, repo, branch)
		}
		var cur worktreeRow
		err = tx.NewSelect().Model(&cur).Where("agent_id = ?", string(id)).Where("repo = ?", repo).Scan(ctx)
		if err != nil {
			return notFound(err, "worktree %s of agent %s", repo, id)
		}
		if cur.Branch == branch {
			return nil
		}
		return fmt.Errorf("%w: worktree %s of agent %s is on %q, not %q", ErrConflict, repo, id, cur.Branch, old)
	})
}
