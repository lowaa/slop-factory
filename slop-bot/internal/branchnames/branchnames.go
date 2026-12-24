// Package branchnames says what a ticket's branches are called and which it
// has: its new ones are named with its store's id, so two stores' ticket 3
// never share one, and the ones it has are those recorded in state.db, never
// a guess from a name.
package branchnames

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/worktree"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Store is where a ticket's branches are recorded (state.TicketBranches).
type Store interface {
	Record(ctx context.Context, ticket ident.TicketID, repo, branch string, how state.How) error
	Of(ctx context.Context, ticket ident.TicketID) ([]state.TicketBranch, error)
	CutIn(ctx context.Context, repo string) ([]state.TicketBranch, error)
	Names(ctx context.Context, ticket ident.TicketID) (*state.BranchNames, bool, error)
	ChooseNames(ctx context.Context, ticket ident.TicketID, store ident.StoreID) (*state.BranchNames, error)
}

// Options are a Service's inputs.
type Options struct {
	Store Store
	// Stores says which store a ticket is in; nil names every ticket's
	// branches as before store ids.
	Stores tickets.Stores
	Logger *slog.Logger
}

// Service implements worktree.Names.
type Service struct{ o *Options }

var _ worktree.Names = (*Service)(nil)

// New makes a Service.
func New(o *Options) *Service { return &Service{o: o} }

// Prefix implements worktree.Names. A ticket's names are chosen the first
// time it needs a branch, and kept: a ticket this host worked before store
// ids keeps the old names (migration 00039), and so does one whose ticket
// server is too old to say its store, rather than make one up that the
// other hosts it is handed to wouldn't know.
func (s *Service) Prefix(ctx context.Context, ticket ident.TicketID) (string, error) {
	names, ok, err := s.o.Store.Names(ctx, ticket)
	if err != nil {
		return "", err
	}
	if !ok {
		var store ident.StoreID
		if s.o.Stores != nil {
			if store, err = s.o.Stores.StoreOf(ctx, ticket); err != nil {
				return "", fmt.Errorf("which store ticket %s is in: %w", ticket, err)
			}
		}
		if store != "" {
			if err := ident.CheckStoreID(store); err != nil {
				return "", err
			}
		} else {
			s.o.Logger.Warn("branchnames: the ticket system has no store id, so the ticket's branches are named as before store ids; upgrade the ticket server",
				"ticket", ticket)
		}
		if names, err = s.o.Store.ChooseNames(ctx, ticket, store); err != nil {
			return "", err
		}
	}
	return worktree.TicketBranches(names.Store, ticket), nil
}

// Branches implements worktree.Names. It never chooses a ticket's names:
// Prefix is "" until something has.
func (s *Service) Branches(ctx context.Context, ticket ident.TicketID, repo string) (*worktree.Branches, error) {
	names, ok, err := s.o.Store.Names(ctx, ticket)
	if err != nil {
		return nil, err
	}
	recorded, err := s.o.Store.Of(ctx, ticket)
	if err != nil {
		return nil, err
	}
	out := &worktree.Branches{}
	if ok {
		out.Prefix, out.Named = worktree.TicketBranches(names.Store, ticket), names.Store != ""
	}
	for _, b := range recorded {
		if b.Repo != repo {
			continue
		}
		out.Recorded = append(out.Recorded, b.Branch)
		if b.How == state.HowCut {
			out.Cut = append(out.Cut, b.Branch)
		}
	}
	cut, err := s.o.Store.CutIn(ctx, repo)
	if err != nil {
		return nil, err
	}
	for _, b := range cut {
		if b.Ticket != ticket {
			out.Foreign = append(out.Foreign, b.Branch)
		}
	}
	return out, nil
}

// Record implements worktree.Names: a branch slop-bot cut for ticket.
func (s *Service) Record(ctx context.Context, ticket ident.TicketID, repo, branch string) error {
	return s.o.Store.Record(ctx, ticket, repo, branch, state.HowCut)
}

// RecordSeen implements worktree.Names: an existing branch a worktree of
// ticket's was put on.
func (s *Service) RecordSeen(ctx context.Context, ticket ident.TicketID, repo, branch string) error {
	return s.o.Store.Record(ctx, ticket, repo, branch, state.HowWorktree)
}
