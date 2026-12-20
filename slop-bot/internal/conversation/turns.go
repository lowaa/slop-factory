package conversation

import (
	"context"
	"errors"
	"reflect"
	"slices"

	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex"
)

var ErrUnavailable = errors.New("conversation: busy, archived or changed")

// BeginTurn commits the prompt and retention hold together. Replays
// return the original prompt without acquiring another hold.
func (s *Service) BeginTurn(ctx context.Context, c *Conversation, m *Send) (*Message, bool, error) {
	return s.appendMessage(ctx, c.ID, m, c)
}

// The launcher validated this snapshot outside the write transaction.
func claimTurn(ctx context.Context, tx *sqlitex.Tx, c *Conversation) error {
	if c == nil {
		return nil
	}
	var current Conversation
	ok, err := sqlitex.ScanOne(ctx, tx.NewRaw(`UPDATE conversations SET live=1
        WHERE id=? AND live=0 AND archived=0 RETURNING *`, c.ID), &current)
	if err != nil {
		return err
	}
	if !ok || current.NativeID != c.NativeID || !reflect.DeepEqual(current.Settings, c.Settings) {
		return ErrUnavailable
	}
	return nil
}

// RecoverTurns runs under the daemon instance lock before admission.
// A lost process may already have acted, so never replay its prompt.
func (s *Service) RecoverTurns(ctx context.Context) error {
	return s.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		now := s.clock.Now().UnixNano()
		_, err := tx.NewRaw(`INSERT INTO messages(conversation_id,request_id,role,body,artifacts,sent_at)
        SELECT id,lower(hex(randomblob(16))),'system','Interrupted by daemon restart. Pending follow-ups cancelled. Check for partial work before retrying.','[]',?
        FROM conversations WHERE live=1`, now).Exec(ctx)
		if err != nil {
			return err
		}
		_, err = tx.NewRaw("UPDATE conversations SET live=0, activity=max(activity,?) WHERE live=1", now).Exec(ctx)
		return err
	})
}

// Excerpt bounds both the page and each message before it leaves
// SQLite. Keep the end of a long reply, where its conclusion lives.
func (s *Service) Excerpt(ctx context.Context, id int64) ([]Message, error) {
	var rows []Message
	err := s.db.Reader().NewRaw(`SELECT role,substr(body,-4096) AS body FROM messages
        WHERE conversation_id=? ORDER BY id DESC LIMIT ?`, id, MaxPage).Scan(ctx, &rows)
	slices.Reverse(rows)
	return rows, err
}

func (s *Service) FilesSent(ctx context.Context, messageID int64) error {
	return s.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		_, err := tx.NewRaw("INSERT INTO file_sends(message_id) VALUES (?)", messageID).Exec(ctx)
		return err
	})
}

func (s *Service) RecentFiles(ctx context.Context, id int64, limit int) ([]ArtifactRef, error) {
	var refs []ArtifactRef
	err := s.db.Reader().NewRaw(`SELECT revision_id, ticket FROM file_references JOIN file_sends USING(message_id)
 WHERE conversation_id=? GROUP BY revision_id,ticket ORDER BY max(message_id) DESC, position LIMIT ?`, id, limit).Scan(ctx, &refs)
	return refs, err
}
