package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/uptrace/bun"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
)

// How a ticket's branch came to be recorded as its.
type How string

const (
	// HowCut is a branch slop-bot cut for the ticket.
	HowCut How = "cut"
	// HowWorktree is a branch one of the ticket's worktrees was seen on.
	HowWorktree How = "worktree"
	// HowUpgrade is one its worktrees were on when this host moved to store
	// ids (migration 00039).
	HowUpgrade How = "upgrade"
)

// TicketBranch is a branch a ticket has really been on.
type TicketBranch struct {
	Ticket ident.TicketID
	Repo   string
	Branch string
	How    How
}

type ticketBranchRow struct {
	bun.BaseModel `bun:"table:ticket_branches"`

	Ticket string `bun:"ticket_id,pk"`
	Repo   string `bun:"repo,pk"`
	Branch string `bun:"branch,pk"`
	How    string `bun:"how"`
}

type ticketBranchNamesRow struct {
	bun.BaseModel `bun:"table:ticket_branch_names"`

	Ticket   string `bun:"ticket_id,pk"`
	Store    string `bun:"store_id"`
	Upgraded bool   `bun:"upgraded"`
}

// BranchNames is the store id a ticket's new branches are named with.
type BranchNames struct {
	// Store is "" for the names from before store ids.
	Store ident.StoreID
	// Upgraded is set for a ticket this host had worked before it moved to
	// store ids, which keeps its names.
	Upgraded bool
}

// TicketBranches records each ticket's branches, and the store id its new
// ones are named with.
type TicketBranches struct {
	db *sqlitex.DB
}

// Record records branch as ticket's in repo. Recording it again keeps how
// it was first learnt.
func (b *TicketBranches) Record(ctx context.Context, ticket ident.TicketID, repo, branch string, how How) error {
	return b.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		return recordTicketBranch(ctx, tx, ticket, repo, branch, how)
	})
}

func recordTicketBranch(ctx context.Context, q sqlitex.Q, ticket ident.TicketID, repo, branch string, how How) error {
	if branch == "" {
		// A worktree on no branch (detached, mid-rebase) says nothing of
		// which are the ticket's.
		return nil
	}
	row := &ticketBranchRow{Ticket: string(ticket), Repo: repo, Branch: branch, How: string(how)}
	if _, err := q.NewInsert().Model(row).On("CONFLICT DO NOTHING").Exec(ctx); err != nil {
		return fmt.Errorf("state: recording branch %s as ticket %s's in %s: %w", branch, ticket, repo, err)
	}
	return nil
}

// Of is ticket's recorded branches, by repo then branch.
func (b *TicketBranches) Of(ctx context.Context, ticket ident.TicketID) ([]TicketBranch, error) {
	return b.ForTickets(ctx, []ident.TicketID{ticket})
}

// ForTickets is the recorded branches of tickets, by ticket, repo then
// branch.
func (b *TicketBranches) ForTickets(ctx context.Context, tickets []ident.TicketID) ([]TicketBranch, error) {
	out := []TicketBranch{}
	if len(tickets) == 0 {
		return out, nil
	}
	var rows []ticketBranchRow
	err := b.db.Reader().NewSelect().Model(&rows).Where("ticket_id IN (?)", bun.List(tickets)).
		Order("ticket_id", "repo", "branch").Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("state: reading tickets' branches: %w", err)
	}
	for _, r := range rows {
		out = append(out, TicketBranch{Ticket: ident.TicketID(r.Ticket), Repo: r.Repo, Branch: r.Branch, How: How(r.How)})
	}
	return out, nil
}

// CutIn is the branches cut for any ticket in repo, by ticket then branch:
// a branch cut for one ticket is that ticket's, whichever others saw it.
func (b *TicketBranches) CutIn(ctx context.Context, repo string) ([]TicketBranch, error) {
	var rows []ticketBranchRow
	err := b.db.Reader().NewSelect().Model(&rows).Where("repo = ?", repo).Where("how = ?", string(HowCut)).
		Order("ticket_id", "branch").Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("state: reading the branches cut in %s: %w", repo, err)
	}
	out := make([]TicketBranch, 0, len(rows))
	for _, r := range rows {
		out = append(out, TicketBranch{Ticket: ident.TicketID(r.Ticket), Repo: r.Repo, Branch: r.Branch, How: How(r.How)})
	}
	return out, nil
}

// Names is the store id ticket's new branches are named with, and false
// when none is chosen yet.
func (b *TicketBranches) Names(ctx context.Context, ticket ident.TicketID) (*BranchNames, bool, error) {
	var row ticketBranchNamesRow
	err := b.db.Reader().NewSelect().Model(&row).Where("ticket_id = ?", string(ticket)).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("state: reading how ticket %s's branches are named: %w", ticket, err)
	}
	return &BranchNames{Store: ident.StoreID(row.Store), Upgraded: row.Upgraded}, true, nil
}

// ChooseNames records store as what ticket's new branches are named with,
// unless something is already, and returns what is: a ticket's names never
// change once chosen.
func (b *TicketBranches) ChooseNames(ctx context.Context, ticket ident.TicketID, store ident.StoreID) (*BranchNames, error) {
	var out *BranchNames
	err := b.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		row := &ticketBranchNamesRow{Ticket: string(ticket), Store: string(store)}
		if _, err := tx.NewInsert().Model(row).On("CONFLICT DO NOTHING").Exec(ctx); err != nil {
			return err
		}
		var got ticketBranchNamesRow
		if err := tx.NewSelect().Model(&got).Where("ticket_id = ?", string(ticket)).Scan(ctx); err != nil {
			return err
		}
		out = &BranchNames{Store: ident.StoreID(got.Store), Upgraded: got.Upgraded}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("state: choosing how ticket %s's branches are named: %w", ticket, err)
	}
	return out, nil
}
