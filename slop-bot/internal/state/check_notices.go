package state

import (
	"context"
	"fmt"

	"github.com/uptrace/bun"

	clock "github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
)

// CheckNotices records which failed check runs have already been notified,
// keyed by pull request, commit, check and run id. It is durable so a webhook
// and a poll, or two deliveries of the same run, notify once; a re-run of
// the check on the same commit is a new run id and notifies again.
type CheckNotices struct {
	db    *sqlitex.DB
	clock clock.Clock
}

type checkNoticeRow struct {
	bun.BaseModel `bun:"table:check_notices"`

	ReviewURL  string `bun:"review_url,pk"`
	Head       string `bun:"head,pk"`
	CheckName  string `bun:"check_name,pk"`
	RunID      string `bun:"run_id,pk"`
	NotifiedAt int64  `bun:"notified_at"`
}

// Claim records that (reviewURL, head, check, runID) is being notified. It
// returns true for the first caller and false when a notification is already
// on record. An empty runID dedupes by check name alone.
func (c *CheckNotices) Claim(ctx context.Context, reviewURL, head, check, runID string) (bool, error) {
	if head == "" || check == "" {
		return false, fmt.Errorf("state: claiming a check notice needs a commit and a check")
	}
	var claimed bool
	err := c.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		row := &checkNoticeRow{ReviewURL: reviewURL, Head: head, CheckName: check, RunID: runID, NotifiedAt: ms.Encode(c.clock.Now())}
		res, err := tx.NewInsert().Model(row).On("CONFLICT DO NOTHING").Exec(ctx)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		claimed = n > 0
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("state: claiming check notice %s %s %s %s: %w", reviewURL, head, check, runID, err)
	}
	return claimed, nil
}

// Release forgets a claimed notification, so a failed delivery can be tried
// again rather than disappearing.
func (c *CheckNotices) Release(ctx context.Context, reviewURL, head, check, runID string) error {
	err := c.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		_, err := tx.NewDelete().Model((*checkNoticeRow)(nil)).
			Where("review_url = ? AND head = ? AND check_name = ? AND run_id = ?", reviewURL, head, check, runID).Exec(ctx)
		return err
	})
	if err != nil {
		return fmt.Errorf("state: releasing check notice %s %s %s %s: %w", reviewURL, head, check, runID, err)
	}
	return nil
}
