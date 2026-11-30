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

	"github.com/lowaa/go-fsm"
	"github.com/lowaa/go-fsm/fsmactor"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

type (
	// Handled is what the actor gives AfterEvent.
	Handled = fsmactor.Handled[agentfsm.State, agentfsm.Event, *agentfsm.Ctx]
	work    = fsmactor.Work[agentfsm.State, agentfsm.Event, *agentfsm.Ctx]
)

// Writer is the store a Store writes through: state.Agents.
type Writer interface {
	SetState(ctx context.Context, t *state.Transition) (bool, error)
}

// Announcer logs a state event on its own (state.Events): a move whose
// record failed is still announced.
type Announcer interface {
	Append(ctx context.Context, n *state.NewEvent) (int64, error)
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
	// WriteTimeout bounds each write; 0 is DefaultWriteTimeout.
	WriteTimeout time.Duration
	// Backoff is the rewrites'; zero is DefaultBackoff.
	Backoff Backoff
	// Events, if set, announces a move whose record failed to write, as
	// it is made: the agent's life goes on, and whoever follows it sees
	// it. The rewrite then writes the record without the event again.
	Events Announcer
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
	// announced is the move a failed write announced on its own, so its
	// rewrite doesn't announce it again.
	announced state.AgentState
	// wait is the last rewrite's backoff, 0 since the record was last
	// clean. pending is the rewrite scheduled, if any; round tells it from
	// one scheduled for a record since cleaned, whose timer had fired when
	// it was stopped.
	wait    time.Duration
	pending *fsmactor.Pending
	round   int
}

// New makes a Store over opts.
func New(opts *Options) (*Store, error) {
	if opts == nil || opts.Agents == nil || opts.Definition == nil || opts.Logger == nil {
		return nil, errors.New("agentstore: Agents, Definition and Logger are required")
	}
	o := *opts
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
// logs one it can't. Call it once the actor is done (fsmactor's Done),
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
		// Back where state.db has it, after a move only announced: nothing
		// to write, but the log must say the agent came back.
		if !s.final {
			s.announce(ctx, mv)
		}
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
	s.announce(ctx, mv)
	s.dirty = mv
	return err
}

// clean drops the dirty record and the rewrite scheduled for it, so the
// next failure's backoff starts again from First.
func (s *Store) clean() {
	s.dirty, s.wait, s.announced = nil, 0, ""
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
// with it, and, for a move, its history row and state event.
func (s *Store) write(ctx context.Context, mv *agentfsm.Move) error {
	decl := string(mv.Decl)
	t := &state.Transition{
		Agent: mv.Agent, To: mv.State, Reason: mv.Reason, GivenUp: mv.GivenUp,
		Declared: &decl, DeclaredSummary: &mv.Summary, HoldsSlot: &mv.HoldsSlot,
	}
	// SetState appends the event only if the state moves.
	if mv.State != s.announced {
		t.Event = s.stateEvent(mv)
	}
	ctx, cancel := context.WithTimeout(ctx, s.opts.WriteTimeout)
	defer cancel()
	_, err := s.opts.Agents.SetState(ctx, t)
	if err == nil {
		s.announced = ""
	}
	return err
}

// stateEvent is the agent.state event of mv, from the state the log last
// said the agent was in: a move announced but not yet recorded, or what
// state.db holds.
func (s *Store) stateEvent(mv *agentfsm.Move) *state.NewEvent {
	from := s.written.State
	if s.announced != "" {
		from = s.announced
	}
	// A struct of strings always marshals.
	payload, _ := json.Marshal(&api.StatePayload{From: string(from), To: string(mv.State), Reason: mv.Reason})
	return &state.NewEvent{Type: state.EventType(api.EventState), Agent: mv.Agent, Ticket: mv.Ticket, Payload: payload}
}

// announce logs a move whose record failed, on its own, once.
func (s *Store) announce(ctx context.Context, mv *agentfsm.Move) {
	// Not a move from where the log last said the agent was (what was
	// announced, or what state.db holds): a return to state.db's state after
	// one announced is a move, and is announced.
	from := s.written.State
	if s.announced != "" {
		from = s.announced
	}
	if s.opts.Events == nil || mv.Reason == "" || mv.State == from {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, s.opts.WriteTimeout)
	defer cancel()
	if _, err := s.opts.Events.Append(ctx, s.stateEvent(mv)); err != nil {
		s.opts.Logger.Warn("agentstore: announcing a state that failed to record", "agent", mv.Agent, "to", mv.State, "err", err)
		return
	}
	s.announced = mv.State
}

// arm schedules a rewrite of the dirty record, after a backoff that grows
// with each failure in a row.
func (s *Store) arm(w *work) {
	if s.dirty == nil || s.pending != nil {
		return
	}
	s.wait = min(max(2*s.wait, s.opts.Backoff.First), s.opts.Backoff.Max)
	round := s.round
	s.pending = w.Later(s.wait, func(ctx context.Context, _ fsm.View[agentfsm.State], _ *agentfsm.Ctx, w *work) {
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
