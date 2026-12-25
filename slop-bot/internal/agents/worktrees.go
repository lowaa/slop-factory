package agents

import (
	"context"
	"errors"
	"fmt"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents/keptworktrees"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/worktree"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// WorktreeStatus is where a recorded worktree stands, for `slop-bot
// worktrees`.
type WorktreeStatus = keptworktrees.Status

const (
	WorktreeInUse     = keptworktrees.InUse
	WorktreeKept      = keptworktrees.Kept
	WorktreeReleased  = keptworktrees.Released
	WorktreeRemovable = keptworktrees.Removable
	WorktreeUnchecked = keptworktrees.Unchecked
)

var (
	// ErrWorktreesInUse is a clean refused because the ticket's agent is
	// live, or being started.
	ErrWorktreesInUse = keptworktrees.ErrInUse
	// ErrNoWorktrees is a clean of a ticket with none recorded.
	ErrNoWorktrees = keptworktrees.ErrNoWorktrees
)

// Released is why a plain clean keeps a worktree released to a person.
const Released = keptworktrees.ReleasedReason

// WorktreeEntry is one recorded worktree and where it stands.
type WorktreeEntry = keptworktrees.Entry

// worktreeChecks is how many worktrees are checked at once.
const worktreeChecks = keptworktrees.Checks

// ticketStarts is the Manager's start places, as a clean holds one.
type ticketStarts struct{ m *Manager }

func (s ticketStarts) Claim(ctx context.Context, t ident.TicketID) (context.Context, func(), error) {
	return s.m.claimStart(ctx, t, state.PoolNormal)
}

func (m *Manager) newKeeper(agents *state.Agents) *keptworktrees.Keeper {
	d := &keptworktrees.Deps{
		Tickets: m.opts.Tickets, Worktrees: m.opts.Worktrees, Starts: ticketStarts{m},
		Layout: m.worktreesOf, Config: m.cfg, Logger: m.opts.Logger,
		Report: func(ctx context.Context, t ident.TicketID, r []*worktree.CleanupResult) {
			m.reportCleanup(ctx, "", t, r)
		},
	}
	if agents != nil {
		d.Agents = agents
	}
	return keptworktrees.New(d)
}

// ListWorktrees is every worktree state.db records and where it stands
// (keptworktrees.Keeper.List).
func (m *Manager) ListWorktrees(ctx context.Context) ([]*WorktreeEntry, error) {
	return m.kept.List(ctx)
}

// CleanWorktrees cleans up ticket's worktrees on the user's say-so
// (keptworktrees.Keeper.Clean).
func (m *Manager) CleanWorktrees(ctx context.Context, ticket ident.TicketID, force bool) ([]*worktree.CleanupResult, error) {
	return m.kept.Clean(ctx, ticket, force)
}

// brokenHint is the way out of a broken worktree Create refused, which no
// `ticket set` can fix. A clean finds it from the ticket's repos whether or
// not an agent recorded it.
func brokenHint(ticket ident.TicketID, err error) string {
	if !errors.Is(err, worktree.ErrBroken) {
		return ""
	}
	// ForceCleanup won't delete a checkout whose .git file points elsewhere,
	// unseen: it may not be slop-bot's.
	return fmt.Sprintf(" (once you've looked, `slop-bot worktrees clean %s --force` discards it, "+
		"unless its .git file points nowhere: then remove it by hand)", ticket)
}
