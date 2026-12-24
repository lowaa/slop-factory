package local

import (
	"context"
	"fmt"
	"strings"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Every write below reads what the rules judge, judges it, and writes, in
// one transaction. sqlitex takes the write lock at BEGIN, so nothing can
// change the state between the judging and the write.

// Create implements tickets.TicketingSystem.
func (s *System) Create(ctx context.Context, by ident.Principal, nt *tickets.NewTicket) (*tickets.Ticket, error) {
	if err := tickets.CheckNew(by, &s.cfg, nt); err != nil {
		return nil, err
	}
	var created *tickets.Ticket
	err := s.write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		d, err := s.once(ctx, tx, []any{"create", by, nt}, func() (*done, error) {
			id, err := s.create(ctx, tx, by, nt)
			return &done{TicketID: id}, err
		})
		if err != nil {
			return err
		}
		created, err = s.loadTicket(ctx, tx, d.TicketID, true)
		return err
	})
	if err != nil {
		return nil, err
	}
	return created, nil
}

func (s *System) create(ctx context.Context, tx *sqlitex.Tx, by ident.Principal, nt *tickets.NewTicket) (int64, error) {
	a, err := s.actorFor(ctx, tx, by)
	if err != nil {
		return 0, err
	}
	var parent *tickets.Ticket
	if a.ticket != nil {
		if parent, err = s.loadTicket(ctx, tx, *a.ticket, false); err != nil {
			return 0, err
		}
	}
	return s.insertTicket(ctx, tx, a, nt, parent)
}

func (s *System) insertTicket(ctx context.Context, tx *sqlitex.Tx, a *actor, nt *tickets.NewTicket, parent *tickets.Ticket) (int64, error) {
	now := s.now()
	row := &ticketRow{CreatedByAgent: a.agent, ParentID: a.ticket, Version: 1, CreatedAt: now, UpdatedAt: now}
	row.fromTicket(&tickets.Ticket{
		Title: nt.Title, Body: nt.Body, Status: tickets.InitialStatus(nt),
		AssigneeID: nt.Assignee, Agent: nt.Agent, Repos: tickets.InheritedRepos(a.by, nt, parent),
		AutoMerge: tickets.InheritedAutoMerge(a.by, nt, parent),
		Urgent:    nt.Urgent, UrgentReason: tickets.UrgentReason(nt.Urgent, nt.UrgentReason),
		Background: nt.Background, Needs: tickets.NormalLabels(nt.Needs),
	})
	if _, err := tx.NewInsert().Model(row).Exec(ctx); err != nil {
		return 0, fmt.Errorf("local: filing ticket: %w", err)
	}
	// Before the blockers' events: a consumer must hear of the ticket first.
	if err := s.event(ctx, tx, a, tickets.EventCreated, row.ID); err != nil {
		return 0, err
	}
	if row.UrgentReason != "" {
		if _, err := s.insertComment(ctx, tx, a, row.ID, tickets.UrgentComment(row.UrgentReason)); err != nil {
			return 0, err
		}
	}
	seen := map[ident.TicketID]bool{}
	for _, b := range nt.BlockedOn {
		if seen[b] {
			continue
		}
		seen[b] = true
		blocker, err := s.parseID(b)
		if err != nil {
			return 0, err
		}
		if _, err := s.addBlocker(ctx, tx, a, row.ID, blocker); err != nil {
			return 0, err
		}
	}
	if nt.Workflow != nil {
		if err := s.insertNewWorkflow(ctx, tx, a, row.ID, nt.Workflow); err != nil {
			return 0, err
		}
	}
	return row.ID, nil
}

func (s *System) insertNewWorkflow(ctx context.Context, tx *sqlitex.Tx, a *actor, id int64, w *tickets.Workflow) error {
	clean := *w
	clean.Ticket = s.ticketID(id)
	if _, err := s.ensureWorkflow(ctx, tx, id, &clean); err != nil {
		return err
	}
	return s.event(ctx, tx, a, tickets.EventWorkflow, id)
}

// Update implements tickets.TicketingSystem.
func (s *System) Update(ctx context.Context, by ident.Principal, id ident.TicketID, change *tickets.TicketChange) (*tickets.Ticket, error) {
	return s.applyUpdate(ctx, by, id, &edit{change: change})
}

