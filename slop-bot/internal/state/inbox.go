package state

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/uptrace/bun"
)

// UserMessage targets one agent, never whichever agent now owns a ticket.
type UserMessage struct {
	Files     []harness.FileRef
	RequestID string
	Agent     ident.AgentID
	Body      string
}

type receiptRow struct {
	bun.BaseModel `bun:"table:message_receipts"`
	RequestID     string `bun:"request_id,pk"`
	AgentID       string `bun:"agent_id"`
	AskID         int64  `bun:"ask_id"`
	BodyHash      []byte `bun:"body_hash"`
	MessageID     int64  `bun:"message_id"`
}

// QueueUserMessage queues ordinary text (askID zero) or answers just askID.
// A retry returns the original ID with no ticket to wake, even if the
// agent has since ended. A different use of that key conflicts.
func (m *Messages) QueueUserMessage(ctx context.Context, req *UserMessage, askID int64) (int64, ident.TicketID, error) {
	if strings.TrimSpace(req.RequestID) == "" || (len(req.Files) == 0 && strings.TrimSpace(req.Body) == "") {
		return 0, "", errors.New("state: a message needs a request ID and text")
	}
	receipt := req.receipt(askID)
	var ticket ident.TicketID
	err := m.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		replayed, err := receipt.replay(ctx, tx)
		if err != nil || replayed {
			return err
		}
		if err := unusedKey(ctx, tx, "message_receipts", req.RequestID); err != nil {
			return err
		}
		var agent agentRow
		found, err := sqlitex.ScanOne(ctx, tx.NewSelect().Model(&agent).Column("ticket_id").
			Where("id = ? AND ended_at IS NULL", receipt.AgentID))
		if err != nil {
			return err
		}
		if !found {
			return fmt.Errorf("%w: no live agent %s", ErrConflict, req.Agent)
		}
		ticket = ident.TicketID(agent.TicketID)
		n := req.message(ticket)
		if askID != 0 {
			if err := prepareAnswer(ctx, tx, n, askID); err != nil {
				return err
			}
		}
		msg, err := m.insert(ctx, tx, n)
		if err != nil {
			return err
		}
		return receipt.record(ctx, tx, msg)
	})
	if err != nil {
		return 0, "", fmt.Errorf("state: queueing user message: %w", err)
	}
	return receipt.MessageID, ticket, nil
}

func (r *receiptRow) record(ctx context.Context, tx *sqlitex.Tx, msg *Message) error {
	r.MessageID = msg.ID
	if r.AskID != 0 {
		if _, err := tx.NewUpdate().Table("asks").Set("closed_at = ?", ms.Encode(msg.CreatedAt)).
			Set("answer_message_id = ?", msg.ID).Where("message_id = ?", r.AskID).Exec(ctx); err != nil {
			return fmt.Errorf("state: answering question %d: %w", r.AskID, err)
		}
	}
	_, err := tx.NewInsert().Model(r).Exec(ctx)
	return err
}

func (req *UserMessage) message(ticket ident.TicketID) *NewMessage {
	n := &NewMessage{From: UserParty, To: AgentParty(req.Agent), Body: req.Body, Kind: KindTell}
	if len(req.Files) > 0 {
		n.Files = &MessageFiles{Ticket: ticket, Refs: req.Files}
	}
	return n
}

func (req *UserMessage) receipt(askID int64) *receiptRow {
	hash := sha256.Sum256([]byte(req.Body))
	digest := hash[:]
	if len(req.Files) > 0 {
		// Preserve the existing digest for text-only requests. The second
		// digest binds ordered, scoped IDs independently of driver selection.
		h := sha256.New()
		for _, ref := range req.Files {
			_, _ = fmt.Fprintf(h, "%q %q\n", ref.Ticket, ref.RevisionID)
		}
		digest = h.Sum(digest)
	}
	return &receiptRow{RequestID: req.RequestID, AgentID: string(req.Agent), AskID: askID, BodyHash: digest}
}

// FileReceipt lets the manager replay without reopening an expired file
// or depending on a worker that may have been replaced since delivery.
func (m *Messages) FileReceipt(ctx context.Context, req *UserMessage, askID int64) (int64, error) {
	r := req.receipt(askID)
	_, err := r.replay(ctx, m.db.Reader())
	return r.MessageID, err
}

func (r *receiptRow) replay(ctx context.Context, tx sqlitex.Q) (bool, error) {
	var prev receiptRow
	found, err := sqlitex.ScanOne(ctx, tx.NewSelect().Model(&prev).Where("request_id = ?", r.RequestID))
	if err != nil || !found {
		return false, err
	}
	if prev.AgentID != r.AgentID || prev.AskID != r.AskID || !bytes.Equal(prev.BodyHash, r.BodyHash) {
		return false, fmt.Errorf("%w: message request ID already used", ErrConflict)
	}
	r.MessageID = prev.MessageID
	return true, nil
}

// The worker may have asked several questions without seeing their IDs.
// Quote its question as its own text, including any embedded newlines.
func prepareAnswer(ctx context.Context, tx *sqlitex.Tx, n *NewMessage, askID int64) error {
	var question string
	found, err := sqlitex.ScanOne(ctx, tx.NewSelect().TableExpr("messages AS m").
		Join("JOIN asks AS a ON a.message_id = m.id").Column("m.body").
		Where("m.id = ? AND m.sender = ?", askID, string(n.To)).
		Where("a.closed_at IS NULL AND a.permission IS NULL"), &question)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("%w: question %d is not open for this agent", ErrConflict, askID)
	}
	n.Kind = KindAnswer
	n.Body = fmt.Sprintf("Answer to your question #%d (%q):\n%s", askID, question, n.Body)
	return nil
}

func (m *Messages) Files(ctx context.Context, id int64) ([]harness.FileRef, error) {
	var row messageRow
	err := m.db.Reader().NewSelect().Model(&row).Column("files").Where("id = ?", id).Scan(ctx)
	if err != nil || row.Files == nil {
		return nil, err
	}
	return row.Files.Refs, nil
}

// HandoverFiles excludes queued messages. Those move intact, including
// their original receipt and the exact references in the request.
func (m *Messages) HandoverFiles(ctx context.Context, agent ident.AgentID, ticket ident.TicketID, limit int) ([]harness.FileRef, error) {
	var refs []harness.FileRef
	err := m.db.Reader().NewRaw(`SELECT revision_id,ticket FROM file_references f JOIN messages m ON m.id=f.message_id
 WHERE f.agent_id=? AND f.ticket_id=? AND m.status <> 'queued'
 GROUP BY revision_id,ticket ORDER BY max(m.id) DESC, position LIMIT ?`, string(agent), string(ticket), limit).Scan(ctx, &refs)
	return refs, err
}
