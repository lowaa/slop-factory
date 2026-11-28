package daemon

import (
	"context"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/ident"
	"github.com/lowaa/slop-factory/slop-bot/internal/worktree"
)

type worktreeKeeper interface {
	ListWorktrees(ctx context.Context) ([]*agents.WorktreeEntry, error)
	CleanWorktrees(ctx context.Context, ticket ident.TicketID, force bool) ([]*worktree.CleanupResult, error)
}

// worktreeRoutes lists the worktrees slop-bot recorded, and cleans up a
// ticket's on the user's say-so: the way out of one Cleanup kept.
type worktreeRoutes struct{ worktrees worktreeKeeper }

func (wr *worktreeRoutes) register(s *control.Server) {
	control.Handle(s, api.WorktreesRoute, wr.list)
	control.Handle(s, api.CleanWorktreesRoute, wr.clean)
}

func (wr *worktreeRoutes) list(r *control.Request, _ *api.None) (*[]api.Worktree, error) {
	entries, err := wr.worktrees.ListWorktrees(r.Context())
	if err != nil {
		return nil, err
	}
	out := make([]api.Worktree, 0, len(entries))
	for _, e := range entries {
		out = append(out, apiWorktree(e))
	}
	return &out, nil
}

func (wr *worktreeRoutes) clean(r *control.Request, in *api.CleanWorktrees) (*[]api.CleanedWorktree, error) {
	results, err := wr.worktrees.CleanWorktrees(r.Context(), ident.TicketID(r.PathValue("ticket")), in.Force)
	if err != nil {
		return nil, err
	}
	out := make([]api.CleanedWorktree, 0, len(results))
	for _, res := range results {
		out = append(out, apiCleaned(res))
	}
	return &out, nil
}
