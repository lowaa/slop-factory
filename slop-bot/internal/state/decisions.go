package state

import (
	"bytes"
	"context"
	"errors"
	"time"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/uptrace/bun"
)

type Decision struct {
	bun.BaseModel `bun:"table:decision_receipts"`
	RequestID     string `bun:"request_id,pk"`
	Digest        []byte
	Outcome       string
	CreatedAt     int64
	TicketID      string
	AgentID       string
}

var ErrUnconfirmed = errors.New("decision awaiting confirmation")

// BeginDecision reserves the request before contacting a harness or ticket backend. If the process
// dies between the external effect and confirmation, never guess or resend.
func (m *Messages) BeginDecision(ctx context.Context, d *Decision) (bool, error) {
	var prior Decision
	err := m.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		found, err := sqlitex.ScanOne(ctx, tx.NewSelect().Model(&prior).Where("request_id = ?", d.RequestID))
		if err != nil {
			return err
		}
		if found {
			if prior.Outcome == "stale" || !bytes.Equal(prior.Digest, d.Digest) {
				return ErrConflict
			}
			if prior.Outcome != "confirmed" {
				return ErrUnconfirmed
			}
			return nil
		}
		if err := unusedKey(ctx, tx, "decision_receipts", d.RequestID); err != nil {
			return err
		}
		d.Outcome = "pending"
		d.CreatedAt = ms.Encode(m.clock.Now())
		if d.TicketID == "" && d.AgentID != "" {
			if _, err := sqlitex.ScanOne(ctx, tx.NewSelect().Table("agents").Column("ticket_id").Where("id = ?", d.AgentID), &d.TicketID); err != nil {
				return err
			}
		}
		_, err = tx.NewInsert().Model(d).Exec(ctx)
		return err
	})
	return prior.Outcome == "confirmed", err
}

// Ticket and inbox actions share request IDs. The caller handles replays in
// its own table and reserves a new ID in this same write transaction.
func unusedKey(ctx context.Context, tx *sqlitex.Tx, own, key string) error {
	var retired bool
	if err := tx.NewRaw("SELECT EXISTS(SELECT 1 FROM retired_requests WHERE id=?)", key).Scan(ctx, &retired); err != nil {
		return err
	}
	if retired {
		return ErrConflict
	}
	for _, table := range []string{"decision_receipts", "message_receipts", "ticket_receipts"} {
		if table == own {
			continue
		}
		n, err := tx.NewSelect().Table(table).Where("request_id = ?", key).Count(ctx)
		if err != nil {
			return err
		}
		if n > 0 {
			return ErrConflict
		}
	}
	return nil
}

func (m *Messages) FinishDecision(ctx context.Context, d *Decision, accepted bool) error {
	outcome := "stale"
	if accepted {
		outcome = "confirmed"
	}
	return m.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error { return d.finish(ctx, tx, outcome) })
}

func (d *Decision) finish(ctx context.Context, tx *sqlitex.Tx, outcome string) error {
	res, err := tx.NewUpdate().Table("decision_receipts").Set("outcome = ?", outcome).
		Where("request_id = ? AND digest = ? AND outcome = 'pending'", d.RequestID, d.Digest).Exec(ctx)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n != 1 {
		return ErrConflict
	}
	return err
}

type MergeApproval struct {
	Agent  ident.AgentID
	Ticket ident.TicketID
	// PRs are the pull requests the go-ahead is for.
	PRs     []string
	Since   time.Time
	WaitID  int64
	Receipt *Decision
}

// ApproveMerge commits the grant, go-ahead and receipt together.
func (m *Messages) ApproveMerge(ctx context.Context, a *MergeApproval, text string, check func(context.Context) error) error {
	return m.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		n, err := tx.NewSelect().Table("agents").Where("id = ? AND ticket_id = ? AND ended_at IS NULL", string(a.Agent), string(a.Ticket)).
			Where("state = ? AND state_since = ?", string(StateWaitingMerge), ms.Encode(a.Since)).
			Where("("+latestMove+") = ?", string(a.Agent), a.WaitID).Count(ctx)
		if err != nil {
			return err
		}
		if n != 1 {
			return ErrConflict
		}
		grant, err := newGrantRow(a.Ticket, UserParty, m.clock.Now(), a.PRs)
		if err != nil {
			return err
		}
		res, err := tx.NewInsert().Model(grant).On("CONFLICT (ticket_id) DO NOTHING").Exec(ctx)
		if err != nil {
			return err
		}
		rows, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if rows != 1 {
			return ErrConflict
		}
		if _, err = m.insert(ctx, tx, &NewMessage{From: UserParty, To: AgentParty(a.Agent), Body: text, Kind: KindTell}); err != nil {
			return err
		}
		if err := a.Receipt.finish(ctx, tx, "confirmed"); err != nil {
			return err
		}
		return check(ctx)
	})
}

// Millisecond timestamps can coincide across two different waits.
// History pruning may leave no move for a long-running wait.
const latestMove = "SELECT coalesce(max(id),0) FROM agent_state_changes WHERE agent_id = ?"

func (a *Agents) LatestMove(ctx context.Context, id ident.AgentID) (int64, error) {
	var seq int64
	err := a.db.Reader().NewRaw(latestMove, string(id)).Scan(ctx, &seq)
	return seq, err
}
