package local

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/uptrace/bun"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

type workflowRow struct {
	bun.BaseModel `bun:"table:workflows"`

	TicketID           int64  `bun:"ticket_id,pk"`
	Kind               string `bun:"kind,notnull"`
	Stage              string `bun:"stage,notnull"`
	ParentID           string `bun:"parent_id,notnull"`
	EpicID             string `bun:"epic_id,notnull"`
	Ctx                string `bun:"ctx,notnull"`
	DeliveredMessageID int64  `bun:"delivered_message_id,notnull"`
	AppliedEffects     string `bun:"applied_effects,notnull"`
	CreatedAt          int64  `bun:"created_at,notnull"`
	UpdatedAt          int64  `bun:"updated_at,notnull"`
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

// ListWorkflows returns the workflow rows, unfinished ones unless
// includeFinished is set.
func (s *System) ListWorkflows(ctx context.Context, includeFinished bool) ([]*tickets.Workflow, error) {
	var out []*tickets.Workflow
	err := s.read(ctx, func(ctx context.Context, q sqlitex.Q) error {
		var ids []int64
		query := `SELECT ticket_id FROM workflows WHERE stage NOT IN ('done', 'cancelled') ORDER BY ticket_id`
		if includeFinished {
			query = `SELECT ticket_id FROM workflows ORDER BY ticket_id`
		}
		if err := q.NewRaw(query).Scan(ctx, &ids); err != nil {
			return fmt.Errorf("local: listing workflow rows: %w", err)
		}
		for _, n := range ids {
			wf, err := s.loadWorkflow(ctx, q, n)
			if err != nil {
				return err
			}
			out = append(out, wf)
		}
		return nil
	})
	return out, err
}

// EnsureWorkflow implements tickets.TicketingSystem. Only the user creates
// a workflow, and it always starts at the first stage with only the lead and
// links recorded; a later stage/context is an import (ImportWorkflow).
func (s *System) EnsureWorkflow(ctx context.Context, by ident.Principal, w *tickets.Workflow) (*tickets.Workflow, error) {
	if err := tickets.CheckWorkflowUser(by, "create"); err != nil {
		return nil, err
	}
	clean, err := tickets.PrepareNewWorkflow(w)
	if err != nil {
		return nil, err
	}
	return s.writeWorkflow(ctx, by, "ensure", clean)
}

// ImportWorkflow implements tickets.TicketingSystem: it inserts a workflow
// at any stage with its recorded context, for migrations only. Only the user
// may call it, and it never overwrites an existing row or moves the ticket's
// own status.
func (s *System) ImportWorkflow(ctx context.Context, by ident.Principal, w *tickets.Workflow) (*tickets.Workflow, error) {
	if err := tickets.CheckWorkflowUser(by, "import"); err != nil {
		return nil, err
	}
	if err := tickets.CheckWorkflow(w); err != nil {
		return nil, err
	}
	return s.writeWorkflow(ctx, by, "import", w)
}

func (s *System) writeWorkflow(ctx context.Context, by ident.Principal, op string, w *tickets.Workflow) (*tickets.Workflow, error) {
	var out *tickets.Workflow
	err := s.write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		a, err := s.actorFor(ctx, tx, by)
		if err != nil {
			return err
		}
		d, err := s.writeWorkflowOnce(ctx, tx, a, op, w)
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

func (s *System) writeWorkflowOnce(ctx context.Context, tx *sqlitex.Tx, a *actor, op string, w *tickets.Workflow) (*done, error) {
	return s.once(ctx, tx, []any{"workflow", op, w}, func() (*done, error) {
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
		if err := s.event(ctx, tx, a, tickets.EventWorkflow, n); err != nil {
			return nil, err
		}
		return &done{TicketID: n, Changed: true}, nil
	})
}

type workflowStatusSync struct {
	tx       *sqlitex.Tx
	a        *actor
	by       ident.Principal
	n        int64
	parent   ident.TicketID
	oldStage tickets.Stage
	newStage tickets.Stage
	event    tickets.WorkflowEvent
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
		DeliveredMessageID: w.DeliveredMessageID, AppliedEffects: encodeAppliedEffects(tickets.MergeWorkflowEffects(nil, w.AppliedEffects)),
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
		d, err := s.changeWorkflowOnce(ctx, tx, by, id, n, change)
		if err != nil {
			return err
		}
		wf, err := s.loadWorkflow(ctx, tx, d.TicketID)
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

func (s *System) changeWorkflowOnce(ctx context.Context, tx *sqlitex.Tx, by ident.Principal, id ident.TicketID, n int64, change *tickets.WorkflowChange) (*done, error) {
	a, err := s.actorFor(ctx, tx, by)
	if err != nil {
		return nil, err
	}
	return s.once(ctx, tx, []any{"change-workflow", by, id, change}, func() (*done, error) {
		return s.applyWorkflowChange(ctx, tx, workflowChangeOp{a: a, by: by, id: id, n: n, change: change})
	})
}

type workflowChangeOp struct {
	a      *actor
	by     ident.Principal
	id     ident.TicketID
	n      int64
	change *tickets.WorkflowChange
}

func (s *System) applyWorkflowChange(ctx context.Context, tx *sqlitex.Tx, op workflowChangeOp) (*done, error) {
	wf, err := s.loadWorkflow(ctx, tx, op.n)
	if err != nil {
		return nil, err
	}
	if err := tickets.CheckWorkflowCaller(op.by, op.id, tickets.WorkflowParent(wf), wf.Ctx.Lead, op.change.Event); err != nil {
		return nil, err
	}
	effects, err := s.changeWorkflow(ctx, tx, op.a, op.by, op.n, op.change)
	if err != nil {
		return nil, err
	}
	encoded, err := encodeWorkflowEffects(effects)
	if err != nil {
		return nil, fmt.Errorf("local: encoding workflow effects for ticket %d: %w", op.n, err)
	}
	return &done{TicketID: op.n, Changed: true, Effects: encoded}, nil
}

func encodeWorkflowEffects(v any) (string, error) {
	encoded, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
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
	if err := s.syncWorkflowStatus(ctx, workflowStatusSync{
		tx: tx, a: a, by: by, n: n, parent: tickets.WorkflowParent(wf),
		oldStage: wf.Stage, newStage: step.Stage, event: change.Event,
	}); err != nil {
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

// syncWorkflowStatus moves the ticket's status when the workflow stage
// changes in a way the ticket status needs, inside the same transaction with
// the ticket's usual event and blocker updates.
func (s *System) syncWorkflowStatus(ctx context.Context, w workflowStatusSync) error {
	cur, err := s.loadTicket(ctx, w.tx, w.n, false)
	if err != nil {
		return err
	}
	next, changed, err := tickets.PlanWorkflowStatus(cur, w.oldStage, w.newStage, w.event)
	if err != nil {
		return err
	}
	if changed {
		if err := s.writeChange(ctx, w.tx, w.a, w.n, cur, next); err != nil {
			return err
		}
	}
	cancel, ok := w.event.(tickets.WorkflowCancel)
	if !ok {
		return nil
	}
	ids, err := s.cancelledWith(ctx, w.tx, w.n, cancel.WithChildren)
	if err != nil {
		return err
	}
	return s.settleDependents(ctx, w.tx, w.a, &cancelled{ids: ids, decision: cancel.Dependents, decided: !changed})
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
	applied, err := decodeAppliedEffects(row.AppliedEffects)
	if err != nil {
		return nil, err
	}
	return &tickets.Workflow{
		Ticket: s.ticketID(n), Stage: tickets.Stage(row.Stage), Ctx: ctxValue,
		Parent: ident.TicketID(row.ParentID), Epic: ident.TicketID(row.EpicID),
		Messages: messages, DeliveredMessageID: row.DeliveredMessageID, AppliedEffects: applied,
		CreatedAt: sqlitex.Nanos.Decode(row.CreatedAt), UpdatedAt: sqlitex.Nanos.Decode(row.UpdatedAt),
	}, nil
}

type progressAttempt struct {
	ctx      context.Context
	tx       *sqlitex.Tx
	n        int64
	machine  ident.MachineID
	by       ident.Principal
	cur      *tickets.Ticket
	progress *tickets.WorkflowProgress
	check    func(ident.Principal, *tickets.Ticket, ident.MachineID, *tickets.WorkflowProgress) error
}

func (s *System) parentAllowsDelivery(p progressAttempt) (bool, error) {
	if p.progress == nil || p.progress.DeliveredMessageID <= 0 || len(p.progress.AppliedEffects) > 0 {
		return false, nil
	}
	wf, err := s.loadWorkflow(p.ctx, p.tx, p.n)
	if err != nil {
		return false, nil
	}
	parent := tickets.WorkflowParent(wf)
	if parent == "" {
		return false, nil
	}
	pn, _ := s.parseID(parent)
	var claimed string
	_ = p.tx.NewRaw("SELECT COALESCE(claimed_by, '') FROM tickets WHERE id = ?", pn).Scan(p.ctx, &claimed)
	if claimed == "" || claimed != string(p.machine) {
		return false, nil
	}
	return tickets.CheckWorkflowProgressFromParent(p.by, p.cur, p.progress) == nil, nil
}

func (s *System) checkProgress(p progressAttempt) error {
	err := p.check(p.by, p.cur, p.machine, p.progress)
	if err == nil {
		return nil
	}
	if !errors.Is(err, tickets.ErrClaimed) {
		return err
	}
	allowed, _ := s.parentAllowsDelivery(p)
	if allowed {
		return nil
	}
	return err
}

// RecordWorkflowProgress implements tickets.TicketingSystem. It advances the
// delivered message id monotonically and unions applied effects, so a repeat
// or an out-of-order update leaves the row at least where it was.
func (s *System) RecordWorkflowProgress(ctx context.Context, by ident.Principal, id ident.TicketID, machine ident.MachineID, progress *tickets.WorkflowProgress) (*tickets.Workflow, error) {
	var out *tickets.Workflow
	err := s.withTicketTx(ctx, by, id, func(ctx context.Context, tx *sqlitex.Tx, _ *actor, n int64, cur *tickets.Ticket) error {
		check := tickets.CheckLocalWorkflowProgress
		if s.call != nil {
			check = tickets.CheckWorkflowProgress
		}
		attempt := progressAttempt{ctx: ctx, tx: tx, n: n, machine: machine, by: by, cur: cur, progress: progress, check: check}
		if err := s.checkProgress(attempt); err != nil {
			return err
		}
		if _, err := s.once(ctx, tx, []any{"workflow-progress", id, machine, by, progress}, func() (*done, error) {
			wf, err := s.loadWorkflow(ctx, tx, n)
			if err != nil {
				return nil, err
			}
			delivered := max(wf.DeliveredMessageID, progress.DeliveredMessageID)
			applied := tickets.MergeWorkflowEffects(wf.AppliedEffects, progress.AppliedEffects)
			if delivered != wf.DeliveredMessageID || !slices.Equal(wf.AppliedEffects, applied) {
				if _, err := tx.NewRaw("UPDATE workflows SET delivered_message_id = ?, applied_effects = ? WHERE ticket_id = ?",
					delivered, encodeAppliedEffects(applied), n).Exec(ctx); err != nil {
					return nil, fmt.Errorf("local: recording workflow progress for ticket %d: %w", n, err)
				}
			}
			return &done{TicketID: n}, nil
		}); err != nil {
			return err
		}
		var loadErr error
		out, loadErr = s.loadWorkflow(ctx, tx, n)
		return loadErr
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func encodeAppliedEffects(effects []string) string {
	if effects == nil {
		effects = []string{}
	}
	encoded, _ := json.Marshal(effects) // a []string always encodes
	return string(encoded)
}

func decodeAppliedEffects(raw string) ([]string, error) {
	var effects []string
	if err := json.Unmarshal([]byte(raw), &effects); err != nil {
		return nil, fmt.Errorf("local: decoding workflow applied effects: %w", err)
	}
	if effects == nil {
		effects = []string{}
	}
	return effects, nil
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
