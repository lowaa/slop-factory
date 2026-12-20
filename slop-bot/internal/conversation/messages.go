package conversation

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex"
)

// ArtifactRef identifies one immutable artifact.Revision by ID.
type ArtifactRef = harness.FileRef

type Send struct {
	Action    string
	TurnID    int64
	RequestID string
	Role      string
	Body      string
	Artifacts []ArtifactRef
}

func (m *Send) valid() bool {
	switch m.Role {
	case "user", "assistant", "system", "tool":
	default:
		return false
	}
	if !validText(m.RequestID) || strings.TrimSpace(m.RequestID) == "" || !validText(m.Body) {
		return false
	}
	for _, a := range m.Artifacts {
		if uuid.Validate(a.RevisionID) != nil {
			return false
		}
	}
	return len(m.Artifacts) > 0 || strings.TrimSpace(m.Body) != ""
}

type Message struct {
	Action                string
	TurnID                int64
	ID, ConversationID    int64
	RequestID, Role, Body string
	Artifacts             []ArtifactRef `bun:",type:json"`
	SentAt                int64
}

// Append returns the original committed message on retry. Only a new
// insert advances activity, even if the caller lost the first response.
func (s *Service) Append(ctx context.Context, id int64, m *Send) (*Message, bool, error) {
	return s.appendMessage(ctx, id, m, nil)
}

func (s *Service) appendMessage(ctx context.Context, id int64, m *Send, claim *Conversation) (message *Message, inserted bool, err error) {
	if !m.valid() {
		return nil, false, ErrInvalid
	}
	var row Message
	err = s.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		found, err := lookup(ctx, tx, id, m, &row)
		if err != nil || found {
			return err
		}
		tx.AfterCommit(s.Changes.Notify)
		if err := claimTurn(ctx, tx, claim); err != nil {
			return err
		}
		inserted = true
		at := s.clock.Now().UnixNano()
		found, err = sqlitex.ScanOne(ctx, tx.NewRaw("UPDATE conversations SET activity=max(activity,?) WHERE id=? RETURNING id", at, id), &id)
		if err != nil {
			return err
		}
		if !found {
			return ErrMissing
		}
		refs, err := json.Marshal(append([]ArtifactRef{}, m.Artifacts...))
		if err != nil {
			return err
		}
		return tx.NewRaw(`INSERT INTO messages(conversation_id,request_id,role,body,artifacts,sent_at,action,turn_id)
             VALUES(?,?,?,?,?,?,?,?) RETURNING *`, id, m.RequestID, m.Role, m.Body, string(refs), at, m.Action, m.TurnID).Scan(ctx, &row)
	})
	if err != nil {
		return nil, false, err
	}
	return &row, inserted, nil
}

const MaxPage = 100

// History walks backwards from the newest message. Each page is in
// reading order. Pass its first ID as before to load the preceding page.
func (s *Service) History(ctx context.Context, id, before int64, limit int) ([]Message, error) {
	if before < 0 || limit < 1 || limit > MaxPage {
		return nil, ErrInvalid
	}
	return history(ctx, s.db.Reader(), id, before, limit)
}

func history(ctx context.Context, q sqlitex.Q, id, before int64, limit int) ([]Message, error) {
	rows := []Message{}
	query := q.NewSelect().Table("messages").Where("conversation_id=?", id)
	if before > 0 {
		query = query.Where("id < ?", before)
	}
	err := query.Order("id DESC").Limit(int64(limit)).Scan(ctx, &rows)
	slices.Reverse(rows)
	return rows, err
}

func lookup(ctx context.Context, q sqlitex.Q, id int64, m *Send, row *Message) (bool, error) {
	found, err := sqlitex.ScanOne(ctx, q.NewRaw("SELECT * FROM messages WHERE conversation_id=? AND request_id=?", id, m.RequestID), row)
	if found && (row.Role != m.Role || row.Body != m.Body || row.Action != m.Action || row.TurnID != m.TurnID || !slices.EqualFunc(row.Artifacts, m.Artifacts, sameFile)) {
		return false, ErrConflict
	}
	return found, err
}

// The colon keeps failure notices outside the browser request ID namespace.
// Keep the original steer immutable so a retry never resends it.
func steerFailureKey(m *Send) string { return "steer-failed:" + m.RequestID }

func (s *Service) RecordSteerFailure(ctx context.Context, id int64, m *Send) error {
	_, _, err := s.Append(ctx, id, &Send{
		RequestID: steerFailureKey(m), Role: "system", TurnID: m.TurnID,
		Body: "Steer delivery failed. Check the current turn before sending a new request.",
	})
	return err
}

// Receipt also works while another turn is running or the driver is gone.
func (s *Service) Receipt(ctx context.Context, id int64, m *Send) (int64, error) {
	var row Message
	q := s.db.Reader()
	found, err := lookup(ctx, q, id, m, &row)
	if err != nil || !found || m.Action != "steer" {
		return row.ID, err
	}
	var failed bool
	err = q.NewRaw("SELECT EXISTS(SELECT 1 FROM messages WHERE conversation_id=? AND request_id=?)", id, steerFailureKey(m)).Scan(ctx, &failed)
	if err == nil && failed {
		return 0, ErrUnavailable
	}
	return row.ID, err
}

var ErrCursor = errors.New("conversation: expired cursor")

func checkCursor(ctx context.Context, q sqlitex.Q, id, pos int64) error {
	if pos == 0 {
		return nil
	}
	var found bool
	err := q.NewRaw("SELECT EXISTS(SELECT 1 FROM messages WHERE conversation_id=? AND id=?)", id, pos).Scan(ctx, &found)
	if err == nil && !found {
		return ErrCursor
	}
	return err
}

const BatchSize = 32

type Snapshot struct {
	Chat     *Conversation
	Messages []Message
	Older    int64
}

// Snapshot reads the live flag and messages in one transaction. Otherwise
// a prompt committed between reads could appear in an idle conversation.
// A zero history limit selects a forward stream batch after the cursor.
func (s *Service) Snapshot(ctx context.Context, id, pos int64, limit int) (*Snapshot, error) {
	if limit < 0 || limit > MaxPage {
		return nil, ErrInvalid
	}
	out := &Snapshot{}
	err := s.db.Read(ctx, func(ctx context.Context, q sqlitex.Q) error {
		var err error
		out.Chat, err = get(ctx, q, id)
		if err != nil {
			return err
		}
		if err = checkCursor(ctx, q, id, pos); err != nil {
			return err
		}
		if limit == 0 {
			return q.NewRaw("SELECT * FROM messages WHERE conversation_id=? AND id>? ORDER BY id LIMIT ?", id, pos, BatchSize).Scan(ctx, &out.Messages)
		}
		out.Messages, err = history(ctx, q, id, pos, limit+1)
		if len(out.Messages) > limit {
			out.Messages = out.Messages[1:]
			out.Older = out.Messages[0].ID
		}
		return err
	})
	return out, err
}

// A retry may reach a different driver. Only the scoped ID is caller input.
func sameFile(x, y ArtifactRef) bool { return x.Ticket == y.Ticket && x.RevisionID == y.RevisionID }
