package state

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex"
)

// keyHostService holds the user's cordon or drain of this host. No row is a
// host in service.
const keyHostService = "host.service"

// HostState is whether this host starts and runs agents, as the user set it.
type HostState string

// The host states.
const (
	HostInService HostState = "in_service"
	// HostCordoned starts no new tickets; the agents it has carry on.
	HostCordoned HostState = "cordoned"
	// HostDraining starts nothing, and pauses each agent at its turn's end.
	HostDraining HostState = "draining"
)

// HostService is the host's state, and what goes with it. The zero value is
// a host in service.
type HostService struct {
	State HostState `json:"state"`
	Since time.Time `json:"since,omitzero"`
	// Deadline is when a drain cuts short the turns still running; zero
	// waits for them.
	Deadline time.Time `json:"deadline,omitzero"`
	// DrainedAt is when a drain had nothing left to wait for; zero while it
	// has.
	DrainedAt time.Time `json:"drained_at,omitzero"`
}

// HostService is the host's state as last set.
func (s *Settings) HostService(ctx context.Context) (*HostService, error) {
	v, ok, err := s.get(ctx, keyHostService)
	if err != nil || !ok {
		return &HostService{State: HostInService}, err
	}
	var h HostService
	if err := json.Unmarshal([]byte(v), &h); err != nil {
		return nil, fmt.Errorf("state: setting %s is %q: %w", keyHostService, v, err)
	}
	return &h, nil
}

// SetHostService records h, and ev with it in one transaction.
func (s *Settings) SetHostService(ctx context.Context, h *HostService, ev *NewEvent) error {
	v, err := json.Marshal(h)
	if err != nil {
		return err
	}
	return s.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		if h.State == HostInService {
			_, err = tx.NewDelete().Model((*settingRow)(nil)).Where("key = ?", keyHostService).Exec(ctx)
		} else {
			row := &settingRow{Key: keyHostService, Value: string(v), UpdatedAt: ms.Encode(s.clock.Now())}
			_, err = sqlitex.Upsert(tx, row, "key", "value", "updated_at").Exec(ctx)
		}
		if err != nil {
			return fmt.Errorf("state: setting %s: %w", keyHostService, err)
		}
		_, err = s.events.appendTx(ctx, tx, ev)
		return err
	})
}
