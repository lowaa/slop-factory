// Package keptworktrees lists the worktrees state.db records, says where
// each stands, and cleans a ticket's up on the user's say-so, and at start
// those on disk that nothing records.
package keptworktrees

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sync"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/worktree"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Status is where a recorded worktree stands, for `slop-bot worktrees`.
// The values are the API's.
type Status string

const (
	InUse     Status = "in_use"
	Kept      Status = "kept"
	Released  Status = "released"
	Removable Status = "removable"
	Unchecked Status = "unchecked"
)

var (
	// ErrInUse is a clean refused because the ticket's agent is live, or
	// being started: its worktrees are its to work in.
	ErrInUse = errors.New("agents: the ticket's worktrees are in use")
	// ErrNoWorktrees is a clean of a ticket with none recorded.
	ErrNoWorktrees = errors.New("agents: no worktrees recorded")
)

// ReleasedReason is why a plain clean keeps a worktree released to a
// person (`attach --no-resume`): it is theirs, and their TUI may be working
// in it.
const ReleasedReason worktree.ReasonKind = "released"

// Checks is how many worktrees List checks at once: a check may wait on a
// forge, so one at a time a long list would take minutes.
const Checks = 8

// Entry is one recorded worktree and where it stands.
type Entry struct {
	// Agent is the newest agent recording it.
	Agent    *state.Agent
	Worktree state.Worktree
	Status   Status
	// Reasons it would be kept; for an ended agent's only.
	Reasons []worktree.Reason
	// Landed is the work in it that isn't one of them: on no remote, but
	// landed; for an ended agent's only.
	Landed []worktree.Landing
	// Err is a check that couldn't be made (Unchecked).
	Err error
}

// Agents is the agents' records: state.Agents.
type Agents interface {
	WithWorktrees(ctx context.Context) ([]*state.Agent, error)
	LiveForTicket(ctx context.Context, t ident.TicketID) (*state.Agent, error)
	ReleasedForTicket(ctx context.Context, t ident.TicketID) (bool, error)
	RemoveWorktree(ctx context.Context, id ident.AgentID, repo string) error
}

// Tickets reads a ticket, for the repos a clean looks for on disk.
type Tickets interface {
	Get(ctx context.Context, id ident.TicketID) (*tickets.Ticket, error)
}

// Worktrees checks and removes worktrees on disk.
type Worktrees interface {
	Check(ctx context.Context, ticket ident.TicketID, wt *worktree.Worktree) (*worktree.Findings, error)
	Cleanup(ctx context.Context, ticket ident.TicketID, wts []*worktree.Worktree) []*worktree.CleanupResult
	ForceCleanup(ctx context.Context, ticket ident.TicketID, wt *worktree.Worktree) error
	Scan(ctx context.Context) ([]*worktree.Worktree, error)
}

// Starts holds a ticket's start place, so no agent starts into a worktree
// being removed. Claim waits for a start already in flight; done gives the
// place back.
type Starts interface {
	Claim(ctx context.Context, t ident.TicketID) (claimed context.Context, done func(), err error)
}

// Deps is what a Keeper works through.
type Deps struct {
	Agents    Agents
	Tickets   Tickets
	Worktrees Worktrees
	Starts    Starts
	// Layout is the worktrees an agent's record names, as on disk.
	Layout func(*state.Agent) []*worktree.Worktree
	// Config is the configuration in force, read at each use.
	Config func() *config.Config
	// Report tells the user what a cleanup of ticket's worktrees kept or
	// couldn't remove.
	Report func(ctx context.Context, ticket ident.TicketID, results []*worktree.CleanupResult)
	Logger *slog.Logger
}

// Keeper lists and cleans the recorded worktrees. It keeps no state of its
// own: state.db and the disk are the record.
type Keeper struct{ d *Deps }

// New is a Keeper over d.
func New(d *Deps) *Keeper { return &Keeper{d: d} }

