package state

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/lowaa/slop-factory/ticketing/sqlitex"
)

// keyOverridePrefix keeps the user's runtime overrides of the config's
// switches, by the config's key (the safe deletion settings), apart from
// the rest of the settings table.
const keyOverridePrefix = "override."

// SwitchOverrides is every runtime override of a config switch, by the
// config's key.
func (s *Settings) SwitchOverrides(ctx context.Context) (map[string]bool, error) {
	return s.switchOverrides(ctx, s.db.Reader())
}

func (s *Settings) switchOverrides(ctx context.Context, q sqlitex.Q) (map[string]bool, error) {
	var rows []settingRow
	if err := q.NewSelect().Model(&rows).Where("substr(key, 1, length(?)) = ?", keyOverridePrefix, keyOverridePrefix).Scan(ctx); err != nil {
		return nil, fmt.Errorf("state: reading the switch overrides: %w", err)
	}
	out := make(map[string]bool, len(rows))
	for _, r := range rows {
		v, err := strconv.ParseBool(r.Value)
		if err != nil {
			return nil, fmt.Errorf("state: setting %s is %q: %w", r.Key, r.Value, err)
		}
		out[strings.TrimPrefix(r.Key, keyOverridePrefix)] = v
	}
	return out, nil
}

// SwitchChange is one change to a switch's override.
type SwitchChange struct {
	Key string
	// Value is the new override; nil drops it.
	Value *bool
	// Check is given the overrides as they stand and as the change would
	// leave them, inside the write's transaction (see ConcurrencyChange.
	// Check): its error refuses the change, otherwise it returns the
	// events that record it.
	Check func(before, after map[string]bool) ([]*NewEvent, error)
}

// ChangeSwitch applies ch, with the events its Check returns, in one
// transaction, and returns the overrides it leaves.
func (s *Settings) ChangeSwitch(ctx context.Context, ch *SwitchChange) (map[string]bool, error) {
	var after map[string]bool
	err := s.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		before, err := s.switchOverrides(ctx, tx)
		if err != nil {
			return err
		}
		after = make(map[string]bool, len(before)+1)
		for k, v := range before {
			after[k] = v
		}
		key := keyOverridePrefix + ch.Key
		if ch.Value == nil {
			delete(after, ch.Key)
		} else {
			after[ch.Key] = *ch.Value
		}
		evs, err := ch.Check(before, after)
		if err != nil {
			return err
		}
		if ch.Value == nil {
			_, err = tx.NewDelete().Model((*settingRow)(nil)).Where("key = ?", key).Exec(ctx)
		} else {
			row := &settingRow{Key: key, Value: strconv.FormatBool(*ch.Value), UpdatedAt: ms.Encode(s.clock.Now())}
			_, err = sqlitex.Upsert(tx, row, "key", "value", "updated_at").Exec(ctx)
		}
		if err != nil {
			return fmt.Errorf("state: setting %s: %w", key, err)
		}
		for _, ev := range evs {
			if _, err := s.events.appendTx(ctx, tx, ev); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return after, nil
}
