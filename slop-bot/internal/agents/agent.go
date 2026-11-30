package agents

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lowaa/go-fsm"
	"github.com/lowaa/go-fsm/fsmactor"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentstore"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

type (
	agentActor   = fsmactor.Actor[agentfsm.State, agentfsm.Kind, agentfsm.Event, *agentfsm.Ctx, agentfsm.Effect]
	agentConfig  = fsmactor.Config[agentfsm.State, agentfsm.Kind, agentfsm.Event, *agentfsm.Ctx, agentfsm.Effect]
	agentWork    = fsmactor.Work[agentfsm.State, agentfsm.Event, *agentfsm.Ctx]
	agentHandled = fsmactor.Handled[agentfsm.State, agentfsm.Event, *agentfsm.Ctx]
	agentStatus  = agentfsm.Status
	fsmView      = fsm.View[agentfsm.State]
)

// agent is one agent's machine (agentfsm), run by an actor for as long as
// the agent lives in this daemon: across its conversations, its attaches
// and its parks, until it ends or the daemon stops. Everything that happens
// to the agent is an event posted to it; what the machine decides comes
// back as effects, which the agent runs (effects.go). Its conversation is
// a session, pumped into events stamped with the conversation's generation
// (pump.go), so one since replaced is stale.
//
// Others read it without queuing behind the actor: the status the actor
// publishes after each event, and the session it runs.
type agent struct {
	m       *Manager
	id      ident.AgentID
	ticket  ident.TicketID
	harness string
	pool    state.Pool
	actor   *agentActor
	store   *agentstore.Store

	status atomic.Pointer[agentStatus]
	// changed is closed and replaced at each publish, for a waiter (await).
	changedMu sync.Mutex
	changed   chan struct{}

	// claimed is a slot takeSlot took for a delivery whose outcome the
	// machine hasn't had yet: it counts as active until then, so a second
	// taker can't have it.
	claimed atomic.Bool

	sessMu sync.Mutex
	sess   *session
	// pumpMu is held by the pump from reading a conversation event until the
	// machine has it (caughtUp). catchingUp, a test's, is told as a caller
	// begins to wait on it.
	pumpMu     sync.Mutex
	catchingUp func()

	// heldRetry is the retry of a delivery a person held, armed on the
	// clock as the delivery saw it held, for the machine's StartTimer to
	// wait on: armed only once the machine has moved, a test (or a person)
	// moving the clock in between would pass a timer not yet there.
	// Guarded by sessMu: a new agent's kick-off is delivered off the actor.
	heldRetry <-chan time.Time

	// The rest is the actor goroutine's alone.
	// end gathers what the step that ends the agent asks of its end: the
	// worktrees cleaned up, then the records that say so (ending).
	end *ending
	// over is the end's work done: the actor stops once its record is
	// written too.
	over bool
	// pumping is the generation of the conversation being pumped.
	pumping int
	// kick is a scheduler kick the event's effects asked for, recover a
	// recovery, and later their deliveries, each run once the event's status
	// is published.
	kick, recover bool
	later         []func(ctx context.Context, w *agentWork)
	// outbox holds the effects' writes that failed, tried again until each
	// lands.
	outbox outbox
	// endStarted is the agent's end under way (ending); endDone is closed
	// once its work is done.
	endStarted bool
	endDone    chan struct{}
	// worktreeMu serialises the agent's worktree syncs.
	worktreeMu sync.Mutex
	flushOnce  sync.Once
	// runOnce starts the actor once: the pool's launch starts it, as it
	// takes the agent on.
	runOnce sync.Once
}

// session is a conversation the agent runs, and the generation its events
// are stamped with.
type session struct {
	conv harness.Conversation
	caps harness.Capabilities
	// dir is its cwd, recorded so a resume runs there too.
	dir string
	gen int
	// exited is closed once its events have ended, every one posted.
	exited chan struct{}
	// letGo lets go of a lasting session once (letGoLasting).
	letGo sync.Once
}

func newSession(s *started, gen int) *session {
	return &session{conv: s.conv, caps: s.caps, dir: s.dir, gen: gen, exited: make(chan struct{})}
}

// lasting is the session's harness.Lasting, when it outlives the daemon (a
// TUI's, in tmux): the daemon lets go of it at a stop rather than stop it.
func (s *session) lasting() (harness.Lasting, bool) {
	l, ok := s.conv.(harness.Lasting)
	return l, ok && s.caps.OutlivesDaemon
}

// gone reports whether the session says it has gone (a TUI driver's Gone),
// ahead of its exit being read.
func (s *session) gone() bool {
	g, ok := s.conv.(sessionGoer)
	if !ok {
		return false
	}
	select {
	case <-g.Gone():
		return true
	default:
		return false
	}
}