// List is every worktree state.db records, oldest agent first. A live
// agent's isn't checked: it is in use, and cleaned up when the ticket ends.
// An ended agent's is checked as Cleanup would check it.
func (k *Keeper) List(ctx context.Context) ([]*Entry, error) {
	held, err := k.recorded(ctx, "")
	if err != nil {
		return nil, err
	}
	out := make([]*Entry, 0, len(held))
	var wg sync.WaitGroup
	defer wg.Wait()
	slots := make(chan struct{}, Checks)
	for _, h := range held {
		e := &Entry{Agent: h.agent, Worktree: h.recorded, Status: InUse}
		if h.agent.EndedAt != nil {
			slots <- struct{}{}
			wg.Go(func() {
				defer func() { <-slots }()
				k.check(ctx, e, h.wt)
			})
		}
		out = append(out, e)
	}
	return out, nil
}

func (k *Keeper) check(ctx context.Context, e *Entry, wt *worktree.Worktree) {
	found, err := k.d.Worktrees.Check(ctx, e.Agent.Ticket, wt)
	if err != nil {
		e.Err = err
	} else {
		e.Reasons, e.Landed = found.Reasons, found.Landed
	}
	released := false
	if e.Agent.State == state.StateReleased {
		var err error
		if released, err = k.d.Agents.ReleasedForTicket(ctx, e.Agent.Ticket); err != nil {
			e.Err = errors.Join(e.Err, err)
		}
	}
	switch {
	case e.Err != nil:
		e.Status = Unchecked
	case released:
		e.Status = Released
	case len(e.Reasons) > 0:
		e.Status = Kept
	default:
		e.Status = Removable
	}
}

// Clean cleans up ticket's worktrees on the user's say-so, as Cleanup does
// at the ticket's end, or with force, ForceCleanup: whatever they hold. A
// plain clean leaves a worktree released to a person alone. Besides what
// state.db records, it takes any worktree of the ticket's repos on disk: a
// first start that failed leaves one nothing records.
//
// It holds the ticket's start place, so no agent starts into a worktree
// being removed, waiting for one already starting, and refuses while the
// ticket's agent is live. That counts as a start against the pools for the
// few seconds git takes; a clean is rare enough not to need a place of its
// own. The removal and forgetting run detached from every context (gitx
// bounds each command): cut short, they would leave a worktree removed but
// still recorded.
func (k *Keeper) Clean(ctx context.Context, ticket ident.TicketID, force bool) ([]*worktree.CleanupResult, error) {
	// A start in flight is waited for (bounded by the caller's ctx): it
	// either leaves a live agent, refused below, or settles and frees them.
	claimed, done, err := k.d.Starts.Claim(ctx, ticket)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInUse, err)
	}
	defer done()
	ctx = context.WithoutCancel(claimed)
	switch a, err := k.d.Agents.LiveForTicket(ctx, ticket); {
	case err == nil:
		return nil, fmt.Errorf("%w: ticket %s's agent %s is live; its worktrees are cleaned up when the ticket ends",
			ErrInUse, ticket, a.ID)
	case !errors.Is(err, state.ErrNotFound):
		return nil, err
	}
	held, err := k.recorded(ctx, ticket)
	if err != nil {
		return nil, err
	}
	if held, err = k.withUnrecorded(ctx, ticket, held); err != nil {
		return nil, err
	}
	if len(held) == 0 {
		return nil, fmt.Errorf("%w for ticket %s", ErrNoWorktrees, ticket)
	}
	results := make([]*worktree.CleanupResult, 0, len(held))
	for _, h := range held {
		res := k.cleanOne(ctx, ticket, h, force)
		if res.Removed {
			k.forget(ctx, h, res.Worktree.Repo)
		}
		results = append(results, res)
	}
	return results, nil
}

func (k *Keeper) cleanOne(ctx context.Context, ticket ident.TicketID, h *held, force bool) *worktree.CleanupResult {
	switch released, err := k.releasedTo(ctx, h); {
	case force:
		err := k.d.Worktrees.ForceCleanup(ctx, ticket, h.wt)
		return &worktree.CleanupResult{Worktree: h.wt, Removed: err == nil, Err: err}
	case err != nil:
		return &worktree.CleanupResult{Worktree: h.wt, Err: err}
	case released:
		return &worktree.CleanupResult{Worktree: h.wt, Reasons: []worktree.Reason{{Kind: ReleasedReason,
			Detail: "attach --no-resume released it to you, so a plain clean leaves it alone"}}}
	}
	return k.d.Worktrees.Cleanup(ctx, ticket, []*worktree.Worktree{h.wt})[0]
}

