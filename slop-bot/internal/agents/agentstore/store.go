// Package agentstore keeps state.db's record of one agent in step with its
// machine (agentfsm): a commit hook writes each committed move, the Activity
// leaf and the context that goes with it in one row, and the state event in
// the same transaction. A write that fails doesn't hold the machine up: it
// carries on, and the record is written again later, on the actor.
package agentstore

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/go-statechart"
	"github.com/lowaa/go-statechart/chartactor"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

type (
	// Handled is what the actor gives AfterEvent.
	Handled = chartactor.Handled[agentfsm.State, agentfsm.Event, *agentfsm.Ctx]
	work    = chartactor.Work[agentfsm.State, agentfsm.Event, *agentfsm.Ctx]
)

// Writer is the store a Store writes through: state.Agents.
type Writer interface {
	SetState(ctx context.Context, t *state.Transition) (bool, error)
}

// Backoff is the wait before each rewrite of a record that failed: First,
// doubling with each failure in a row, to at most Max.
type Backoff struct{ First, Max time.Duration }

// DefaultBackoff is d2's: a second, to a minute.
var DefaultBackoff = Backoff{First: time.Second, Max: time.Minute}

// DefaultWriteTimeout bounds one write: it runs on the actor, which takes no
// other event meanwhile.
const DefaultWriteTimeout = 30 * time.Second

// Options configure a Store.
type Options struct {
	Agents     Writer
	Definition *agentfsm.Definition
	Logger     *slog.Logger
	// Recorded is the agent's record as state.db holds it when its machine
	// starts or is restored: the store writes only what differs from it.
	Recorded agentfsm.Persisted
	// WriteTimeout bounds each write, on Clock; 0 is DefaultWriteTimeout.
	WriteTimeout time.Duration
	// Clock measures WriteTimeout; nil is the wall clock.
	Clock clock.Clock
	// Backoff is the rewrites'; zero is DefaultBackoff.
	Backoff Backoff
	// OnClean, if set, is told when a record that failed has been written
	// after all, on the actor: an owner waiting to close it on its last
	// record goes on.
	OnClean func()
}

// Store is one agent's record. The actor's goroutine is the only one that
// uses it: Commit is the machine's commit hook, AfterEvent the actor's, and
// the rewrite runs as a Later. So it needs no lock, and its writes are in
// the order the machine moved. Flush is for after the actor is done.
type Store struct {
	opts Options
	// written is what state.db holds.
	written agentfsm.Persisted
	// dirty is the move memory has made and state.db doesn't have: the
	// latest, which a rewrite writes, over the moves in between.
	dirty *agentfsm.Move
	// final is a record nothing will change again: the agent has ended, or
	// state.db refused it for good.
	final bool
	// wait is the last rewrite's backoff, 0 since the record was last
	// clean. pending is the rewrite scheduled, if any; round tells it from
	// one scheduled for a record since cleaned, whose timer had fired when
	// it was stopped.
	wait    time.Duration
	pending *chartactor.Pending
	round   int
}

// New makes a Store over opts.
func New(opts *Options) (*Store, error) {
	if opts == nil || opts.Agents == nil || opts.Definition == nil || opts.Logger == nil {
		return nil, errors.New("agentstore: Agents, Definition and Logger are required")
	}
	o := *opts
	o.Clock = clock.Or(o.Clock)
	if o.WriteTimeout <= 0 {
		o.WriteTimeout = DefaultWriteTimeout
	}
	if o.Backoff == (Backoff{}) {
		o.Backoff = DefaultBackoff
	}
	return &Store{opts: o, written: o.Recorded, final: o.Recorded.State.Ends()}, nil
}

// Commit is the machine's commit hook. It never refuses a move: one whose
// record fails to write is marked dirty for AfterEvent to schedule again,
// and the machine carries on. A commit can't run effects, and the actor's
// retry would hold every event behind a store that is down.
func (s *Store) Commit(ctx context.Context, c *agentfsm.Commit) error {
	mv, ok := agentfsm.MoveOf(s.opts.Definition, c)
	if !ok {
		s.opts.Logger.Error("agentstore: a commit with no Activity leaf", "agent", c.After.ID, "to", c.To)
		return nil
	}
	_ = s.save(ctx, mv) // logged; AfterEvent schedules its rewrite
	return nil
}

// AfterEvent schedules the rewrite of a record an event's commit couldn't
// write, unless one is scheduled already.
func (s *Store) AfterEvent(_ context.Context, h *Handled) { s.arm(h.Work) }

// Flush writes a record that failed once more, as the daemon stops, and
// logs one it can't. Call it once the actor is done (chartactor's Done),
// whose timers no longer run; ctx bounds the try.
func (s *Store) Flush(ctx context.Context) error {
	if s.dirty == nil {
		return nil
	}
	mv := s.dirty
	if err := s.save(ctx, mv); err != nil {
		s.opts.Logger.Error("agentstore: a state record that failed to write is left as it was",
			"agent", mv.Agent, "to", mv.State, "was", s.written.State, "err", err)
		return err
	}
	return nil
}

