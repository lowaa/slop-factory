package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/uptrace/bun"

	clock "github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
)

// Workflow journal states.
const (
	// WorkflowPending is a change slop-bot recorded before asking ticketing;
	// it is sent (again) with the same request id on resume.
	WorkflowPending = "pending"
	// WorkflowEffects is a change ticketing accepted whose effects and
	// message still need applying.
	WorkflowEffects = "effects"
	// WorkflowWaiting is a change ticketing refused only because the ticket
	// is in discussion; it is retried when the discussion is resolved.
	WorkflowWaiting = "waiting"
)

// WorkflowJournalEntry is one durable workflow transition slop-bot owes:
// either the ticketing call itself, or the effects/messages after it.
type WorkflowJournalEntry struct {
	RequestID string
	TicketID  ident.TicketID
	// Principal and Change are opaque to state: the JSON principal and the
	// encoded workflow change, decoded by teamflow.
	Principal string
	Change    string
	State     string
	Effects   []string
	Applied   int
	// WaitReason says why ticketing held the change (the discussion refusal).
	WaitReason string
	// Meta is opaque JSON teamflow keeps with the entry (for example the
	// epic's open children when a cancel was requested).
	Meta      json.RawMessage
	CreatedAt time.Time
	UpdatedAt time.Time
}

type workflowJournalRow struct {
	bun.BaseModel `bun:"table:workflow_journal"`

	RequestID  string `bun:"request_id,pk"`
	TicketID   string `bun:"ticket_id"`
	Principal  string `bun:"principal"`
	Change     string `bun:"change"`
	State      string `bun:"state"`
	Effects    string `bun:"effects"`
	Applied    int    `bun:"applied"`
	WaitReason string `bun:"wait_reason"`
	Meta       string `bun:"meta"`
	CreatedAt  int64  `bun:"created_at"`
	UpdatedAt  int64  `bun:"updated_at"`
}

// WorkflowJournal is the durable record of workflow changes slop-bot still
// owes: the pending ticketing call, its effects and its hand-over message.
type WorkflowJournal struct {
	db    *sqlitex.DB
	clock clock.Clock
}

func (r *workflowJournalRow) entry() (*WorkflowJournalEntry, error) {
	var effects []string
	if r.Effects != "" {
		if err := json.Unmarshal([]byte(r.Effects), &effects); err != nil {
			return nil, fmt.Errorf("state: decoding workflow journal effects: %w", err)
		}
	}
	meta := json.RawMessage(r.Meta)
	if len(meta) == 0 {
		meta = json.RawMessage("{}")
	}
	return &WorkflowJournalEntry{
		RequestID: r.RequestID, TicketID: ident.TicketID(r.TicketID),
		Principal: r.Principal, Change: r.Change, State: r.State,
		Effects: effects, Applied: r.Applied, WaitReason: r.WaitReason,
		Meta: meta, CreatedAt: ms.Decode(r.CreatedAt).UTC(), UpdatedAt: ms.Decode(r.UpdatedAt).UTC(),
	}, nil
}

// Put records a new journal entry.
func (j *WorkflowJournal) Put(ctx context.Context, e *WorkflowJournalEntry) error {
	if e == nil || e.RequestID == "" || e.TicketID == "" {
		return errors.New("state: a workflow journal entry needs a request id and ticket")
	}
	if e.State == "" {
		e.State = WorkflowPending
	}
	effects, err := json.Marshal(e.Effects)
	if err != nil {
		return fmt.Errorf("state: encoding workflow journal effects: %w", err)
	}
	meta := e.Meta
	if len(meta) == 0 {
		meta = json.RawMessage("{}")
	}
	if !json.Valid(meta) {
		return errors.New("state: a workflow journal meta must be valid JSON")
	}
	now := j.clock.Now()
	if e.CreatedAt.IsZero() {
		e.CreatedAt = now
	}
	e.UpdatedAt = now
	row := &workflowJournalRow{
		RequestID: e.RequestID, TicketID: string(e.TicketID), Principal: e.Principal,
		Change: e.Change, State: e.State, Effects: string(effects), Applied: e.Applied,
		WaitReason: e.WaitReason, Meta: string(meta),
		CreatedAt: ms.Encode(e.CreatedAt), UpdatedAt: ms.Encode(e.UpdatedAt),
	}
	err = j.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		_, err := tx.NewInsert().Model(row).Exec(ctx)
		return err
	})
	if err != nil {
		return fmt.Errorf("state: recording workflow journal entry %s: %w", e.RequestID, err)
	}
	return nil
}

// Save updates an existing journal entry.
func (j *WorkflowJournal) Save(ctx context.Context, e *WorkflowJournalEntry) error {
	if e == nil || e.RequestID == "" {
		return errors.New("state: saving a workflow journal entry needs a request id")
	}
	effects, err := json.Marshal(e.Effects)
	if err != nil {
		return fmt.Errorf("state: encoding workflow journal effects: %w", err)
	}
	meta := e.Meta
	if len(meta) == 0 {
		meta = json.RawMessage("{}")
	}
	now := j.clock.Now()
	e.UpdatedAt = now
	row := &workflowJournalRow{
		RequestID: e.RequestID, TicketID: string(e.TicketID), Principal: e.Principal,
		Change: e.Change, State: e.State, Effects: string(effects), Applied: e.Applied,
		WaitReason: e.WaitReason, Meta: string(meta),
		CreatedAt: ms.Encode(e.CreatedAt), UpdatedAt: ms.Encode(now),
	}
	err = j.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		res, err := tx.NewUpdate().Model(row).WherePK().Exec(ctx)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("state: saving workflow journal entry %s: %w", e.RequestID, err)
	}
	return nil
}

