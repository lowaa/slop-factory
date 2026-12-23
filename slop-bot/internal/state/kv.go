package state

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/uptrace/bun"

	clock "github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
)

type cursorRow struct {
	bun.BaseModel `bun:"table:cursors"`

	System    string `bun:"system,pk"`
	Position  string `bun:"position"`
	UpdatedAt int64  `bun:"updated_at"`
}

// Cursors holds each TicketingSystem's upstream position, keyed by the
// system's name, so no ticket update is missed across downtime. A position
// is opaque here: its format is the system's.
type Cursors struct {
	db    *sqlitex.DB
	clock clock.Clock
}

// Get returns system's position; ok is false if none is recorded yet.
func (c *Cursors) Get(ctx context.Context, system string) (position string, ok bool, err error) {
	var row cursorRow
	ok, err = sqlitex.ScanOne(ctx, c.db.Reader().NewSelect().Model(&row).Where("system = ?", system))
	if err != nil {
		return "", false, fmt.Errorf("state: reading cursor of %s: %w", system, err)
	}
	return row.Position, ok, nil
}

// Positions returns saved cursors in a namespace, including disabled triggers.
func (c *Cursors) Positions(ctx context.Context, prefix string) ([]string, error) {
	var positions []string
	err := c.db.Reader().NewSelect().Model((*cursorRow)(nil)).Column("position").
		Where("substr(system, 1, length(?)) = ?", prefix, prefix).Scan(ctx, &positions)
	return positions, err
}

// Set records system's position.
func (c *Cursors) Set(ctx context.Context, system, position string) error {
	row := &cursorRow{System: system, Position: position, UpdatedAt: ms.Encode(c.clock.Now())}
	if err := upsert(ctx, c.db, row, "system", "position", "updated_at"); err != nil {
		return fmt.Errorf("state: setting cursor of %s: %w", system, err)
	}
	return nil
}

type settingRow struct {
	bun.BaseModel `bun:"table:settings"`

	Key       string `bun:"key,pk"`
	Value     string `bun:"value"`
	UpdatedAt int64  `bun:"updated_at"`
}

// The settings keys. Each has a typed accessor below.
const (
	keyAutonomy       = "autonomy.enabled"
	keyMachine        = "machine.id"
	keyDefaultHarness = "harness.default"
	keyOutageTold     = "network.outage_told"
)

// Settings holds what the daemon must persist that the user changes at run
// time, such as the autonomy toggle. An unset setting falls back to the
// config file.
type Settings struct {
	db     *sqlitex.DB
	clock  clock.Clock
	events *Events
}

// Autonomy returns the persisted autonomy toggle; ok is false when it was
// never set, and the config's default applies.
func (s *Settings) Autonomy(ctx context.Context) (enabled, ok bool, err error) {
	v, ok, err := s.get(ctx, keyAutonomy)
	if err != nil || !ok {
		return false, ok, err
	}
	enabled, err = strconv.ParseBool(v)
	if err != nil {
		return false, false, fmt.Errorf("state: setting %s is %q: %w", keyAutonomy, v, err)
	}
	return enabled, true, nil
}

// SetAutonomy persists the autonomy toggle.
func (s *Settings) SetAutonomy(ctx context.Context, enabled bool) error {
	return s.set(ctx, keyAutonomy, strconv.FormatBool(enabled))
}

// MachineID is this installation's id, what holds its tickets' claims. The
// first call makes it, and every later one, in this process or the next,
// returns the same: a new id would orphan every claim the old one holds.
func (s *Settings) MachineID(ctx context.Context) (ident.MachineID, error) {
	v, ok, err := s.get(ctx, keyMachine)
	if err != nil || ok {
		return ident.MachineID(v), err
	}
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	row := &settingRow{Key: keyMachine, Value: hex.EncodeToString(b), UpdatedAt: ms.Encode(s.clock.Now())}
	// DO NOTHING, then read: two first calls at once agree on whichever
	// landed.
	err = s.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		_, err := tx.NewInsert().Model(row).On("CONFLICT (key) DO NOTHING").Exec(ctx)
		return err
	})
	if err != nil {
		return "", fmt.Errorf("state: making the machine id: %w", err)
	}
	v, _, err = s.get(ctx, keyMachine)
	return ident.MachineID(v), err
}

// ReadMachineID is the installation's id in the state database at path, which
// it neither creates nor migrates; ok is false when it has none yet.
func ReadMachineID(ctx context.Context, path string) (id ident.MachineID, ok bool, err error) {
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	err = sqlitex.ReadFile(ctx, path, func(ctx context.Context, q sqlitex.Q) error {
		var values []string
		if err := q.NewSelect().Model((*settingRow)(nil)).Column("value").Where("key = ?", keyMachine).Scan(ctx, &values); err != nil {
			return err
		}
		if ok = len(values) > 0; ok {
			id = ident.MachineID(values[0])
		}
		return nil
	})
	if err != nil {
		return "", false, fmt.Errorf("state: reading the machine id: %w", err)
	}
	return id, ok, nil
}