type edit struct {
	change *tickets.TicketChange
	posted *tickets.Comment
}

func (s *System) applyUpdate(ctx context.Context, by ident.Principal, id ident.TicketID, e *edit) (*tickets.Ticket, error) {
	n, err := s.parseID(id)
	if err != nil {
		return nil, err
	}
	var updated *tickets.Ticket
	err = s.write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		if err := s.updateOnce(ctx, tx, by, n, e); err != nil {
			return err
		}
		updated, err = s.loadTicket(ctx, tx, n, true)
		return err
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

func (s *System) updateOnce(ctx context.Context, tx *sqlitex.Tx, by ident.Principal, n int64, e *edit) error {
	_, err := s.once(ctx, tx, []any{"update", by, n, e.change, e.posted}, func() (*done, error) {
		return &done{TicketID: n}, s.update(ctx, tx, by, n, e)
	})
	return err
}

// update judges change to ticket n and writes it, with its comment and
// what tickets' policy says they record.
func (s *System) update(ctx context.Context, tx *sqlitex.Tx, by ident.Principal, n int64, e *edit) error {
	change := e.change
	a, err := s.actorFor(ctx, tx, by)
	if err != nil {
		return err
	}
	cur, err := s.loadTicket(ctx, tx, n, false)
	if err != nil {
		return err
	}
	hasWorkflow, err := s.workflowExists(ctx, tx, n)
	if err != nil {
		return err
	}
	if hasWorkflow {
		if err := tickets.CheckWorkflowUpdate(cur, change); err != nil {
			return err
		}
	}
	if err := tickets.CheckChange(by, &s.cfg, cur, change); err != nil {
		return err
	}
	next := tickets.ApplyChange(cur, change)
	changed := !tickets.SameEditable(cur, next)
	if cur.Share != next.Share {
		if err := s.checkIssueFree(ctx, tx, n, next.Share); err != nil {
			return err
		}
	}
	if changed {
		if err := s.writeChange(ctx, tx, a, n, cur, next); err != nil {
			return err
		}
	}
	if next.Status == tickets.StatusCancelled {
		of := &cancelled{ids: []int64{n}, decision: change.Dependents, decided: cur.Status == tickets.StatusCancelled}
		if err := s.settleDependents(ctx, tx, a, of); err != nil {
			return err
		}
	}
	return s.changeComment(ctx, tx, a, n, e, changed)
}

// checkIssueFree refuses share's issue when a ticket other than n has it.
func (s *System) checkIssueFree(ctx context.Context, tx *sqlitex.Tx, n int64, share tickets.Share) error {
	if share.Issue == 0 {
		return nil
	}
	var taken []int64
	err := tx.NewRaw("SELECT id FROM tickets WHERE share_project = ? AND share_issue = ? AND id <> ?",
		share.Project, share.Issue, n).Scan(ctx, &taken)
	if err != nil {
		return fmt.Errorf("local: looking for %s#%d's ticket: %w", share.Project, share.Issue, err)
	}
	if len(taken) > 0 {
		return fmt.Errorf("%w: %s", tickets.ErrIssueShared, s.ticketID(taken[0]))
	}
	return nil
}

// changeComment posts a change's comment in its write. One write is one
// event: writeChange recorded the change's, ahead of the blockers'; a
// change that changed nothing (a retried move) records its comment's.
func (s *System) changeComment(ctx context.Context, tx *sqlitex.Tx, a *actor, n int64, e *edit, changed bool) error {
	if e.change.Comment == nil {
		return nil
	}
	if e.posted != nil {
		if err := recordComment(ctx, tx, a, n, e.posted.ID); err != nil {
			return err
		}
	} else if _, err := s.insertComment(ctx, tx, a, n, *e.change.Comment); err != nil {
		return err
	}
	if changed {
		return nil
	}
	kind, _ := tickets.UpdateEvent(false, true)
	return s.event(ctx, tx, a, kind, n)
}

// writeChange stores next over cur, a change that changed something, and
// records what tickets' policy says goes with it: its event, then the
// waiting tickets'.
func (s *System) writeChange(ctx context.Context, tx *sqlitex.Tx, a *actor, id int64, cur, next *tickets.Ticket) error {
	row := &ticketRow{ID: id, UpdatedAt: s.now()}
	row.fromTicket(next)
	_, err := tx.NewUpdate().Model(row).
		Column("title", "body", "status", "assignee", "harness", "model", "effort",
			"auto_merge", "urgent", "urgent_reason", "background", "put_off", "put_off_reason", "needs", "repos",
			"share_project", "share_issue", "share_machine", "updated_at").
		Set("version = version + 1").
		WherePK().Exec(ctx)
	if err != nil {
		return fmt.Errorf("local: updating ticket %d: %w", id, err)
	}
	if tickets.UrgentNews(cur, next) {
		if _, err := s.insertComment(ctx, tx, a, id, tickets.UrgentComment(next.UrgentReason)); err != nil {
			return err
		}
	}
	kind := tickets.EventUpdated
	if cur.AssigneeID != next.AssigneeID {
		kind = tickets.EventAssigned
	}
	if err := s.event(ctx, tx, a, kind, id); err != nil {
		return err
	}
	if tickets.BlockerOpenChanged(cur, next) {
		return s.blockerFinishedOrReopened(ctx, tx, a, id)
	}
	return nil
}

// Assign implements tickets.TicketingSystem.
func (s *System) Assign(ctx context.Context, by ident.Principal, id ident.TicketID, assignee tickets.UserID) (*tickets.Ticket, error) {
	return s.AssignVersion(ctx, by, id, assignee, "")
}

func (s *System) AssignVersion(ctx context.Context, by ident.Principal, id ident.TicketID, assignee tickets.UserID, version string) (*tickets.Ticket, error) {
	if err := tickets.CheckAssign(by); err != nil {
		return nil, err
	}
	n, err := s.parseID(id)
	if err != nil {
		return nil, err
	}
	var assigned *tickets.Ticket
	err = s.write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		if _, err := s.once(ctx, tx, []any{"assign", by, n, assignee, version}, func() (*done, error) { return &done{TicketID: n}, s.assign(ctx, tx, by, n, assignee, version) }); err != nil {
			return err
		}
		assigned, err = s.loadTicket(ctx, tx, n, true)
		return err
	})
	if err != nil {
		return nil, err
	}
	return assigned, nil
}

