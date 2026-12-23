package local

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/uptrace/bun"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Request is one write as a machine sent it.
type Request struct {
	// ID is what the machine calls it (tickets.WithRequestID).
	ID string
	// Digest is of what it asks, telling a write sent again from an id used
	// twice.
	Digest string
}

// call is the call a machine is making.
type call struct {
	machine ident.MachineID
	// write is nil for a call that isn't a write.
	write *Request
}

// Machine is the system as one of several machines calls it, for a server
// that has authenticated the machine. It holds the machine to what a
// credential may do (package tickets, "Who is acting"): an agent acts only
// while the machine holds its ticket's claim, judged in the write's own
// transaction, and a machine claims and releases only for itself.
type Machine struct {
	*System
	id ident.MachineID
}

// ForMachine is s as machine calls it. write names the write about to be
// made, and is nil for any other call.
func (s *System) ForMachine(machine ident.MachineID, write *Request) *Machine {
	view := *s
	view.call = &call{machine: machine, write: write}
	return &Machine{System: &view, id: machine}
}

// Claim is System.Claim, for this machine only.
func (m *Machine) Claim(ctx context.Context, by ident.Principal, id ident.TicketID, machine *tickets.Machine) (*tickets.Ticket, error) {
	if err := tickets.CheckOwnClaim(m.id, machine.ID); err != nil {
		return nil, err
	}
	return m.System.Claim(ctx, by, id, machine)
}

// Release is System.Release, of this machine's claims only.
func (m *Machine) Release(ctx context.Context, by ident.Principal, id ident.TicketID, machine ident.MachineID) (*tickets.Ticket, error) {
	if err := tickets.CheckOwnClaim(m.id, machine); err != nil {
		return nil, err
	}
	return m.System.Release(ctx, by, id, machine)
}

// RecordWorkflowProgress is System.RecordWorkflowProgress, for this machine's
// tickets only.
func (m *Machine) RecordWorkflowProgress(ctx context.Context, by ident.Principal, id ident.TicketID, machine ident.MachineID, progress *tickets.WorkflowProgress) (*tickets.Workflow, error) {
	if err := tickets.CheckOwnClaim(m.id, machine); err != nil {
		return nil, err
	}
	return m.System.RecordWorkflowProgress(ctx, by, id, machine, progress)
}

// onMachine refuses an agent of ticket when the calling machine doesn't
// hold its claim.
func (s *System) onMachine(ctx context.Context, tx sqlitex.Q, ticket int64) error {
	if s.call == nil {
		return nil
	}
	home, err := s.loadTicket(ctx, tx, ticket, false)
	if err != nil {
		return err
	}
	return tickets.CheckOnMachine(home, s.call.machine)
}

// done is what a write did: enough to answer it again.
type done struct {
	bun.BaseModel `bun:"table:machine_writes"`

	Machine   string `bun:"machine,pk"`
	RequestID string `bun:"request_id,pk"`
	Digest    string `bun:"digest"`
	TicketID  int64  `bun:"ticket_id"`
	CommentID *int64 `bun:"comment_id"`
	Changed   bool   `bun:"changed"`
	At        int64  `bun:"at"`
	// Effects is the JSON of a workflow change's effects, kept so a repeated
	// request id answers with the same effects.
	Effects string `bun:"effects"`
}

// once does a machine's write, unless its request id says it was done
// before, and records what it did in the same transaction. A refused write
// leaves no record, so it is judged afresh when it is sent again.
func (s *System) once(ctx context.Context, tx *sqlitex.Tx, digestParts []any, do func() (*done, error)) (*done, error) {
	machine, req := "", (*Request)(nil)
	if s.call != nil && s.call.write != nil {
		machine, req = string(s.call.machine), s.call.write
	} else if id := tickets.RequestID(ctx); id != "" {
		digest, err := requestDigest(digestParts...)
		if err != nil {
			return nil, err
		}
		req = &Request{ID: id, Digest: digest}
	}
	if req == nil {
		return do()
	}
	before := &done{}
	found, err := sqlitex.ScanOne(ctx, tx.NewSelect().Model(before).Where("machine = ? AND request_id = ?", machine, req.ID))
	switch {
	case err != nil:
		return nil, fmt.Errorf("local: looking for request %s: %w", req.ID, err)
	case found && before.Digest != req.Digest:
		return nil, tickets.ErrRequestReused
	case found:
		return before, nil
	}
	d, err := do()
	if err != nil {
		return nil, err
	}
	d.Machine, d.RequestID, d.Digest, d.At = machine, req.ID, req.Digest, s.now()
	if _, err := tx.NewInsert().Model(d).Exec(ctx); err != nil {
		return nil, fmt.Errorf("local: recording request %s: %w", req.ID, err)
	}
	return d, nil
}

// A machine's cursors name the feed as well as the place in it: see the
// feed_identity table.
func encodeMachineCursor(epoch string, seq int64) tickets.Cursor {
	return tickets.Cursor(epoch + "." + strconv.FormatInt(seq, 10))
}

