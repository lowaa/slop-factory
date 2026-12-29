package state

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
)

// keyDepartures holds the tickets the user has moved off this host one by
// one. A host's own business, like its cordon: the other hosts know only
// that a ticket has no claim.
const keyDepartures = "host.departures"

// Departure is a ticket leaving this host for another, or gone from it.
type Departure struct {
	// Agent is the one that works it here, or did.
	Agent ident.AgentID `json:"agent"`
	// WIP commits and pushes uncommitted work.
	WIP   bool      `json:"wip,omitempty"`
	Since time.Time `json:"since"`
	// Deadline is when its agent's turn is cut short; zero waits for it.
	Deadline time.Time `json:"deadline,omitzero"`
	// LeftAt is when the host was about to release the claim, all of the
	// ticket's work pushed: from then on it isn't this host's to start.
	LeftAt time.Time `json:"left_at,omitzero"`
}

// Departures are the tickets leaving this host or gone from it.
func (s *Settings) Departures(ctx context.Context) (map[ident.TicketID]Departure, error) {
	v, ok, err := s.get(ctx, keyDepartures)
	if err != nil || !ok {
		return map[ident.TicketID]Departure{}, err
	}
	return decodeDepartures(v)
}

func decodeDepartures(v string) (map[ident.TicketID]Departure, error) {
	ds := map[ident.TicketID]Departure{}
	if err := json.Unmarshal([]byte(v), &ds); err != nil {
		return nil, fmt.Errorf("state: setting %s is %q: %w", keyDepartures, v, err)
	}
	return ds, nil
}

// SetDeparture records d as ticket's, replacing what it had.
func (s *Settings) SetDeparture(ctx context.Context, ticket ident.TicketID, d *Departure) error {
	return s.changeDepartures(ctx, func(ds map[ident.TicketID]Departure) { ds[ticket] = *d })
}

// ClearDeparture forgets ticket's; one it has none of is no error.
func (s *Settings) ClearDeparture(ctx context.Context, ticket ident.TicketID) error {
	return s.changeDepartures(ctx, func(ds map[ident.TicketID]Departure) { delete(ds, ticket) })
}

func (s *Settings) changeDepartures(ctx context.Context, change func(map[ident.TicketID]Departure)) error {
	err := s.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		var row settingRow
		ok, err := sqlitex.ScanOne(ctx, tx.NewSelect().Model(&row).Where("key = ?", keyDepartures))
		if err != nil {
			return err
		}
		ds := map[ident.TicketID]Departure{}
		if ok {
			if ds, err = decodeDepartures(row.Value); err != nil {
				return err
			}
		}
		change(ds)
		v, err := json.Marshal(ds)
		if err != nil {
			return err
		}
		next := &settingRow{Key: keyDepartures, Value: string(v), UpdatedAt: ms.Encode(s.clock.Now())}
		_, err = sqlitex.Upsert(tx, next, "key", "value", "updated_at").Exec(ctx)
		return err
	})
	if err != nil {
		return fmt.Errorf("state: recording a ticket's move off this host: %w", err)
	}
	return nil
}