// releasedTo reports whether h was released to a person.
func (k *Keeper) releasedTo(ctx context.Context, h *held) (bool, error) {
	if h.agent == nil || h.agent.State != state.StateReleased {
		return false, nil
	}
	return k.d.Agents.ReleasedForTicket(ctx, h.agent.Ticket)
}

// forget drops a removed worktree from every agent recording it.
func (k *Keeper) forget(ctx context.Context, h *held, repo string) {
	for _, id := range h.holders {
		if err := k.d.Agents.RemoveWorktree(ctx, id, repo); err != nil {
			k.d.Logger.Warn("agents: forgetting a cleaned worktree", "agent", id, "repo", repo, "err", err)
		}
	}
}

// withUnrecorded adds to held the worktrees of ticket's repos that are on
// disk but not recorded: a start that failed before its agent was recorded
// tells the user to clean what it couldn't remove.
func (k *Keeper) withUnrecorded(ctx context.Context, ticket ident.TicketID, hs []*held) ([]*held, error) {
	t, err := k.d.Tickets.Get(ctx, ticket)
	if err != nil {
		if errors.Is(err, tickets.ErrNotFound) {
			return hs, nil
		}
		return nil, err
	}
	have := map[string]bool{}
	for _, h := range hs {
		have[h.wt.Repo] = true
	}
	cfg := k.d.Config()
	for _, repo := range t.Repos {
		r, ok := cfg.Repo(repo)
		if !ok || have[repo] {
			continue
		}
		path := filepath.Join(cfg.WorkspaceDir, worktree.DirName(ticket, repo))
		if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return nil, err
		}
		hs = append(hs, &held{wt: &worktree.Worktree{Ticket: ticket, Repo: repo, Path: path, RepoPath: r.Path}})
	}
	return hs, nil
}

// SweepUnrecorded cleans up, safely, each ticket worktree on disk that no
// agent's record names. git makes a worktree before its agent's row is
// written, and a sync records one after, so a crash or a failed write in
// between leaves one nobody would clean up. No agent was told of it, so
// none works in it; one that holds work is kept, and the user told, as at
// any cleanup. The caller runs it at start, before any agent can be making
// one.
func (k *Keeper) SweepUnrecorded(ctx context.Context) {
	found, err := k.d.Worktrees.Scan(ctx)
	if err != nil {
		k.d.Logger.Warn("agents: listing the workspace's worktrees", "err", err)
		return
	}
	hs, err := k.recorded(ctx, "")
	if err != nil {
		k.d.Logger.Warn("agents: reading the recorded worktrees", "err", err)
		return
	}
	recorded := make(map[string]bool, len(hs))
	for _, h := range hs {
		recorded[h.wt.Path] = true
	}
	for _, wt := range found {
		if recorded[wt.Path] {
			continue
		}
		k.d.Logger.Info("agents: cleaning up a worktree nothing records", "ticket", wt.Ticket, "path", wt.Path)
		k.d.Report(ctx, wt.Ticket, k.d.Worktrees.Cleanup(ctx, wt.Ticket, []*worktree.Worktree{wt}))
	}
}

// held is one worktree path and every agent recording it.
type held struct {
	// agent is the newest of them; nil for a worktree nothing records.
	agent    *state.Agent
	recorded state.Worktree
	wt       *worktree.Worktree
	holders  []ident.AgentID
}

// recorded are the worktrees state.db records, for ticket or, when it's "",
// every ticket. A worktree an ended agent kept, then the ticket's next agent
// reused, is recorded by both: it is one worktree, under the newer agent.
func (k *Keeper) recorded(ctx context.Context, ticket ident.TicketID) ([]*held, error) {
	all, err := k.d.Agents.WithWorktrees(ctx)
	if err != nil {
		return nil, err
	}
	var out []*held
	byPath := map[string]*held{}
	for _, a := range all {
		if ticket != "" && a.Ticket != ticket {
			continue
		}
		for i, wt := range k.d.Layout(a) {
			h, seen := byPath[wt.Path]
			if !seen {
				h = &held{}
				byPath[wt.Path] = h
				out = append(out, h)
			}
			// Oldest first, so the last seen is the newest.
			h.agent, h.recorded, h.wt = a, a.Worktrees[i], wt
			h.holders = append(h.holders, a.ID)
		}
	}
	return out, nil
}
