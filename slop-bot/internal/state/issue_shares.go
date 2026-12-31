package state

import (
	"context"
	"fmt"
	"time"

	"github.com/uptrace/bun"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
)

// IssueShare is a ticket this machine keeps a public issue for, with what it
// last published there.
type IssueShare struct {
	Ticket  ident.TicketID
	Project string
	// Issue is 0 until it is made.
	Issue int
	// Mark is in the made issue's body, to find it by; blank for an issue
	// that was there already.
	Mark string
	// Tried is whether making the issue has been tried.
	Tried bool
	// Title is the issue's as last published, or as approved until it is
	// made. Body is as approved, and published once.
	Title, Body string
	// IssueState is GitHub's word for the state last published.
	IssueState string
	// CommentID is the status comment's, 0 until it is posted, and Note what
	// it says.
	CommentID int64
	Note      string
	// Withheld is a later title that wasn't published.
	Withheld string
	// Problem is why the last try failed.
	Problem string
	// ToldAssignees are the logins other than gh's the issue was last seen
	// assigned to, sorted and comma-separated (logins have no commas): the
	// user was told of each. A string, so a share stays comparable.
	ToldAssignees string
	CreatedAt     time.Time
}

// Purged reports whether retention took the share's text: every share has a
// title until then. All that is left to do is to close off its issue, even
// if the ticket is still there, as state.db is purged first.
func (s *IssueShare) Purged() bool { return s.Title == "" }

type issueShareRow struct {
	bun.BaseModel `bun:"table:issue_shares"`

	TicketID      string `bun:"ticket_id,pk"`
	Project       string `bun:"project"`
	Issue         int    `bun:"issue"`
	Mark          string `bun:"mark"`
	Tried         bool   `bun:"tried"`
	Title         string `bun:"title"`
	Body          string `bun:"body"`
	IssueState    string `bun:"issue_state"`
	CommentID     int64  `bun:"comment_id"`
	Note          string `bun:"note"`
	Withheld      string `bun:"withheld"`
	Problem       string `bun:"problem"`
	ToldAssignees string `bun:"told_assignees"`
	CreatedAt     int64  `bun:"created_at"`
}

func (r *issueShareRow) share() *IssueShare {
	return &IssueShare{
		Ticket: ident.TicketID(r.TicketID), Project: r.Project, Issue: r.Issue, Mark: r.Mark, Tried: r.Tried,
		Title: r.Title, Body: r.Body, IssueState: r.IssueState, CommentID: r.CommentID, Note: r.Note,
		Withheld: r.Withheld, Problem: r.Problem, ToldAssignees: r.ToldAssignees, CreatedAt: ms.Decode(r.CreatedAt),
	}
}

// IssueShares keeps them.
type IssueShares struct {
	db    *sqlitex.DB
	clock clock.Clock
}

// Put stores s over the ticket's earlier one, if it had one. A zero
// CreatedAt is set to now. A purged ticket's is stored without its text: a
// pass that was publishing it when the purge came may still have that.
func (i *IssueShares) Put(ctx context.Context, s *IssueShare) error {
	if s.CreatedAt.IsZero() {
		s.CreatedAt = i.clock.Now()
	}
	row := &issueShareRow{
		TicketID: string(s.Ticket), Project: s.Project, Issue: s.Issue, Mark: s.Mark, Tried: s.Tried,
		Title: s.Title, Body: s.Body, IssueState: s.IssueState, CommentID: s.CommentID, Note: s.Note,
		Withheld: s.Withheld, Problem: s.Problem, ToldAssignees: s.ToldAssignees, CreatedAt: ms.Encode(s.CreatedAt),
	}
	err := i.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		_, err := tx.NewInsert().Model(row).On("CONFLICT (ticket_id) DO UPDATE").
			Set("project = EXCLUDED.project, issue = EXCLUDED.issue, mark = EXCLUDED.mark, tried = EXCLUDED.tried").
			Set("title = EXCLUDED.title, body = EXCLUDED.body, issue_state = EXCLUDED.issue_state").
			Set("comment_id = EXCLUDED.comment_id, note = EXCLUDED.note, withheld = EXCLUDED.withheld").
			Set("problem = EXCLUDED.problem, told_assignees = EXCLUDED.told_assignees, created_at = EXCLUDED.created_at").Exec(ctx)
		if err != nil {
			return err
		}
		return execRaw(ctx, tx, blankShares+" AND ticket_id = ?", row.TicketID)
	})
	if err != nil {
		return fmt.Errorf("state: storing ticket %s's issue: %w", s.Ticket, err)
	}
	return nil
}

// Find is ticket's, or nil when this machine keeps no issue for it.
func (i *IssueShares) Find(ctx context.Context, ticket ident.TicketID) (*IssueShare, error) {
	var row issueShareRow
	found, err := sqlitex.ScanOne(ctx, i.db.Reader().NewSelect().Model(&row).Where("ticket_id = ?", string(ticket)))
	if err != nil {
		return nil, fmt.Errorf("state: reading ticket %s's issue: %w", ticket, err)
	}
	if !found {
		return nil, nil
	}
	return row.share(), nil
}

// List is every one, the oldest first.
func (i *IssueShares) List(ctx context.Context) ([]*IssueShare, error) {
	var rows []issueShareRow
	if err := i.db.Reader().NewSelect().Model(&rows).Order("created_at", "ticket_id").Scan(ctx); err != nil {
		return nil, fmt.Errorf("state: listing the shared tickets: %w", err)
	}
	out := make([]*IssueShare, len(rows))
	for n := range rows {
		out[n] = rows[n].share()
	}
	return out, nil
}

// Delete forgets ticket's.
func (i *IssueShares) Delete(ctx context.Context, ticket ident.TicketID) error {
	err := i.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		_, err := tx.NewDelete().Model((*issueShareRow)(nil)).Where("ticket_id = ?", string(ticket)).Exec(ctx)
		return err
	})
	if err != nil {
		return fmt.Errorf("state: forgetting ticket %s's issue: %w", ticket, err)
	}
	return nil
}

// DeletePurged forgets those of purged tickets, whichever store they were in:
// a purge leaves no title (IssueShare.Purged).
func (i *IssueShares) DeletePurged(ctx context.Context) error {
	err := i.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		return execRaw(ctx, tx, "DELETE FROM issue_shares WHERE title = '' OR ticket_id IN retired_tickets")
	})
	if err != nil {
		return fmt.Errorf("state: forgetting purged tickets' issues: %w", err)
	}
	return nil
}