func (s *session) hasExited() bool {
	select {
	case <-s.exited:
		return true
	default:
		return false
	}
}

// agentArgs is what an agent's machine is made from.
type agentArgs struct {
	id      ident.AgentID
	ticket  ident.TicketID
	harness string
	pool    state.Pool
	caps    harness.Capabilities
	// recorded is the agent's row as state.db has it.
	recorded agentfsm.Persisted
	// leaves, when set, restores the machine into them (the other
	// regions' initial states filled in); otherwise it starts new, in
	// starting, on sess.
	leaves []agentfsm.State
	// with sets the context the record holds, for a restore.
	with func(c *agentfsm.Ctx)
	// sess is the conversation it runs from the start: a new agent's, or a
	// session taken back as it ran.
	sess  *started
	since time.Time
}

// newAgent makes the agent's machine and actor; run starts it.
func (m *Manager) newAgent(args *agentArgs) (*agent, error) {
	def, err := agentfsm.NewDefinition()
	if err != nil {
		return nil, err
	}
	a := &agent{m: m, id: args.id, ticket: args.ticket, harness: args.harness, pool: args.pool,
		changed: make(chan struct{}), endDone: make(chan struct{})}
	a.store, err = agentstore.New(&agentstore.Options{
		Agents: m.states, Definition: def, Logger: m.opts.Logger, Recorded: args.recorded,
		OnClean: a.maybeStop,
	})
	if err != nil {
		return nil, err
	}
	since := args.since
	if since.IsZero() {
		since = m.opts.Clock.Now()
	}
	c := &agentfsm.Ctx{
		ID: args.id, Ticket: args.ticket, Caps: args.caps, Since: since,
		Policy: agentfsm.Policy{Nudges: m.opts.Config.Agents.Nudges, HeldRetry: heldRetry, ParkGrace: parkGrace},
	}
	if args.with != nil {
		args.with(c)
	}
	var mach *agentfsm.Machine
	if args.leaves == nil {
		mach = def.New(c, nil)
	} else {
		if args.sess != nil {
			c.Gens.Arm(agentfsm.GenConv)
		}
		snap, err := def.Complete(&fsm.Snapshot[agentfsm.State]{Leaves: args.leaves})
		if err != nil {
			return nil, err
		}
		if mach, err = def.Restore(c, snap, nil); err != nil {
			return nil, err
		}
	}
	mach.OnCommit(a.store.Commit)
	if args.sess != nil {
		gen, _ := c.Gens.Gen(agentfsm.GenConv)
		// A new machine arms its first conversation as it starts: the first
		// generation there is.
		if args.leaves == nil {
			gen = 1
		}
		a.sess = newSession(args.sess, gen)
	}
	st := agentfsm.StatusOf(mach, c)
	if args.leaves == nil {
		// Not started yet: what Start makes it, a new agent starting.
		st.State, st.Active, st.ConvUp = state.StateStarting, true, true
	}
	a.status.Store(&st)
	a.actor = fsmactor.New(&agentConfig{
		Machine: mach, Start: agentfsm.Spawned{When: a.now()}, Runner: a, Clock: actorClock{m.opts.Clock},
		OnError: a.onError,
		Abandoned: func(id fsmactor.CallID) (agentfsm.Event, bool) {
			return agentfsm.AttachAbandoned{When: a.now(), Call: id}, true
		},
		AfterEvent: a.afterEvent,
	})
	return a, nil
}

// run starts the actor. It runs until the agent ends or the daemon stops
// it; Done says when everything it started has gone.
func (a *agent) run() {
	a.runOnce.Do(func() {
		go func() {
			if err := a.actor.Run(context.Background()); err != nil {
				a.m.opts.Logger.Error("agents: an agent's machine wouldn't start", "agent", a.id, "err", err)
			}
		}()
	})
}

func (a *agent) now() agentfsm.When { return agentfsm.When{At: a.m.opts.Clock.Now()} }

func (a *agent) onError(ev agentfsm.Event, err error) {
	a.m.opts.Logger.Error("agents: the agent's machine refused an event", "agent", a.id, "event", ev.Kind(), "err", err)
}

// post gives the agent an event, and has no answer to wait for. One for an
// agent whose actor has closed is dropped: it has ended, or the daemon is
// stopping, and the next daemon replays what is stored.
func (a *agent) post(ev agentfsm.Event) {
	_ = a.actor.Post(context.Background(), ev)
}

// call gives the agent an event and waits until it has been handled, for
// its reply: the default (its error) or a Reply's value.
func (a *agent) call(ctx context.Context, build func(id agentfsm.CallID) agentfsm.Event, opts ...fsmactor.PostOption) (any, error) {
	return a.actor.Call(ctx, build, opts...)
}

