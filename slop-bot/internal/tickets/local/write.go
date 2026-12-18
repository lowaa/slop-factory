package local

import (
	"context"
	"fmt"

	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/ident"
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
		a, err := actorFor(ctx, tx, by)
		if err != nil {
			return err
		}
		var parent *tickets.Ticket
		if a.ticket != nil {
			if parent, err = loadTicket(ctx, tx, *a.ticket, false); err != nil {
				return err
			}
		}
		id, err := s.insertTicket(ctx, tx, a, nt, parent)
		if err != nil {
			return err
		}
		created, err = loadTicket(ctx, tx, id, true)
		return err
	})
	if err != nil {
		return nil, err
	}
	return created, nil
}

func (s *System) insertTicket(ctx context.Context, tx *sqlitex.Tx, a *actor, nt *tickets.NewTicket, parent *tickets.Ticket) (int64, error) {
	now := s.now()
	row := &ticketRow{CreatedByAgent: a.agent, ParentID: a.ticket, Version: 1, CreatedAt: now, UpdatedAt: now}
	err := row.fromTicket(&tickets.Ticket{
		Title: nt.Title, Body: nt.Body, Status: tickets.InitialStatus(nt),
		AssigneeID: nt.Assignee, Agent: nt.Agent, Repos: tickets.InheritedRepos(a.by, nt, parent),
		AutoMerge: tickets.InheritedAutoMerge(a.by, nt, parent),
		Urgent:    nt.Urgent, UrgentReason: tickets.UrgentReason(nt.Urgent, nt.UrgentReason),
		Background: nt.Background,
	})
	if err != nil {
		return 0, err
	}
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
		blocker, err := parseID(b)
		if err != nil {
			return 0, err
		}
		if _, err := s.addBlocker(ctx, tx, a, row.ID, blocker); err != nil {
			return 0, err
		}
	}
	return row.ID, nil
}

// Update implements tickets.TicketingSystem.
func (s *System) Update(ctx context.Context, by ident.Principal, id ident.TicketID, change *tickets.TicketChange) (*tickets.Ticket, error) {
	n, err := parseID(id)
	if err != nil {
		return nil, err
	}
	var updated *tickets.Ticket
	err = s.write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		if err := s.update(ctx, tx, by, n, change); err != nil {
			return err
		}
		updated, err = loadTicket(ctx, tx, n, true)
		return err
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

// update judges change to ticket n and writes it, with its comment and
// what tickets' policy says they record.
func (s *System) update(ctx context.Context, tx *sqlitex.Tx, by ident.Principal, n int64, change *tickets.TicketChange) error {
	a, err := actorFor(ctx, tx, by)
	if err != nil {
		return err
	}
	cur, err := loadTicket(ctx, tx, n, false)
	if err != nil {
		return err
	}
	if err := tickets.CheckChange(by, &s.cfg, cur, change); err != nil {
		return err
	}
	next := tickets.ApplyChange(cur, change)
	changed := !tickets.SameEditable(cur, next)
	if changed {
		if err := s.writeChange(ctx, tx, a, n, cur, next); err != nil {
			return err
		}
	}
	return s.changeComment(ctx, tx, a, n, change, changed)
}

// changeComment posts a change's comment in its write. One write is one
// event: writeChange recorded the change's, ahead of the blockers'; a
// change that changed nothing (a retried move) records its comment's.
func (s *System) changeComment(ctx context.Context, tx *sqlitex.Tx, a *actor, n int64, change *tickets.TicketChange, changed bool) error {
	if change.Comment == nil {
		return nil
	}
	if _, err := s.insertComment(ctx, tx, a, n, *change.Comment); err != nil {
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
	if err := row.fromTicket(next); err != nil {
		return err
	}
	_, err := tx.NewUpdate().Model(row).
		Column("title", "body", "status", "harness", "model", "effort",
			"auto_merge", "urgent", "urgent_reason", "background", "repos", "updated_at").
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
	if err := s.event(ctx, tx, a, tickets.EventUpdated, id); err != nil {
		return err
	}
	if tickets.BlockerOpenChanged(cur, next) {
		return s.blockerFinishedOrReopened(ctx, tx, a, id)
	}
	return nil
}

// Assign implements tickets.TicketingSystem.
func (s *System) Assign(ctx context.Context, by ident.Principal, id ident.TicketID, assignee tickets.UserID) (*tickets.Ticket, error) {
	if err := tickets.CheckAssign(by); err != nil {
		return nil, err
	}
	n, err := parseID(id)
	if err != nil {
		return nil, err
	}
	var assigned *tickets.Ticket
	err = s.write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		a, err := actorFor(ctx, tx, by)
		if err != nil {
			return err
		}
		if assigned, err = loadTicket(ctx, tx, n, true); err != nil || assigned.AssigneeID == assignee {
			return err
		}
		_, err = tx.NewUpdate().Model((*ticketRow)(nil)).
			Set("assignee = ?", string(assignee)).Set("updated_at = ?", s.now()).Set("version = version + 1").
			Where("id = ?", n).Exec(ctx)
		if err != nil {
			return fmt.Errorf("local: assigning ticket %d: %w", n, err)
		}
		if err := s.event(ctx, tx, a, tickets.EventAssigned, n); err != nil {
			return err
		}
		assigned, err = loadTicket(ctx, tx, n, true)
		return err
	})
	if err != nil {
		return nil, err
	}
	return assigned, nil
}

// Comment implements tickets.TicketingSystem.
func (s *System) Comment(ctx context.Context, by ident.Principal, id ident.TicketID, body string) (*tickets.Comment, error) {
	if err := tickets.CheckComment(by, body); err != nil {
		return nil, err
	}
	n, err := parseID(id)
	if err != nil {
		return nil, err
	}
	var row *commentRow
	err = s.write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		row, err = s.comment(ctx, tx, by, n, body)
		return err
	})
	if err != nil {
		return nil, err
	}
	return row.toComment(), nil
}

func (s *System) comment(ctx context.Context, tx *sqlitex.Tx, by ident.Principal, n int64, body string) (*commentRow, error) {
	a, err := actorFor(ctx, tx, by)
	if err != nil {
		return nil, err
	}
	if _, err := loadTicket(ctx, tx, n, false); err != nil {
		return nil, err
	}
	row, err := s.insertComment(ctx, tx, a, n, body)
	if err != nil {
		return nil, err
	}
	return row, s.event(ctx, tx, a, tickets.EventCommented, n)
}
