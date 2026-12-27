package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/uptrace/bun"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
)

// Permission is a harness's request, mid-turn, to run one tool call: what a
// permission ask puts to the user. The answer goes to the request by its
// harness id, so it can't reach another.
type Permission struct {
	RequestID string          `json:"request_id"`
	Tool      string          `json:"tool"`
	Input     json.RawMessage `json:"input"`
	Cwd       string          `json:"cwd"`
	Reason    string          `json:"reason,omitempty"`
}

// ErrNoAsk is an ask id that names no ask.
var ErrNoAsk = errors.New("state: no such ask")

func encodePermission(p *Permission) (*string, error) {
	if p == nil {
		return nil, nil
	}
	if p.RequestID == "" {
		return nil, errors.New("state: a permission ask needs its request's id")
	}
	b, err := json.Marshal(p)
	if err != nil {
		return nil, fmt.Errorf("state: encoding a permission request: %w", err)
	}
	s := string(b)
	return &s, nil
}

// GetAsk returns ask id, open or closed: ErrNoAsk if there is none.
func (m *Messages) GetAsk(ctx context.Context, id int64) (*Ask, error) {
	out, err := scanAsks(ctx, anyAskSelect(m.db.Reader()).Where("m.id = ?", id))
	if err != nil {
		return nil, fmt.Errorf("state: reading ask %d: %w", id, err)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: %d", ErrNoAsk, id)
	}
	return out[0], nil
}

// OpenPermissionAsk returns agent's open ask for its harness's request
// requestID: ErrNoAsk if there is none.
func (m *Messages) OpenPermissionAsk(ctx context.Context, agent ident.AgentID, requestID string) (*Ask, error) {
	out, err := scanAsks(ctx, askSelect(m.db.Reader()).
		Where("m.sender = ?", string(AgentParty(agent))).
		Where("a.permission IS NOT NULL").Where("json_extract(a.permission, '$.request_id') = ?", requestID))
	if err != nil {
		return nil, fmt.Errorf("state: finding agent %s's ask for request %s: %w", agent, requestID, err)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: agent %s has no open ask for request %s", ErrNoAsk, agent, requestID)
	}
	return out[0], nil
}

// ClosePermissionAsk closes the open permission ask id, as note says. It
// reports false, changing nothing, when it is already closed: each closes
// once.
func (m *Messages) ClosePermissionAsk(ctx context.Context, id int64, note string) (bool, error) {
	closed := false
	err := m.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		res, err := tx.NewUpdate().Table("asks").
			Set("closed_at = ?", ms.Encode(m.clock.Now())).Set("closed_note = ?", note).
			Where("message_id = ?", id).Where("closed_at IS NULL").Where("permission IS NOT NULL").
			Exec(ctx)
		if err != nil {
			return fmt.Errorf("state: closing permission ask %d: %w", id, err)
		}
		n, err := res.RowsAffected()
		closed = n > 0
		return err
	})
	return closed, err
}

// AnswerPermissionAsk closes permission ask id with the user's answer to it,
// as note says. The harness that took the answer says too that the request is
// over, and may be heard first: an ask closed already keeps its time, and has
// this note in place of the one it was closed with.
func (m *Messages) AnswerPermissionAsk(ctx context.Context, id int64, note string) error {
	return m.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		_, err := tx.NewUpdate().Table("asks").
			Set("closed_at = COALESCE(closed_at, ?)", ms.Encode(m.clock.Now())).Set("closed_note = ?", note).
			Where("message_id = ?", id).Where("permission IS NOT NULL").
			Exec(ctx)
		if err != nil {
			return fmt.Errorf("state: recording the answer to permission ask %d: %w", id, err)
		}
		return nil
	})
}

// ClosePermissionAsksOf closes every permission ask agent has open, as
// note says, but those for the requests keep: its session went, and their
// requests with it, or (keep) a session taken back has only those still
// pending. It returns how many it closed.
func (m *Messages) ClosePermissionAsksOf(ctx context.Context, agent ident.AgentID, note string, keep ...string) (int64, error) {
	var n int64
	err := m.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		q := tx.NewUpdate().Table("asks").
			Set("closed_at = ?", ms.Encode(m.clock.Now())).Set("closed_note = ?", note).
			Where("closed_at IS NULL").Where("permission IS NOT NULL").
			Where("message_id IN (SELECT id FROM messages WHERE sender = ? AND kind = ?)", string(AgentParty(agent)), string(KindAsk))
		if len(keep) > 0 {
			q = q.Where("json_extract(permission, '$.request_id') NOT IN (?)", bun.List(keep))
		}
		res, err := q.Exec(ctx)
		if err != nil {
			return fmt.Errorf("state: closing agent %s's permission asks: %w", agent, err)
		}
		n, err = res.RowsAffected()
		return err
	})
	return n, err
}
