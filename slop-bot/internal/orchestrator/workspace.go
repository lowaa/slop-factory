package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/agentspec"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/conversation"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/worktree"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

var (
	ErrWorkspace = errors.New("orchestrator: workspace unavailable or outside scope")
	ErrDriver    = errors.New("orchestrator: no programmatic driver available")
)

func (r *Runtime) prepare(ctx context.Context, c *conversation.Conversation) (*launch, error) {
	cfg := r.opts.Current()
	s := c.Settings
	spec := agentspec.Resolve(tickets.AgentSpec{Harness: s.Harness, Model: s.Model, Effort: s.Effort}, cfg)
	if err := agentspec.Validate(spec, cfg); err != nil {
		return nil, err
	}
	if strings.HasPrefix(spec.Model, "-") || strings.HasPrefix(spec.Effort, "-") || len(s.Options) != 0 {
		return nil, conversation.ErrInvalid
	}
	hc := cfg.Harnesses[spec.Harness]
	h := r.opts.Driver(spec.Harness, hc)
	if h == nil || h.Capabilities().OutlivesDaemon {
		return nil, ErrDriver
	}
	dir, err := r.directory(ctx, c, cfg)
	if err != nil {
		return nil, err
	}
	ws := &harness.Workspace{
		Agent: ident.AgentID(fmt.Sprintf("chat-%d", c.ID)), Dir: dir, Model: spec.Model, Effort: spec.Effort,
		Permissive: true, APIKeyOptIn: hc.APIKeyOptIn,
		// Override even a stray token inherited by the daemon. CLI calls
		// without a token have the developer's ordinary authority.
		Env:      map[string]string{api.AgentTokenEnv: ""},
		Briefing: fmt.Sprintf("You are the developer's %s orchestrator (scope %s %s). You are not a ticket worker. Use the developer CLI %q. Do not access worker credentials.", s.Mode, c.Scope, c.Target, r.opts.CLI),
	}
	ws.Briefing += " In replies, link to live records with Markdown [ticket](ticket:ID), [progress](status:ID), [reviews](review:ID) using the ticket number, or [question](question:ID) using the question number. For decision discussions give advice only. Never treat a suggestion as developer approval."
	if s.Mode == conversation.Management {
		ws.Briefing += " Coordinate tickets and workers. Leave implementation and repository changes to workers. This is guidance only, with full developer access and no sandbox."
	}
	return &launch{h: h, ws: ws}, nil
}

func (r *Runtime) directory(ctx context.Context, c *conversation.Conversation, cfg *config.Config) (string, error) {
	dir := c.Settings.Directory
	var ticket *tickets.Ticket
	switch c.Scope {
	case conversation.Repository:
		repo, ok := cfg.Repo(c.Target)
		if !ok {
			return "", ErrWorkspace
		}
		if dir == "" {
			dir = repo.Path
		}
		if dir != repo.Path {
			return "", ErrWorkspace
		}
	case conversation.Ticket:
		t, err := r.opts.Ticket(ctx, ident.TicketID(c.Target))
		if err != nil {
			return "", err
		}
		ticket = t
	}
	if dir == "" {
		dir = cfg.WorkspaceDir
	}
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return "", ErrWorkspace
	}
	if dir == cfg.WorkspaceDir && c.Scope != conversation.Repository {
		// Configured roots may be symlinks. Existing separately rejects
		// a symlink substituted for an individual ticket checkout.
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			return "", ErrWorkspace
		}
		return dir, nil
	}
	return r.checkout(ctx, cfg, ticket, dir)
}

func (r *Runtime) checkout(ctx context.Context, cfg *config.Config, ticket *tickets.Ticket, dir string) (string, error) {
	for _, repo := range cfg.Repos {
		if ticket != nil && !slices.Contains(ticket.Repos, repo.Name) {
			continue
		}
		if dir == repo.Path {
			if err := worktree.CheckRepo(ctx, r.opts.Git, dir); err != nil {
				return "", errors.Join(ErrWorkspace, err)
			}
			return dir, nil
		}
		if ticket != nil && dir == filepath.Join(cfg.WorkspaceDir, worktree.DirName(ticket.ID, repo.Name)) {
			path, err := r.opts.Worktrees.Existing(ctx, ticket.ID, repo.Name)
			if err != nil {
				return "", errors.Join(ErrWorkspace, err)
			}
			return path, nil
		}
	}
	return "", ErrWorkspace
}

// Validate performs the same checks at settings selection and launch.
// A configuration reload or removed checkout can invalidate a saved choice.
func (r *Runtime) Validate(ctx context.Context, c *conversation.Conversation) error {
	_, err := r.prepare(ctx, c)
	return err
}