// settled waits until the event a Reply answered has been handled in full.
// It works around fsmactor's ordering before go-fsm v0.6.2, which answers a
// Reply before it runs the event's other effects and AfterEvent: a caller
// that acts next (a person detaching, then ending the turn) would
// otherwise overtake the delivery its event started. From v0.6.2 the
// Reply comes after both: delete this and its two calls in attach.go (the
// one after resumeAndWait's await stays: a status is published before
// its event's deliveries run).
func (a *agent) settled(ctx context.Context) {
	_ = a.actor.Inspect(ctx, func(fsm.View[agentfsm.State], *agentfsm.Ctx) {})
}

// fire is call for an event that takes no call id.
func (a *agent) fire(ctx context.Context, ev agentfsm.Event, opts ...fsmactor.PostOption) error {
	_, err := a.call(ctx, func(agentfsm.CallID) agentfsm.Event { return ev }, opts...)
	if errors.Is(err, fsmactor.ErrClosed) || errors.Is(err, fsmactor.ErrDropped) {
		return fmt.Errorf("%w: agent %s isn't running", ErrNoLiveAgent, a.id)
	}
	return err
}

// afterEvent publishes what the event left the agent in, and starts its end
// once it has ended.
func (a *agent) afterEvent(ctx context.Context, h *agentHandled) {
	a.store.AfterEvent(ctx, h)
	a.takeHanded(ctx, h.Work)
	if h.Start && a.session() != nil && !a.pumped(h) {
		a.pump(h.Work, a.session(), a.session().gen)
	}
	if h.Err != nil && !h.Held {
		a.m.opts.Logger.Warn("agents: an event the agent's machine couldn't take", "agent", a.id, "event", h.Event.Kind(), "err", h.Err)
	}
	switch h.Event.(type) {
	case agentfsm.Delivered, agentfsm.DeliveryWaiting, agentfsm.DeliveryHeld, agentfsm.DeliveryUnsubmitted, agentfsm.DeliveryFailed:
		// The machine has the delivery's outcome: a turn it took is the
		// machine's to count now, once its status says so.
		if a.claimed.Swap(false) {
			a.kick = true
		}
	}
	st := agentfsm.StatusOf(h.View, h.Ctx)
	a.publish(&st)
	for _, f := range a.later {
		f(ctx, h.Work)
	}
	a.later = nil
	if a.recover {
		// Its harness died: it holds no live place until it runs again.
		a.recover = false
		a.m.forget(a.id)
		a.m.slots.goRecover(a)
	}
	if a.kick {
		a.kick = false
		a.m.Kick()
	}
	if st.Ended {
		a.ending(h.Work)
		a.maybeStop()
	}
}

// pumped reports whether the machine's start already pumped the session (a
// new agent's PumpConv): a restored one has no entry actions, so its
// session is pumped here.
func (a *agent) pumped(h *agentHandled) bool {
	gen, ok := h.Ctx.Gens.Gen(agentfsm.GenConv)
	return !ok || a.pumping == gen
}

func (a *agent) publish(st *agentStatus) {
	a.status.Store(st)
	a.changedMu.Lock()
	close(a.changed)
	a.changed = make(chan struct{})
	a.changedMu.Unlock()
}

// state is what the agent last published, and a channel closed when it
// publishes again.
func (a *agent) state() (*agentStatus, <-chan struct{}) {
	a.changedMu.Lock()
	defer a.changedMu.Unlock()
	return a.status.Load(), a.changed
}

// await waits until the agent's status satisfies ok, ctx ends, or its actor
// has gone, and returns the status it saw last.
func (a *agent) await(ctx context.Context, ok func(st *agentStatus) bool) (*agentStatus, error) {
	for {
		st, changed := a.state()
		if ok(st) {
			return st, nil
		}
		select {
		case <-changed:
		case <-a.actor.Done():
			return a.status.Load(), fmt.Errorf("%w: agent %s isn't running", ErrNoLiveAgent, a.id)
		case <-ctx.Done():
			return st, ctx.Err()
		}
	}
}

// active reports whether the agent holds a slot: the machine says so, or a
// delivery has just claimed one.
func (a *agent) active() bool { return a.status.Load().Active || a.claimed.Load() }

// Not one whose delivery has taken a slot the machine hasn't heard of yet:
// its turn is about to begin. takeSlot claims in a step of the pool, as the
// park policy decides in one, so the two never overlap.
func (a *agent) parkable() bool { return a.status.Load().Parkable && !a.claimed.Load() }

// since is when the agent entered the state it waits in.
func (a *agent) since() time.Time { return a.status.Load().Since }

func (a *agent) session() *session {
	a.sessMu.Lock()
	defer a.sessMu.Unlock()
	return a.sess
}

func (a *agent) setSession(s *session) {
	a.sessMu.Lock()
	defer a.sessMu.Unlock()
	a.sess = s
}