// machineSeq is the place c names in this feed; 0 is before the first event.
func machineSeq(ctx context.Context, q sqlitex.Q, c tickets.Cursor) (epoch string, seq int64, err error) {
	if err := q.NewRaw("SELECT epoch FROM feed_identity").Scan(ctx, &epoch); err != nil {
		return "", 0, fmt.Errorf("local: reading the feed's identity: %w", err)
	}
	if c == "" {
		return epoch, 0, nil
	}
	of, place, ok := strings.Cut(string(c), ".")
	seq, err = strconv.ParseInt(place, 10, 64)
	if !ok || err != nil || seq < 0 {
		return "", 0, fmt.Errorf("%w: %q", tickets.ErrInvalidCursor, c)
	}
	if of != epoch {
		return "", 0, fmt.Errorf("%w: %s is of another feed", tickets.ErrInvalidCursor, c)
	}
	last, err := feedEnd(ctx, q)
	if err != nil {
		return "", 0, err
	}
	if seq > last {
		return "", 0, fmt.Errorf("%w: %s is past this feed's end", tickets.ErrInvalidCursor, c)
	}
	return epoch, seq, nil
}

// Follower reads the feed for one machine. Each has a place of its own,
// apart from the System's own feed (Start) and from other machines'.
type Follower struct {
	s     *System
	epoch string
	after int64
}

// Follow starts a follower after the cursor. handled is the last event the
// machine is done with, from where pruning keeps the rest: before after when
// it has received events that it hasn't handled. An after whose next events
// are pruned already is ErrInvalidCursor: the machine must start again from
// the zero one.
func (m *Machine) Follow(ctx context.Context, after, handled tickets.Cursor) (*Follower, error) {
	f := &Follower{s: m.System}
	err := m.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		var err error
		if f.epoch, f.after, err = machineSeq(ctx, tx, after); err != nil {
			return err
		}
		_, done, err := machineSeq(ctx, tx, handled)
		if err != nil {
			return err
		}
		// Seqs have no holes but where events were pruned: a write that
		// rolls back gives its seqs back.
		var first int64
		if err := tx.NewRaw("SELECT coalesce(min(seq), 0) FROM events").Scan(ctx, &first); err != nil {
			return fmt.Errorf("local: reading the feed's start: %w", err)
		}
		if f.after > 0 && first > f.after+1 {
			return fmt.Errorf("%w: events after %s are pruned", tickets.ErrInvalidCursor, after)
		}
		return m.saveCursor(ctx, tx, min(done, f.after), "excluded.seq")
	})
	if err != nil {
		return nil, err
	}
	return f, nil
}

// Handled records that the machine has handled every event up to the
// cursor, so they may be pruned.
func (m *Machine) Handled(ctx context.Context, upTo tickets.Cursor) error {
	return m.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		_, seq, err := machineSeq(ctx, tx, upTo)
		if err != nil {
			return err
		}
		// Never back: one that arrives late mustn't undo a later one.
		return m.saveCursor(ctx, tx, seq, "max(seq, excluded.seq)")
	})
}

func (m *Machine) saveCursor(ctx context.Context, tx *sqlitex.Tx, seq int64, onConflict string) error {
	_, err := tx.NewRaw("INSERT INTO machine_cursors (machine, seq) VALUES (?, ?) ON CONFLICT (machine) DO UPDATE SET seq = "+onConflict,
		string(m.id), seq).Exec(ctx)
	if err != nil {
		return fmt.Errorf("local: saving %s's cursor: %w", m.id, err)
	}
	return nil
}

// Next is the events after those it gave before, a batch at most, and
// without waiting: when it gives none, wake closes at the next write.
func (f *Follower) Next(ctx context.Context) (batch []tickets.TicketEvent, wake <-chan struct{}, err error) {
	// Taken before the read, as the System's own feed does.
	wake = f.s.wake.Wait()
	rows, err := f.s.eventsAfter(ctx, f.after)
	if err != nil {
		return nil, nil, err
	}
	for i := range rows {
		ev := rows[i].toEvent(f.s)
		ev.Cursor = encodeMachineCursor(f.epoch, rows[i].Seq)
		batch = append(batch, ev)
		f.after = rows[i].Seq
	}
	return batch, wake, nil
}

// PruneRequests deletes request ids older than before from a local
// tickets.db, where the server's PruneMachines never runs.
func (s *System) PruneRequests(ctx context.Context, before time.Time) error {
	err := s.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		if _, err := tx.NewRaw("DELETE FROM machine_writes WHERE at < ?", sqlitex.Nanos.Encode(before)).Exec(ctx); err != nil {
			return fmt.Errorf("local: pruning request ids: %w", err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return nil
}

// PruneMachines deletes feed events and request ids from before before. It
// keeps every event that a machine with a live token hasn't handled, for as
// long as that takes: a machine that won't be back stops holding them once
// its tokens are revoked.
func (s *System) PruneMachines(ctx context.Context, before time.Time) error {
	_, err := s.pruneEvents(ctx, before, `(
		SELECT coalesce(min(seq), 9223372036854775807) FROM machine_cursors
		 WHERE machine IN (SELECT machine FROM machine_tokens WHERE revoked_at IS NULL))`)
	return errors.Join(err, s.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		if _, err := tx.NewRaw("DELETE FROM machine_writes WHERE at < ?", sqlitex.Nanos.Encode(before)).Exec(ctx); err != nil {
			return fmt.Errorf("local: pruning request ids: %w", err)
		}
		return nil
	}))
}

func requestDigest(parts ...any) (string, error) {
	raw, err := json.Marshal(parts)
	if err != nil {
		return "", fmt.Errorf("local: encoding request digest: %w", err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}