func (s *System) assign(ctx context.Context, tx *sqlitex.Tx, by ident.Principal, n int64, assignee tickets.UserID, version string) error {
	a, err := s.actorFor(ctx, tx, by)
	if err != nil {
		return err
	}
	cur, err := s.loadTicket(ctx, tx, n, false)
	if err != nil {
		return err
	}
	if version != "" && cur.Version != version {
		return tickets.ErrVersionChanged
	}
	if cur.AssigneeID == assignee {
		return nil
	}
	next := *cur
	next.AssigneeID = assignee
	tickets.DropPutOff(&next)
	_, err = tx.NewUpdate().Model((*ticketRow)(nil)).
		Set("assignee = ?", string(assignee)).Set("put_off = ?", next.PutOff).Set("put_off_reason = ?", next.PutOffReason).Set("updated_at = ?", s.now()).Set("version = version + 1").
		Where("id = ?", n).Exec(ctx)
	if err != nil {
		return fmt.Errorf("local: assigning ticket %d: %w", n, err)
	}
	return s.event(ctx, tx, a, tickets.EventAssigned, n)
}

// Comment implements tickets.TicketingSystem.
func (s *System) Comment(ctx context.Context, by ident.Principal, id ident.TicketID, body string) (*tickets.Comment, error) {
	if err := tickets.CheckComment(by, body); err != nil {
		return nil, err
	}
	n, err := s.parseID(id)
	if err != nil {
		return nil, err
	}
	var row *commentRow
	err = s.write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		d, err := s.once(ctx, tx, []any{"comment", by, n, body}, func() (*done, error) {
			if row, err = s.comment(ctx, tx, by, n, body); err != nil {
				return nil, err
			}
			return &done{TicketID: n, CommentID: &row.ID}, nil
		})
		if err != nil || row != nil {
			return err
		}
		row = &commentRow{}
		return tx.NewSelect().Model(row).Where("id = ?", *d.CommentID).Scan(ctx)
	})
	if err != nil {
		return nil, err
	}
	return row.toComment(s), nil
}