// HarnessLimit is the last report of one of a harness's plan windows. It is
// kept so a restarted daemon still holds spawns for a harness at its limit.
type HarnessLimit struct {
	Harness string `json:"-"`
	// Window names the window within the harness; "" for its only one.
	Window      string    `json:"-"`
	UsedPercent float64   `json:"used_percent"`
	ResetsAt    time.Time `json:"resets_at,omitzero"`
	ReportedAt  time.Time `json:"reported_at"`
	// Weekly marks the plan's weekly window (harness.Limit.Weekly).
	Weekly bool `json:"weekly,omitempty"`
}

const keyLimitPrefix = "limit."

// SetHarnessLimit records l as its harness's latest for its window.
func (s *Settings) SetHarnessLimit(ctx context.Context, l *HarnessLimit) error {
	// A harness name never has a /, so the first one ends it.
	if l.Harness == "" || strings.Contains(l.Harness, "/") {
		return fmt.Errorf("state: %q isn't a harness to record a limit for", l.Harness)
	}
	b, err := json.Marshal(l)
	if err != nil {
		return err
	}
	return s.set(ctx, keyLimitPrefix+l.Harness+"/"+l.Window, string(b))
}

// HarnessLimits is every harness's latest recorded limit of each window, by
// harness and window.
func (s *Settings) HarnessLimits(ctx context.Context) ([]HarnessLimit, error) {
	var rows []settingRow
	if err := s.db.Reader().NewSelect().Model(&rows).Where("key LIKE ?", keyLimitPrefix+"%").Order("key").Scan(ctx); err != nil {
		return nil, fmt.Errorf("state: reading harness limits: %w", err)
	}
	out := make([]HarnessLimit, 0, len(rows))
	for _, r := range rows {
		var l HarnessLimit
		if err := json.Unmarshal([]byte(r.Value), &l); err != nil {
			return nil, fmt.Errorf("state: setting %s is %q: %w", r.Key, r.Value, err)
		}
		l.Harness, l.Window, _ = strings.Cut(strings.TrimPrefix(r.Key, keyLimitPrefix), "/")
		out = append(out, l)
	}
	return out, nil
}

// OutageTold reports whether the user has been told of the network outage
// under way, so a restart in the middle of one doesn't tell them again.
func (s *Settings) OutageTold(ctx context.Context) (bool, error) {
	v, ok, err := s.get(ctx, keyOutageTold)
	if err != nil || !ok {
		return false, err
	}
	told, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("state: setting %s is %q: %w", keyOutageTold, v, err)
	}
	return told, nil
}

// SetOutageTold records whether the user has been told of an outage.
func (s *Settings) SetOutageTold(ctx context.Context, told bool) error {
	return s.set(ctx, keyOutageTold, strconv.FormatBool(told))
}

// DefaultHarness is the runtime override of the config's default_harness
// (`slop-bot harness default`); "" when there is none.
func (s *Settings) DefaultHarness(ctx context.Context) (string, error) {
	v, _, err := s.get(ctx, keyDefaultHarness)
	return v, err
}

// DefaultHarnessChange is one change to the default harness override.
type DefaultHarnessChange struct {
	// Name is the new override; "" drops it.
	Name string
	// Check is given the override as it stands, inside the write's
	// transaction (see ConcurrencyChange.Check): its error refuses the
	// change, otherwise it returns the events that record it.
	Check func(before string) ([]*NewEvent, error)
}

// ChangeDefaultHarness applies ch, with the events its Check returns, in
// one transaction.
func (s *Settings) ChangeDefaultHarness(ctx context.Context, ch *DefaultHarnessChange) error {
	return s.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		before, _, err := s.getIn(ctx, tx, keyDefaultHarness)
		if err != nil {
			return err
		}
		evs, err := ch.Check(before)
		if err != nil {
			return err
		}
		if ch.Name == "" {
			_, err = tx.NewDelete().Model((*settingRow)(nil)).Where("key = ?", keyDefaultHarness).Exec(ctx)
		} else {
			row := &settingRow{Key: keyDefaultHarness, Value: ch.Name, UpdatedAt: ms.Encode(s.clock.Now())}
			_, err = sqlitex.Upsert(tx, row, "key", "value", "updated_at").Exec(ctx)
		}
		if err != nil {
			return fmt.Errorf("state: setting %s: %w", keyDefaultHarness, err)
		}
		for _, ev := range evs {
			if _, err := s.events.appendTx(ctx, tx, ev); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Settings) get(ctx context.Context, key string) (string, bool, error) {
	return s.getIn(ctx, s.db.Reader(), key)
}

func (s *Settings) getIn(ctx context.Context, q sqlitex.Q, key string) (string, bool, error) {
	var row settingRow
	ok, err := sqlitex.ScanOne(ctx, q.NewSelect().Model(&row).Where("key = ?", key))
	if err != nil {
		return "", false, fmt.Errorf("state: reading setting %s: %w", key, err)
	}
	return row.Value, ok, nil
}

func (s *Settings) set(ctx context.Context, key, value string) error {
	row := &settingRow{Key: key, Value: value, UpdatedAt: ms.Encode(s.clock.Now())}
	if err := upsert(ctx, s.db, row, "key", "value", "updated_at"); err != nil {
		return fmt.Errorf("state: setting %s: %w", key, err)
	}
	return nil
}

// upsert is sqlitex.Upsert in a write transaction of its own.
func upsert(ctx context.Context, db *sqlitex.DB, model any, conflict string, update ...string) error {
	return db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		_, err := sqlitex.Upsert(tx, model, conflict, update...).Exec(ctx)
		return err
	})
}
