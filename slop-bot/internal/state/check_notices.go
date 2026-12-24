package state

import (
	"context"
	"fmt"

	"github.com/uptrace/bun"

	clock "github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
)

// CheckNotices records which failed checks have already been notified, keyed
// by pull request, commit and check name. It is durable so a webhook and a
// poll, or two deliveries of the same event, notify once.
type CheckNotices struct {
	db    *sqlitex.DB
	clock clock.Clock
}

type checkNoticeRow struct {
	bun.BaseModel `bun:"table:check_notices"`

	ReviewURL  string `bun:"review_url,pk"`
	Head       string `bun:"head,pk"`
	CheckName  string `bun:"check_name,pk"`
	NotifiedAt int64  `bun:"notified_at"`
}

// Claim records that (reviewURL, head, check) is being notified. It returns
// true for the first caller and false when a notification is already on
// record.
func (c *CheckNotices) Claim(ctx context.Context, reviewURL, head, check string) (bool, error) {
	if head == "" || check == "" {
		return false, fmt.Errorf("state: claiming a check notice needs a commit and a check")
	}
	var claimed bool
	err := c.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		row := &checkNoticeRow{ReviewURL: reviewURL, Head: head, CheckName: check, NotifiedAt: ms.Encode(c.clock.Now())}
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
		return false, fmt.Errorf("state: claiming check notice %s %s %s: %w", reviewURL, head, check, err)
	}
	return claimed, nil
}

// Release forgets a claimed notification, so a failed delivery can be tried
// again rather than disappearing.
func (c *CheckNotices) Release(ctx context.Context, reviewURL, head, check string) error {
	err := c.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		_, err := tx.NewDelete().Model((*checkNoticeRow)(nil)).
			Where("review_url = ? AND head = ? AND check_name = ?", reviewURL, head, check).Exec(ctx)
		return err
	})
	if err != nil {
		return fmt.Errorf("state: releasing check notice %s %s %s: %w", reviewURL, head, check, err)
	}
	return nil
}