func (s *System) comment(ctx context.Context, tx *sqlitex.Tx, by ident.Principal, n int64, body string) (*commentRow, error) {
	a, err := s.actorFor(ctx, tx, by)
	if err != nil {
		return nil, err
	}
	if _, err := s.loadTicket(ctx, tx, n, false); err != nil {
		return nil, err
	}
	row, err := s.insertComment(ctx, tx, a, n, body)
	if err != nil {
		return nil, err
	}
	return row, s.event(ctx, tx, a, tickets.EventCommented, n)
}

// Delete removes a local ticket and its comments, blockers and event rows.
// Only the user may delete, and only a ticket with no child tickets; an
// agent's ticket under an epic is left to be cancelled until the epic is
// dealt with. A ticket others wait on is refused with tickets.ErrWaitedOn,
// naming them, unless opts says to unblock them: each edge then goes as
// RemoveBlocker takes it away, with its comment and events, in the same
// transaction. It returns tickets.ErrNotFound when the ticket doesn't exist.
func (s *System) Delete(ctx context.Context, by ident.Principal, id ident.TicketID, opts *tickets.DeleteOptions) error {
	if !by.IsUser() {
		return tickets.ErrUserOnly
	}
	n, err := s.parseID(id)
	if err != nil {
		return err
	}
	return s.write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		t, err := s.loadTicket(ctx, tx, n, false)
		if err != nil {
			return err
		}
		var children int
		if err := tx.NewRaw("SELECT count(*) FROM tickets WHERE parent_id = ?", n).Scan(ctx, &children); err != nil {
			return err
		}
		if children > 0 {
			return fmt.Errorf("%w: ticket %s has %d child ticket(s); delete them first", tickets.ErrInvalid, id, children)
		}
		if err := s.releaseWaiting(ctx, tx, by, t, n, opts); err != nil {
			return err
		}
		return deleteRows(ctx, tx, n)
	})
}

// releaseWaiting refuses deleting t while it holds up other tickets, or
// unblocks them first when opts allows. A finished ticket holds nothing up.
func (s *System) releaseWaiting(ctx context.Context, tx *sqlitex.Tx, by ident.Principal, t *tickets.Ticket, n int64, opts *tickets.DeleteOptions) error {
	if !tickets.RemovalMayUnblock(t) {
		return nil
	}
	var waiting []int64
	err := tx.NewRaw(`SELECT b.ticket_id FROM blockers b JOIN tickets w ON w.id = b.ticket_id
		WHERE b.blocker_id = ? AND w.status NOT IN (?, ?) ORDER BY b.ticket_id`,
		n, tickets.StatusDone, tickets.StatusCancelled).Scan(ctx, &waiting)
	if err != nil {
		return fmt.Errorf("local: reading tickets waiting on %s: %w", t.ID, err)
	}
	if len(waiting) == 0 {
		return nil
	}
	if opts == nil || !opts.UnblockWaiting {
		ids := make([]string, len(waiting))
		for i, w := range waiting {
			ids[i] = string(s.ticketID(w))
		}
		return fmt.Errorf("%w: %s waits on %s", tickets.ErrWaitedOn, strings.Join(ids, ", "), t.ID)
	}
	// Only the user deletes, and the user's actor names no agent.
	a := &actor{by: by}
	for _, w := range waiting {
		if _, err := s.removeBlocker(ctx, tx, a, w, n); err != nil {
			return err
		}
	}
	return nil
}

// deleteRows removes ticket n and every row naming it. Comments and events
// written on other tickets reference it through author_ticket/by_ticket, so
// those go too, or the foreign keys block removing a ticket that ever
// commented on its parent.
func deleteRows(ctx context.Context, tx *sqlitex.Tx, n int64) error {
	for _, q := range []string{
		"DELETE FROM remote_comments WHERE ticket_id = ? OR author_ticket = ?",
		"DELETE FROM remote_tickets WHERE ticket_id = ?",
		"DELETE FROM comments WHERE ticket_id = ? OR author_ticket = ?",
		"DELETE FROM blockers WHERE ticket_id = ? OR blocker_id = ?",
		"DELETE FROM events WHERE ticket_id = ? OR by_ticket = ?",
		"DELETE FROM tickets WHERE id = ?",
	} {
		args := []any{n}
		if strings.Contains(q, " OR ") {
			args = []any{n, n}
		}
		if _, err := tx.NewRaw(q, args...).Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}