// currentSession is the session of conversation gen, if it is the one the
// agent runs.
func (a *agent) currentSession(gen int) (*session, bool) {
	s := a.session()
	return s, s != nil && s.gen == gen
}

// shutdown stops the agent for a daemon stop: its conversation was let go
// of when the drain began (DrainBegun's Shutdown), and is waited for here,
// then forced once ctx is done; then the actor is closed, within grace, and
// the record it couldn't write is tried once more.
func (a *agent) shutdown(ctx, grace context.Context) error {
	var err error
	if s := a.session(); s != nil {
		// A session that outlives the daemon is let go of here too, as its
		// machine does at DrainBegun, which a delivery under way may hold up
		// until the deadline would force it: a person's session is never
		// killed by a stop. On a goroutine of its own: a Close that hangs is
		// what awaitExit's bound is for.
		go a.letGoLasting(ctx, s)
		err = a.awaitExit(ctx, s)
	}
	// What the conversation posted as it went (its exit) is the machine's
	// before the actor closes, which would drop it.
	_ = a.actor.Inspect(grace, func(fsm.View[agentfsm.State], *agentfsm.Ctx) {})
	if cerr := a.actor.Close(grace); cerr != nil {
		a.m.opts.Logger.Error("agents: an agent's work outlived the drain", "agent", a.id, "err", cerr)
		if a.status.Load().Ended {
			cerr = fmt.Errorf("agents: ended agents still being cleaned up: %w", cerr)
		} else {
			cerr = fmt.Errorf("agents: agent %s's work outlived the drain: %w", a.id, cerr)
		}
		return errors.Join(err, cerr)
	}
	a.flush(grace)
	return err
}

// letGoLasting lets go of s, once, if it outlives the daemon, and queues
// again what it held (no exit comes to requeue it). It reports whether s
// is such a session.
func (a *agent) letGoLasting(ctx context.Context, s *session) bool {
	l, ok := s.lasting()
	if !ok {
		return false
	}
	s.letGo.Do(func() {
		if s.hasExited() {
			return
		}
		_ = l.Close()
		a.m.requeue(ctx, a.id, s.conv.Undelivered())
	})
	return true
}

// awaitExit waits for s to exit. Once ctx is done a conversation not yet
// stopped is forced (its graceful stop may not return at all, if the
// harness ignores it), and one that still hasn't exited ForceStopGrace
// later is reported, so the daemon never waits on a harness for ever.
func (a *agent) awaitExit(ctx context.Context, s *session) error {
	select {
	case <-s.exited:
		return nil
	case <-ctx.Done():
	}
	force, cancel := context.WithTimeout(context.WithoutCancel(ctx), ForceStopGrace)
	defer cancel()
	go func() { _ = s.conv.Stop(force, true) }()
	select {
	case <-s.exited:
		return nil
	case <-a.m.opts.Clock.After(ForceStopGrace):
		a.m.opts.Logger.Error("agents: a conversation didn't exit when forced to stop", "agent", a.id)
		return fmt.Errorf("agents: agent %s's conversation didn't exit when forced to stop", a.id)
	}
}

// flush writes a record the agent's store couldn't, once, after its actor
// is done.
func (a *agent) flush(ctx context.Context) {
	a.flushOnce.Do(func() {
		_ = a.store.Flush(ctx)
		a.flushOwed(ctx)
	})
}

// maybeStop stops an ended agent's actor once its end's work is done, its
// last record written, no resume it had under way can still land, and its
// last conversation has exited: one a resume brought up after the end is
// being stopped, by work the actor's close would cut short. It runs on the
// actor, after every event of an ended agent (the conversation's
// EventsClosed among them).
func (a *agent) maybeStop() {
	s := a.session()
	if a.over && !a.store.Dirty() && !a.owes() && !a.status.Load().Resuming && (s == nil || s.hasExited()) {
		a.actor.Stop()
	}
}

// actorClock is the injected clock as the actor's: its timers are the
// clock's waits, so a test that moves the clock moves them.
type actorClock struct {
	c interface {
		After(time.Duration) <-chan time.Time
	}
}

func (k actorClock) AfterFunc(d time.Duration, f func()) fsmactor.Timer {
	t := &actorTimer{stop: make(chan struct{})}
	fire := k.c.After(d) // armed now, so time moved after AfterFunc returns is seen
	go func() {
		select {
		case <-fire:
			if t.claim() {
				f()
			}
		case <-t.stop:
		}
	}()
	return t
}

type actorTimer struct {
	mu   sync.Mutex
	done bool
	stop chan struct{}
}

func (t *actorTimer) claim() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.done {
		return false
	}
	t.done = true
	return true
}

func (t *actorTimer) Stop() bool {
	if !t.claim() {
		return false
	}
	close(t.stop)
	return true
}
