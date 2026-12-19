package state

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/uptrace/bun"

	clock "github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// Workflow is the team workflow layered over a ticket: who works it now,
// where it sits in the lead/dev/review pipeline, and the ticket's epic link.
// It is deliberately in state.db, not the ticketing backend: a ticket stays
// valid in local and GitHub modes, and a workflow row is only made for the
// opt-in team workflow.
type Workflow struct {
	TicketID    ident.TicketID
	Kind        string
	Role        string
	Stage       string
	EpicID      ident.TicketID
	Parent      ident.TicketID
	PR          string
	DevAgent    ident.AgentID
	ReviewAgent ident.AgentID
	ResumeAgent ident.AgentID
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

type workflowRow struct {
	bun.BaseModel `bun:"table:workflow_tickets"`

	TicketID    string `bun:"ticket_id,pk"`
	Kind        string `bun:"kind"`
	Role        string `bun:"role"`
	Stage       string `bun:"stage"`
	EpicID      string `bun:"epic_id"`
	Parent      string `bun:"parent"`
	PR          string `bun:"pr"`
	DevAgent    string `bun:"dev_agent"`
	ReviewAgent string `bun:"review_agent"`
	ResumeAgent string `bun:"resume_agent"`
	CreatedAt   int64  `bun:"created_at"`
	UpdatedAt   int64  `bun:"updated_at"`
}

func (r *workflowRow) workflow() *Workflow {
	return &Workflow{
		TicketID: ident.TicketID(r.TicketID), Kind: r.Kind, Role: r.Role, Stage: r.Stage,
		EpicID: ident.TicketID(r.EpicID), Parent: ident.TicketID(r.Parent), PR: r.PR,
		DevAgent: ident.AgentID(r.DevAgent), ReviewAgent: ident.AgentID(r.ReviewAgent),
		ResumeAgent: ident.AgentID(r.ResumeAgent), CreatedAt: ms.Decode(r.CreatedAt), UpdatedAt: ms.Decode(r.UpdatedAt),
	}
}

// workflowQuerier is the one query both the reader and a write transaction
// give us; the row load is shared by Get, Ensure and Upsert.
type workflowQuerier interface {
	NewSelect() *bun.SelectQuery
}

func loadWorkflowRow(ctx context.Context, q workflowQuerier, id ident.TicketID) (*workflowRow, bool, error) {
	var row workflowRow
	found, err := sqlitex.ScanOne(ctx, q.NewSelect().Model(&row).Where("ticket_id = ?", string(id)))
	if err != nil || !found {
		return nil, false, err
	}
	return &row, true, nil
}

// WorkflowTickets is the store of team-workflow ticket records.
type WorkflowTickets struct {
	db    *sqlitex.DB
	clock clock.Clock
}

// Get returns the workflow row for ticket id, or ErrNotFound.
func (s *WorkflowTickets) Get(ctx context.Context, id ident.TicketID) (*Workflow, error) {
	row, found, err := loadWorkflowRow(ctx, s.db.Reader(), id)
	if err != nil {
		return nil, fmt.Errorf("state: reading workflow for ticket %s: %w", id, err)
	}
	if !found {
		return nil, fmt.Errorf("%w: no workflow for ticket %s", ErrNotFound, id)
	}
	return row.workflow(), nil
}

// Find is Get, with no row as nil, nil.
func (s *WorkflowTickets) Find(ctx context.Context, id ident.TicketID) (*Workflow, error) {
	w, err := s.Get(ctx, id)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	return w, err
}

// Upsert writes w, preserving CreatedAt for an existing row and updating
// UpdatedAt.
func (s *WorkflowTickets) Upsert(ctx context.Context, w *Workflow) error {
	if w == nil || w.TicketID == "" {
		return errors.New("state: workflow needs a ticket id")
	}
	nowAt := ms.Encode(s.clock.Now())
	err := s.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		loaded, found, err := loadWorkflowRow(ctx, tx, w.TicketID)
		if err != nil {
			return err
		}
		row := workflowRow{TicketID: string(w.TicketID), CreatedAt: nowAt}
		if found {
			row = *loaded
		}
		row.Kind, row.Role, row.Stage = w.Kind, w.Role, w.Stage
		row.EpicID, row.Parent, row.PR = string(w.EpicID), string(w.Parent), w.PR
		row.DevAgent, row.ReviewAgent, row.ResumeAgent = string(w.DevAgent), string(w.ReviewAgent), string(w.ResumeAgent)
		row.UpdatedAt = nowAt
		if found {
			_, err = tx.NewUpdate().Model(&row).Where("ticket_id = ?", string(w.TicketID)).Exec(ctx)
		} else {
			_, err = tx.NewInsert().Model(&row).Exec(ctx)
		}
		if err != nil {
			return err
		}
		w.CreatedAt, w.UpdatedAt = ms.Decode(row.CreatedAt), ms.Decode(row.UpdatedAt)
		return nil
	})
	if err != nil {
		return fmt.Errorf("state: writing workflow for ticket %s: %w", w.TicketID, err)
	}
	return nil
}

// Ensure creates w if the ticket has no workflow row yet, and returns the
// existing or newly written row. It does not overwrite an existing row.
func (s *WorkflowTickets) Ensure(ctx context.Context, w *Workflow) (*Workflow, error) {
	var out *Workflow
	err := s.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		loaded, found, err := loadWorkflowRow(ctx, tx, w.TicketID)
		if err != nil {
			return err
		}
		if found {
			out = loaded.workflow()
			return nil
		}
		nowAt := ms.Encode(s.clock.Now())
		row := workflowRow{
			TicketID: string(w.TicketID), Kind: w.Kind, Role: w.Role, Stage: w.Stage,
			EpicID: string(w.EpicID), Parent: string(w.Parent), PR: w.PR,
			DevAgent: string(w.DevAgent), ReviewAgent: string(w.ReviewAgent), ResumeAgent: string(w.ResumeAgent),
			CreatedAt: nowAt, UpdatedAt: nowAt,
		}
		if _, err := tx.NewInsert().Model(&row).Exec(ctx); err != nil {
			return err
		}
		out = row.workflow()
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("state: ensuring workflow for ticket %s: %w", w.TicketID, err)
	}
	return out, nil
}

// Delete removes ticket id's workflow row, if any.
func (s *WorkflowTickets) Delete(ctx context.Context, id ident.TicketID) error {
	err := s.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		_, err := tx.NewDelete().Model((*workflowRow)(nil)).Where("ticket_id = ?", string(id)).Exec(ctx)
		return err
	})
	if err != nil {
		return fmt.Errorf("state: deleting workflow for ticket %s: %w", id, err)
	}
	return nil
}

// List returns every workflow row, oldest first.
func (s *WorkflowTickets) List(ctx context.Context) ([]*Workflow, error) {
	var rows []workflowRow
	if err := s.db.Reader().NewSelect().Model(&rows).Order("created_at", "ticket_id").Scan(ctx); err != nil {
		return nil, fmt.Errorf("state: listing workflow tickets: %w", err)
	}
	return sqlitex.MapRows(rows, func(r *workflowRow) *Workflow { return r.workflow() }), nil
}