// Delete forgets a journal entry once its effects are applied.
func (j *WorkflowJournal) Delete(ctx context.Context, requestID string) error {
	err := j.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		_, err := tx.NewDelete().Model((*workflowJournalRow)(nil)).Where("request_id = ?", requestID).Exec(ctx)
		return err
	})
	if err != nil {
		return fmt.Errorf("state: deleting workflow journal entry %s: %w", requestID, err)
	}
	return nil
}

// Get returns a journal entry, or ErrNotFound.
func (j *WorkflowJournal) Get(ctx context.Context, requestID string) (*WorkflowJournalEntry, error) {
	var row workflowJournalRow
	found, err := sqlitex.ScanOne(ctx, j.db.Reader().NewSelect().Model(&row).Where("request_id = ?", requestID))
	if err != nil {
		return nil, fmt.Errorf("state: reading workflow journal entry %s: %w", requestID, err)
	}
	if !found {
		return nil, ErrNotFound
	}
	return row.entry()
}

// List returns every pending journal entry, oldest first.
func (j *WorkflowJournal) List(ctx context.Context) ([]*WorkflowJournalEntry, error) {
	var rows []workflowJournalRow
	if err := j.db.Reader().NewSelect().Model(&rows).OrderExpr("created_at ASC, rowid ASC").Scan(ctx); err != nil {
		return nil, fmt.Errorf("state: listing workflow journal entries: %w", err)
	}
	out := make([]*WorkflowJournalEntry, 0, len(rows))
	for i := range rows {
		e, err := rows[i].entry()
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, nil
}

// ForTicket returns the journal entries for ticket, oldest first.
func (j *WorkflowJournal) ForTicket(ctx context.Context, ticket ident.TicketID) ([]*WorkflowJournalEntry, error) {
	var rows []workflowJournalRow
	if err := j.db.Reader().NewSelect().Model(&rows).Where("ticket_id = ?", string(ticket)).OrderExpr("created_at ASC, rowid ASC").Scan(ctx); err != nil {
		return nil, fmt.Errorf("state: listing workflow journal entries for ticket %s: %w", ticket, err)
	}
	out := make([]*WorkflowJournalEntry, 0, len(rows))
	for i := range rows {
		e, err := rows[i].entry()
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, nil
}

// LegacyRows counts the old slop-bot workflow rows in state.db.
// Those rows predate the chart living in ticketing: slop-bot refuses to
// start the workflow while any remain rather than silently ignoring them.
func (j *WorkflowJournal) LegacyRows(ctx context.Context) (int, error) {
	ids, err := j.LegacyTicketIDs(ctx)
	return len(ids), err
}

// LegacyTicketIDs lists the tickets with unfinished old slop-bot workflow
// rows in state.db.
func (j *WorkflowJournal) LegacyTicketIDs(ctx context.Context) ([]ident.TicketID, error) {
	return legacyTicketIDs(ctx, j.db.Reader())
}

// LegacyWorkflowTicketIDs lists the tickets with unfinished old slop-bot
// workflow rows in state.db at path, without creating or migrating the file.
// It is for the check before migrations: refusing to start must leave the
// database as the previous binary left it.
func LegacyWorkflowTicketIDs(ctx context.Context, path string) ([]ident.TicketID, error) {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, fmt.Errorf("state: inspecting %s for old workflow rows: %w", path, err)
	}
	var ids []ident.TicketID
	err := sqlitex.ReadFile(ctx, path, func(ctx context.Context, q sqlitex.Q) error {
		var err error
		ids, err = legacyTicketIDs(ctx, q)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("state: inspecting %s for old workflow rows: %w", path, err)
	}
	return ids, nil
}

func legacyTicketIDs(ctx context.Context, q sqlitex.Q) ([]ident.TicketID, error) {
	var exists int
	if err := q.NewRaw("SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'workflow_tickets'").Scan(ctx, &exists); err != nil {
		return nil, fmt.Errorf("state: looking for the old workflow table: %w", err)
	}
	if exists == 0 {
		return nil, nil
	}
	var raw []string
	if err := q.NewRaw("SELECT ticket_id FROM workflow_tickets WHERE stage NOT IN ('done', 'cancelled') ORDER BY ticket_id").Scan(ctx, &raw); err != nil {
		return nil, fmt.Errorf("state: listing old workflow rows: %w", err)
	}
	ids := make([]ident.TicketID, 0, len(raw))
	for _, id := range raw {
		ids = append(ids, ident.TicketID(id))
	}
	return ids, nil
}

// LegacyWorkflowError is the refusal when old workflow rows still belong to
// live tickets and the workflow is enabled: it names the safe steps to clear
// them.
func LegacyWorkflowError(n int, path string) error {
	if path == "" {
		path = "state.db"
	}
	return fmt.Errorf("slop-bot: %s has %d unfinished old workflow row(s) in workflow_tickets; this version does not migrate or read the old workflow, so it refuses to start the workflow while they remain. Stay on the old binary, run `slop-bot cordon`, and let in-flight tickets finish or cancel unwanted ones. When `SELECT count(*) FROM workflow_tickets WHERE stage NOT IN ('done','cancelled')` is 0, stop the service, copy state.db and tickets.db while stopped, then upgrade. Dropping rows to clear this check does not restart those tickets as epics; in-progress tickets carry on outside the workflow", path, n)
}
