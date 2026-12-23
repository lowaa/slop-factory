package local

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/uptrace/bun"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

type workflowRow struct {
	bun.BaseModel `bun:"table:workflows"`

	TicketID  int64  `bun:"ticket_id,pk"`
	Kind      string `bun:"kind,notnull"`
	Stage     string `bun:"stage,notnull"`
	ParentID  string `bun:"parent_id,notnull"`
	EpicID    string `bun:"epic_id,notnull"`
	Ctx       string `bun:"ctx,notnull"`
	CreatedAt int64  `bun:"created_at,notnull"`
	UpdatedAt int64  `bun:"updated_at,notnull"`
}

type workflowMessageRow struct {
	bun.BaseModel `bun:"table:workflow_messages"`

	ID        int64  `bun:"id,pk,autoincrement"`
	TicketID  int64  `bun:"ticket_id,notnull"`
	Kind      string `bun:"kind,notnull"`
	Body      string `bun:"body,notnull"`
	Stage     string `bun:"stage,notnull"`
	Event     string `bun:"event,notnull"`
	CreatedAt int64  `bun:"created_at,notnull"`
}

// GetWorkflow implements tickets.TicketingSystem.
func (s *System) GetWorkflow(ctx context.Context, id ident.TicketID) (*tickets.Workflow, error) {
	n, err := s.parseID(id)
	if err != nil {
		return nil, err
	}
	var wf *tickets.Workflow
	err = s.read(ctx, func(ctx context.Context, q sqlitex.Q) error {
		wf, err = s.loadWorkflow(ctx, q, n)
		return err
	})
	if err != nil {
		return nil, err
	}
	return wf, nil
}

// EnsureWorkflow implements tickets.TicketingSystem. Only the user creates
// a workflow, and it always starts at the first stage with only the lead and
// links recorded; a later stage/context is an import (ImportWorkflow).
func (s *System) EnsureWorkflow(ctx context.Context, by ident.Principal, w *tickets.Workflow) (*tickets.Workflow, error) {
	if !by.Valid() {
		return nil, fmt.Errorf("%w: %s", tickets.ErrInvalidPrincipal, by)
	}
	if !by.IsUser() {
		return nil, fmt.Errorf("%w: only the user may create a workflow", tickets.ErrUserOnly)
	}
	clean, err := ensureWorkflowInput(w)
	if err != nil {
		return nil, err
	}
	return s.writeWorkflow(ctx, by, clean, true)
}

// ImportWorkflow implements tickets.TicketingSystem: it inserts a workflow
// at any stage with its recorded context, for migrations only. Only the user
// may call it, and it never overwrites an existing row or moves the ticket's
// own status.
func (s *System) ImportWorkflow(ctx context.Context, by ident.Principal, w *tickets.Workflow) (*tickets.Workflow, error) {
	if !by.Valid() {
		return nil, fmt.Errorf("%w: %s", tickets.ErrInvalidPrincipal, by)
	}
	if !by.IsUser() {
		return nil, fmt.Errorf("%w: only the user may import a workflow", tickets.ErrUserOnly)
	}
	if err := tickets.CheckWorkflow(w); err != nil {
		return nil, err
	}
	return s.writeWorkflow(ctx, by, w, false)
}