// Dirty reports whether a move memory has made isn't in state.db yet. Ask
// it on the actor.
func (s *Store) Dirty() bool { return s.dirty != nil }

// save writes mv, if state.db doesn't have it, and reports a failure that
// leaves it dirty.
func (s *Store) save(ctx context.Context, mv *agentfsm.Move) error {
	// A step that only changed the context, after a move that failed to
	// write, writes that move: with its reason, not none.
	if d := s.dirty; d != nil && d.State == mv.State && mv.Reason == "" {
		mv.Reason, mv.GivenUp = d.Reason, d.GivenUp
	}
	if s.final || mv.Persisted == s.written {
		// Back where state.db has it: nothing to write, and nothing to
		// log, as the log says only what state.db holds.
		s.clean()
		return nil
	}
	err := s.write(ctx, mv)
	switch {
	case err == nil:
		s.written, s.final = mv.Persisted, mv.State.Ends()
		s.clean()
		return nil
	case refusedForGood(err):
		// Writing it again would be refused again: the record stays as
		// state.db has it, and so does every later move's.
		s.opts.Logger.Error("agentstore: state.db refused an agent's record for good",
			"agent", mv.Agent, "to", mv.State, "err", err)
		s.final = true
		s.clean()
		return nil
	}
	s.opts.Logger.Warn("agentstore: recording a state; it is written again later",
		"agent", mv.Agent, "to", mv.State, "err", err)
	s.dirty = mv
	return err
}

// clean drops the dirty record and the rewrite scheduled for it, so the
// next failure's backoff starts again from First.
func (s *Store) clean() {
	s.dirty, s.wait = nil, 0
	if s.pending != nil {
		s.pending.Stop()
		s.pending = nil
	}
	s.round++
}

// refusedForGood is a write no retry will get through: the agent ended
// behind the machine's back, or isn't there.
func refusedForGood(err error) bool {
	return errors.Is(err, state.ErrEnded) || errors.Is(err, state.ErrNotFound)
}

// write writes mv in one transaction: the state, the context that goes
// with it, and, if the state moves, its history row and state event.
// SetState appends the event only then, so the log says a move exactly when
// state.db makes it: a write that fails takes its event with it, for the
// rewrite to write, and a step that leaves the state as state.db has it
// (a move back, or the context alone) logs none.
func (s *Store) write(ctx context.Context, mv *agentfsm.Move) error {
	// A struct of strings always marshals.
	payload, _ := json.Marshal(&api.StatePayload{From: string(s.written.State), To: string(mv.State), Reason: mv.Reason})
	t := &state.Transition{
		Agent: mv.Agent, To: mv.State, Reason: mv.Reason, GivenUp: mv.GivenUp,
		Run:   runOf(&mv.Persisted),
		Event: &state.NewEvent{Type: state.EventType(api.EventState), Agent: mv.Agent, Ticket: mv.Ticket, Payload: payload},
	}
	ctx, cancel := clock.WithDeadline(ctx, s.opts.Clock, s.opts.Clock.Now().Add(s.opts.WriteTimeout))
	defer cancel()
	_, err := s.opts.Agents.SetState(ctx, t)
	return err
}

// arm schedules a rewrite of the dirty record, after a backoff that grows
// with each failure in a row.
func (s *Store) arm(w *work) {
	if s.dirty == nil || s.pending != nil {
		return
	}
	s.wait = min(max(2*s.wait, s.opts.Backoff.First), s.opts.Backoff.Max)
	round := s.round
	s.pending = w.Later(s.wait, func(ctx context.Context, _ statechart.View[agentfsm.State], _ *agentfsm.Ctx, w *work) {
		if round == s.round {
			s.rewrite(ctx, w)
		}
	})
}

// rewrite is the scheduled write of the dirty record, on the actor between
// events. A commit since may have failed and left a newer one: the rewrite
// writes the latest.
func (s *Store) rewrite(ctx context.Context, w *work) {
	s.pending = nil
	_ = s.save(ctx, s.dirty) // logged; armed again below
	s.arm(w)
	if s.dirty == nil && s.opts.OnClean != nil {
		s.opts.OnClean()
	}
}

// timePtr is t for state.db, nil for the zero time.
func timePtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// runOf is what state.db keeps of p beside its state.
func runOf(p *agentfsm.Persisted) *state.Run {
	r := &state.Run{
		Nudges: p.Nudges, Recoveries: p.Recoveries, BlockedTold: p.BlockedTold,
		Declared: string(p.Decl), DeclaredSummary: p.Summary, HoldsSlot: p.HoldsSlot, LimitWait: p.LimitWait,
	}
	r.ParkedAt = timePtr(p.ParkedAt)
	r.NetworkSince, r.NetworkTries, r.NetworkRetryAt = timePtr(p.NetworkSince), p.NetworkTries, timePtr(p.NetworkRetryAt)
	return r
}
