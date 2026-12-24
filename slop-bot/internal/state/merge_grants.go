package state

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/uptrace/bun"

	clock "github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
)

type mergeGrantRow struct {
	bun.BaseModel `bun:"table:merge_grants"`

	Ticket    string `bun:"ticket_id,pk"`
	GrantedBy string `bun:"granted_by"`
	GrantedAt int64  `bun:"granted_at"`
	// PRs is a JSON list of URLs; nil for a grant from before it was kept.
	PRs *string `bun:"prs"`
}

// MergeGrant is the user's go-ahead to merge a ticket.
type MergeGrant struct {
	By Party
	At time.Time
	// PRs are the pull requests it was given for. Named is false for a grant
	// given before they were recorded, which named none.
	PRs   []string
	Named bool
}

func newGrantRow(ticket ident.TicketID, by Party, at time.Time, prs []string) (*mergeGrantRow, error) {
	if prs == nil {
		prs = []string{}
	}
	b, err := json.Marshal(prs)
	if err != nil {
		return nil, err
	}
	named := string(b)
	return &mergeGrantRow{Ticket: string(ticket), GrantedBy: string(by), GrantedAt: ms.Encode(at), PRs: &named}, nil
}

// MergeGrants records which tickets the user has authorised a merge for.
type MergeGrants struct {
	db    *sqlitex.DB
	clock clock.Clock
}

// Grant records the user's go-ahead to merge ticket's pull requests prs;
// granting again re-stamps it, for the PRs named now.
func (g *MergeGrants) Grant(ctx context.Context, ticket ident.TicketID, by Party, prs []string) error {
	row, err := newGrantRow(ticket, by, g.clock.Now(), prs)
	if err == nil {
		err = upsert(ctx, g.db, row, "ticket_id", "granted_by", "granted_at", "prs")
	}
	if err != nil {
		return fmt.Errorf("state: granting a merge of ticket %s: %w", ticket, err)
	}
	return nil
}

// Lookup is ticket's go-ahead, nil when it has none.
func (g *MergeGrants) Lookup(ctx context.Context, ticket ident.TicketID) (*MergeGrant, error) {
	var rows []mergeGrantRow
	if err := g.db.Reader().NewSelect().Model(&rows).Where("ticket_id = ?", string(ticket)).Scan(ctx); err != nil {
		return nil, fmt.Errorf("state: reading ticket %s's merge grant: %w", ticket, err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	r := rows[0]
	out := &MergeGrant{By: Party(r.GrantedBy), At: ms.Decode(r.GrantedAt)}
	if r.PRs != nil {
		out.Named = true
		if err := json.Unmarshal([]byte(*r.PRs), &out.PRs); err != nil {
			return nil, fmt.Errorf("state: reading ticket %s's merge grant's pull requests: %w", ticket, err)
		}
	}
	return out, nil
}

// Granted reports whether ticket has the user's go-ahead to merge.
func (g *MergeGrants) Granted(ctx context.Context, ticket ident.TicketID) (bool, error) {
	n, err := g.db.Reader().NewSelect().Model((*mergeGrantRow)(nil)).Where("ticket_id = ?", string(ticket)).Count(ctx)
	if err != nil {
		return false, fmt.Errorf("state: reading ticket %s's merge grant: %w", ticket, err)
	}
	return n > 0, nil
}

// Revoke clears ticket's go-ahead, if it has one.
func (g *MergeGrants) Revoke(ctx context.Context, ticket ident.TicketID) error {
	err := g.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		_, err := tx.NewDelete().Model((*mergeGrantRow)(nil)).Where("ticket_id = ?", string(ticket)).Exec(ctx)
		return err
	})
	if err != nil {
		return fmt.Errorf("state: revoking ticket %s's merge grant: %w", ticket, err)
	}
	return nil
}