func (s *System) writeWorkflow(ctx context.Context, by ident.Principal, w *tickets.Workflow, syncStatus bool) (*tickets.Workflow, error) {
	var out *tickets.Workflow
	err := s.write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		a, _ := s.actorFor(ctx, tx, by)
		d, err := s.writeWorkflowOnce(ctx, tx, a, by, w, syncStatus)
		if err != nil {
			return err
		}
		out, err = s.loadWorkflow(ctx, tx, d.TicketID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *System) writeWorkflowOnce(ctx context.Context, tx *sqlitex.Tx, a *actor, by ident.Principal, w *tickets.Workflow, syncStatus bool) (*done, error) {
	return s.once(ctx, tx, func() (*done, error) {
		n, err := s.parseID(w.Ticket)
		if err != nil {
			return nil, err
		}
		created, err := s.ensureWorkflow(ctx, tx, n, w)
		if err != nil {
			return nil, err
		}
		if !created {
			return &done{TicketID: n}, nil
		}
		if syncStatus {
			if err := s.syncWorkflowStatus(ctx, workflowStatusSync{tx: tx, a: a, by: by, n: n, parent: workflowParent(w)}, w.Stage); err != nil {
				return nil, err
			}
		}
		if err := s.event(ctx, tx, a, tickets.EventWorkflow, n); err != nil {
			return nil, err
		}
		return &done{TicketID: n, Changed: true}, nil
	})
}

type workflowStatusSync struct {
	tx     *sqlitex.Tx
	a      *actor
	by     ident.Principal
	n      int64
	parent ident.TicketID
}

func ensureWorkflowInput(w *tickets.Workflow) (*tickets.Workflow, error) {
	if w == nil {
		return nil, fmt.Errorf("%w: workflow is required", tickets.ErrInvalid)
	}
	var initial tickets.Stage
	switch w.Ctx.Kind {
	case tickets.WorkflowTask:
		initial = tickets.StageDevReady
	case tickets.WorkflowEpic:
		initial = tickets.StageLeadIntake
	default:
		return nil, fmt.Errorf("%w: unknown workflow kind %q", tickets.ErrInvalid, w.Ctx.Kind)
	}
	if w.Stage != initial {
		return nil, fmt.Errorf("%w: a %s workflow starts at %s, not %s; use ImportWorkflow for a later stage",
			tickets.ErrInvalid, w.Ctx.Kind, initial, w.Stage)
	}
	clean := *w
	clean.Ctx = tickets.WorkflowCtx{Kind: w.Ctx.Kind, Lead: w.Ctx.Lead}
	return &clean, nil
}

func workflowParent(w *tickets.Workflow) ident.TicketID {
	if w.Parent != "" {
		return w.Parent
	}
	return w.Epic
}

func (s *System) ensureWorkflow(ctx context.Context, tx *sqlitex.Tx, n int64, w *tickets.Workflow) (bool, error) {
	existing := &workflowRow{}
	found, err := sqlitex.ScanOne(ctx, tx.NewSelect().Model(existing).Where("ticket_id = ?", n))
	if err != nil {
		return false, fmt.Errorf("local: reading workflow for ticket %d: %w", n, err)
	}
	if found {
		return false, nil
	}
	ticket := &ticketRow{}
	found, err = sqlitex.ScanOne(ctx, tx.NewSelect().Model(ticket).Where("id = ?", n))
	if err != nil {
		return false, fmt.Errorf("local: reading ticket %d for workflow: %w", n, err)
	}
	if !found {
		return false, fmt.Errorf("%w: ticket %s", tickets.ErrNotFound, w.Ticket)
	}
	ctxJSON := encodeWorkflowCtx(w.Ctx)
	created := s.now()
	if !w.CreatedAt.IsZero() {
		created = sqlitex.Nanos.Encode(w.CreatedAt)
	}
	updated := created
	if !w.UpdatedAt.IsZero() {
		updated = sqlitex.Nanos.Encode(w.UpdatedAt)
	}
	row := &workflowRow{
		TicketID: n, Kind: string(w.Ctx.Kind), Stage: string(w.Stage),
		ParentID: string(w.Parent), EpicID: string(w.Epic), Ctx: ctxJSON,
		CreatedAt: created, UpdatedAt: updated,
	}
	if _, err := tx.NewInsert().Model(row).Exec(ctx); err != nil {
		return false, fmt.Errorf("local: saving workflow for ticket %d: %w", n, err)
	}
	return true, nil
}

// ChangeWorkflow implements tickets.TicketingSystem.
func (s *System) ChangeWorkflow(ctx context.Context, by ident.Principal, id ident.TicketID, change *tickets.WorkflowChange) (*tickets.WorkflowResult, error) {
	if err := tickets.CheckWorkflowChange(change); err != nil {
		return nil, err
	}
	n, err := s.parseID(id)
	if err != nil {
		return nil, err
	}
	var out *tickets.WorkflowResult
	err = s.write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		a, err := s.actorFor(ctx, tx, by)
		if err != nil {
			return err
		}
		wf, err := s.loadWorkflow(ctx, tx, n)
		if err != nil {
			return err
		}
		if err := tickets.CheckWorkflowCaller(by, id, workflowParent(wf), wf.Ctx.Lead, change.Event); err != nil {
			return err
		}
		d, err := s.once(ctx, tx, func() (*done, error) {
			effects, err := s.changeWorkflow(ctx, tx, a, by, n, change)
			if err != nil {
				return nil, err
			}
			encoded, _ := json.Marshal(effects)
			return &done{TicketID: n, Changed: true, Effects: string(encoded)}, nil
		})
		if err != nil {
			return err
		}
		wf, err = s.loadWorkflow(ctx, tx, d.TicketID)
		if err != nil {
			return err
		}
		effects, err := decodeEffects(d.Effects)
		if err != nil {
			return err
		}
		out = &tickets.WorkflowResult{Workflow: wf, Effects: effects}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *System) changeWorkflow(ctx context.Context, tx *sqlitex.Tx, a *actor, by ident.Principal, n int64, change *tickets.WorkflowChange) ([]tickets.Effect, error) {
	wf, err := s.loadWorkflow(ctx, tx, n)
	if err != nil {
		return nil, err
	}
	step, err := tickets.StepWorkflow(wf.Ctx.Kind, wf.Stage, &wf.Ctx, change.Event)
	if err != nil {
		return nil, err
	}
	if err := s.syncWorkflowStatus(ctx, workflowStatusSync{tx: tx, a: a, by: by, n: n, parent: workflowParent(wf)}, step.Stage); err != nil {
		return nil, err
	}
	ctxJSON := encodeWorkflowCtx(*step.Ctx)
	now := s.now()
	if _, err := tx.NewRaw("UPDATE workflows SET stage = ?, ctx = ?, updated_at = ? WHERE ticket_id = ?",
		string(step.Stage), ctxJSON, now, n).Exec(ctx); err != nil {
		return nil, fmt.Errorf("local: saving workflow stage for ticket %d: %w", n, err)
	}
	if m := change.Message; m != nil {
		row := &workflowMessageRow{
			TicketID: n, Kind: m.Kind, Body: m.Body,
			Stage: string(step.Stage), Event: change.Event.Kind().String(), CreatedAt: now,
		}
		if _, err := tx.NewInsert().Model(row).Exec(ctx); err != nil {
			return nil, fmt.Errorf("local: saving workflow message for ticket %d: %w", n, err)
		}
	}
	if err := s.event(ctx, tx, a, tickets.EventWorkflow, n); err != nil {
		return nil, err
	}
	return step.Effects, nil
}

func (s *System) workflowExists(ctx context.Context, db sqlitex.Q, n int64) (bool, error) {
	found, err := db.NewSelect().Model((*workflowRow)(nil)).Where("ticket_id = ?", n).Exists(ctx)
	if err != nil {
		return false, fmt.Errorf("local: checking workflow for ticket %d: %w", n, err)
	}
	return found, nil
}

// syncWorkflowStatus moves the ticket's status to match stage inside the same
// transaction, with the ticket's usual event and blocker updates. The chart
// is the gate, so a status transition the ticket table doesn't list is allowed;
// blockers and the other ticket rules still apply.
func (s *System) syncWorkflowStatus(ctx context.Context, w workflowStatusSync, stage tickets.Stage) error {
	target, err := tickets.TicketStatusForStage(stage)
	if err != nil {
		return err
	}
	cur, err := s.loadTicket(ctx, w.tx, w.n, false)
	if err != nil {
		return err
	}
	if cur.Status == target {
		return nil
	}
	ch := &tickets.TicketChange{Status: &target, InWorkflow: true}
	if !w.by.IsUser() && target == tickets.StatusDone && w.parent != "" {
		ch.ParentTicket = w.parent
	}
	if err := tickets.CheckChange(w.by, &s.cfg, cur, ch); err != nil && !errors.Is(err, tickets.ErrInvalidTransition) {
		return err
	}
	next := tickets.ApplyChange(cur, ch)
	return s.writeChange(ctx, w.tx, w.a, w.n, cur, next)
}

func (s *System) loadWorkflow(ctx context.Context, db sqlitex.Q, n int64) (*tickets.Workflow, error) {
	row := &workflowRow{}
	found, err := sqlitex.ScanOne(ctx, db.NewSelect().Model(row).Where("ticket_id = ?", n))
	if err != nil {
		return nil, fmt.Errorf("local: reading workflow for ticket %d: %w", n, err)
	}
	if !found {
		return nil, fmt.Errorf("%w: ticket %d has no workflow", tickets.ErrNotFound, n)
	}
	ctxValue, err := decodeWorkflowCtx(row.Ctx)
	if err != nil {
		return nil, err
	}
	ctxValue.Kind = tickets.WorkflowKind(row.Kind)
	children, err := s.openWorkflowChildren(ctx, db, n)
	if err != nil {
		return nil, err
	}
	ctxValue.OpenChildren = children
	var messageRows []workflowMessageRow
	if err := db.NewSelect().Model(&messageRows).Where("ticket_id = ?", n).Order("id").Scan(ctx); err != nil {
		return nil, fmt.Errorf("local: reading workflow messages for ticket %d: %w", n, err)
	}
	messages := make([]tickets.WorkflowMessage, len(messageRows))
	for i, m := range messageRows {
		event, ok := tickets.ParseWorkflowEventKind(m.Event)
		if !ok {
			return nil, fmt.Errorf("local: workflow message %d has unknown event %q", m.ID, m.Event)
		}
		messages[i] = tickets.WorkflowMessage{
			ID: m.ID, Ticket: s.ticketID(m.TicketID), Kind: m.Kind, Body: m.Body,
			Stage: tickets.Stage(m.Stage), Event: event,
			CreatedAt: sqlitex.Nanos.Decode(m.CreatedAt),
		}
	}
	return &tickets.Workflow{
		Ticket: s.ticketID(n), Stage: tickets.Stage(row.Stage), Ctx: ctxValue,
		Parent: ident.TicketID(row.ParentID), Epic: ident.TicketID(row.EpicID),
		Messages:  messages,
		CreatedAt: sqlitex.Nanos.Decode(row.CreatedAt), UpdatedAt: sqlitex.Nanos.Decode(row.UpdatedAt),
	}, nil
}

func (s *System) openWorkflowChildren(ctx context.Context, db sqlitex.Q, n int64) ([]ident.TicketID, error) {
	var ids []int64
	parent := strconv.FormatInt(n, 10)
	err := db.NewRaw(`SELECT id FROM tickets WHERE parent_id = ? AND status NOT IN (?, ?)
UNION
SELECT t.id FROM tickets t JOIN workflows w ON w.ticket_id = t.id
WHERE (w.parent_id = ? OR w.epic_id = ?) AND t.id != ? AND t.status NOT IN (?, ?)
ORDER BY id`,
		parent, string(tickets.StatusDone), string(tickets.StatusCancelled),
		parent, parent, n, string(tickets.StatusDone), string(tickets.StatusCancelled)).Scan(ctx, &ids)
	if err != nil {
		return nil, fmt.Errorf("local: reading open children of ticket %d: %w", n, err)
	}
	out := make([]ident.TicketID, len(ids))
	for i, id := range ids {
		out[i] = s.ticketID(id)
	}
	return out, nil
}

func encodeWorkflowCtx(c tickets.WorkflowCtx) string {
	c.OpenChildren = nil
	data, _ := json.Marshal(c)
	return string(data)
}

func decodeWorkflowCtx(raw string) (tickets.WorkflowCtx, error) {
	var c tickets.WorkflowCtx
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		return c, fmt.Errorf("local: decoding workflow context: %w", err)
	}
	c.OpenChildren = nil
	return c, nil
}

func decodeEffects(raw string) ([]tickets.Effect, error) {
	if raw == "" {
		return nil, nil
	}
	var effects []tickets.Effect
	if err := json.Unmarshal([]byte(raw), &effects); err != nil {
		return nil, fmt.Errorf("local: decoding workflow effects: %w", err)
	}
	return effects, nil
}
