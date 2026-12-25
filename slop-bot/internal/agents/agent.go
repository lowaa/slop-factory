package agents

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lowaa/go-statechart"
	"github.com/lowaa/go-statechart/chartactor"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentstore"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

type (
	agentActor   = chartactor.Actor[agentfsm.State, agentfsm.Kind, agentfsm.Event, *agentfsm.Ctx, agentfsm.Effect]
	agentConfig  = chartactor.Config[agentfsm.State, agentfsm.Kind, agentfsm.Event, *agentfsm.Ctx, agentfsm.Effect]
	agentWork    = chartactor.Work[agentfsm.State, agentfsm.Event, *agentfsm.Ctx]
	agentStep    = chartactor.Step[agentfsm.State, agentfsm.Event, *agentfsm.Ctx]
	agentHandled = chartactor.Handled[agentfsm.State, agentfsm.Event, *agentfsm.Ctx]
	agentStatus  = agentfsm.Status
	fsmView      = statechart.View[agentfsm.State]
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
	deps    *agentDeps
	id      ident.AgentID
	ticket  ident.TicketID
	harness string
	pool    state.Pool
	actor   *agentActor
	store   *agentstore.Store

	// A move must exclude an attach from its status check until the end
	// is posted. Concurrent attaches still arbitrate through the machine.
	move   sync.RWMutex
	status atomic.Pointer[agentStatus]
	// changed is closed and replaced at each publish, for a waiter (await).
	changedMu sync.Mutex
	changed   chan struct{}

	sessMu sync.Mutex
	sess   *session
	// inPump tracks the conversation events read until the machine has
	// them (caughtUp). catchingUp, a test's, is told as a caller begins to
	// wait on it.
	inPump     pumpProgress
	catchingUp func()

	// The rest is the actor goroutine's alone.
	// end gathers what the step that ends the agent asks of its end: the
	// worktrees cleaned up, then the records that say so (ending).
	end *ending
	// pumping is the generation of the conversation being pumped.
	pumping int
	// afterPublish is what the event's effects asked to run once its status is
	// published (postStep).
	afterPublish postStep
	// onPostStep, a test's, runs first in the next post-step, on the actor
	// with its work.
	onPostStep func(ctx context.Context, w *agentWork)
	// outbox holds the effects' writes that failed, tried again until each
	// lands.
	outbox outbox
	// deliveryRetry tracks a failed delivery's retries so the log says so
	// once per wait, not on every pass.
	deliveryRetry retryLog
	// endDone is closed once the end's work is done (ending).
	endDone chan struct{}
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
	// letGo lets go of a lasting session once (letGoLasting), and
	// closeRefused says its Close refused, so it is stopped instead.
	letGo        sync.Once
	closeRefused bool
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
	a := &agent{deps: m.agentDeps, id: args.id, ticket: args.ticket, harness: args.harness, pool: args.pool,
		changed: make(chan struct{}), endDone: make(chan struct{})}
	a.store, err = agentstore.New(&agentstore.Options{
		Agents: m.states, Definition: def, Logger: m.opts.Logger, Recorded: args.recorded,
		Clock: m.opts.Clock, OnClean: a.maybeStop,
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
		Policy: agentfsm.Policy{
			Nudges: m.cfg().Agents.Nudges, Recoveries: recoveryLimit, HeldRetry: heldRetry, ParkGrace: parkGrace,
			NetworkFirst: networkRetryFirst, NetworkMax: NetworkRetryMax, EmptyTurnAfter: emptyTurnAfter,
		},
	}
	args.recorded.Restore(c)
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
		snap, err := def.Complete(&statechart.Snapshot[agentfsm.State]{Leaves: args.leaves})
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
	a.actor = chartactor.New(&agentConfig{
		Machine: mach, Start: agentfsm.Spawned{When: a.now()}, Runner: a, Clock: actorClock{m.opts.Clock},
		OnError: a.onError,
		Abandoned: func(id chartactor.CallID) (agentfsm.Event, bool) {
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
				a.deps.logger.Error("agents: an agent's machine wouldn't start", "agent", a.id, "err", err)
			}
		}()
	})
}

func (a *agent) now() agentfsm.When { return agentfsm.When{At: a.deps.clock.Now()} }

func (a *agent) onError(ev agentfsm.Event, err error) {
	a.deps.logger.Error("agents: the agent's machine refused an event", "agent", a.id, "event", ev.Kind(), "err", err)
}

// post gives the agent an event, and has no answer to wait for. One for an
// agent whose actor has closed is dropped: it has ended, or the daemon is
// stopping, and the next daemon replays what is stored.
func (a *agent) post(ev agentfsm.Event) {
	_ = a.actor.Post(context.Background(), ev)
}

// call gives the agent an event and waits until it has been handled, for
// its reply: the default (its error) or a Reply's value.
func (a *agent) call(ctx context.Context, build func(id agentfsm.CallID) agentfsm.Event, opts ...chartactor.PostOption) (any, error) {
	return a.actor.Call(ctx, build, opts...)
}

// handled waits until every event the agent was given before it has been
// handled in full: its effects, then its AfterEvent, which publishes its
// status and only then runs the deliveries it asked for (afterEvent).
func (a *agent) handled(ctx context.Context) {
	_ = a.actor.Inspect(ctx, func(fsmView, *agentfsm.Ctx) {})
}

// fire is call for an event that takes no call id.
func (a *agent) fire(ctx context.Context, ev agentfsm.Event, opts ...chartactor.PostOption) error {
	_, err := a.call(ctx, func(agentfsm.CallID) agentfsm.Event { return ev }, opts...)
	if errors.Is(err, chartactor.ErrClosed) || errors.Is(err, chartactor.ErrDropped) {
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
		a.logRefused(h)
	}
	st := agentfsm.StatusOf(h.View, h.Ctx)
	// Any way an agent comes to rest is one a drain of the host waits for;
	// a turn that may be cut is one a ticket no longer the user's is.
	was := a.status.Load()
	if st.Pausable && !was.Pausable || st.Cuttable && !was.Cuttable && a.deps.slots.paused(a.ticket) {
		a.afterPublish.add(agentfsm.KickScheduler{})
	}
	a.publish(&st)
	// The machine has the delivery's outcome, published: a turn it took is
	// the machine's to count now, and a slot it gave back is free.
	if answersClaim(h.Event) && a.deps.slots.answer(a, intentClaim) {
		a.afterPublish.add(agentfsm.KickScheduler{})
	}
	a.runPostStep(ctx, h.Work)
	if st.Ended {
		a.maybeStop()
	}
}

// logRefused says which event a failed one was, and which raised events it
// dropped: the actor handles none of those, so a delivery or a turn's
// move they asked for doesn't happen. Kinds only: an event can carry what
// an agent or the user wrote.
func (a *agent) logRefused(h *agentHandled) {
	args := []any{"agent", a.id, "event", h.Event.Kind(), "err", h.Err}
	if len(h.Unprocessed) > 0 {
		args = append(args, "failed", h.Unprocessed[0].Kind())
	}
	if len(h.Unprocessed) > 1 {
		args = append(args, "dropped", kindsOf(h.Unprocessed[1:]))
	}
	a.deps.logger.Warn("agents: an event the agent's machine couldn't take", args...)
}

func kindsOf(evs []agentfsm.Event) []string {
	out := make([]string, len(evs))
	for i, ev := range evs {
		out[i] = ev.Kind().String()
	}
	return out
}

// answersClaim reports whether ev is the outcome of a delivery that took a
// slot. One that took none can be heard of after a later delivery has
// claimed one: were it to drop that claim, the slot would look free, and go
// to a new agent too.
func answersClaim(ev agentfsm.Event) bool {
	o, ok := ev.(interface{ AnswersClaim() bool })
	return ok && o.AnswersClaim()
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
// of when the stop began (StopBegun's Shutdown), and is waited for here,
// then forced once ctx is done; then the actor is closed, within grace, and
// the record it couldn't write is tried once more.
func (a *agent) shutdown(ctx, grace context.Context) error {
	var err error
	if s := a.session(); s != nil {
		// A session that outlives the daemon is let go of here too, as its
		// machine does at StopBegun, which a delivery under way may hold up
		// until the deadline would force it: a person's session is never
		// killed by a stop. On a goroutine of its own: a Close that hangs is
		// what awaitExit's bound is for.
		go func() {
			if _, ok := s.lasting(); ok && !a.letGoLasting(ctx, s) {
				a.stopSession(ctx, s, false)
			}
		}()
		err = a.awaitExit(ctx, s)
	}
	// What the conversation posted as it went (its exit) is the machine's
	// before the actor closes, which would drop it.
	a.handled(grace)
	if cerr := a.actor.Close(grace); cerr != nil {
		a.deps.logger.Error("agents: an agent's work outlived the stop", "agent", a.id, "err", cerr)
		if a.status.Load().Ended {
			cerr = fmt.Errorf("agents: ended agents still being cleaned up: %w", cerr)
		} else {
			cerr = fmt.Errorf("agents: agent %s's work outlived the stop: %w", a.id, cerr)
		}
		return errors.Join(err, cerr)
	}
	a.flush(grace)
	return err
}

// letGoLasting lets go of s, once, if it outlives the daemon, and queues
// again what it held (no exit comes to requeue it). It reports whether s
// was let go of: not when it doesn't outlive the daemon, nor when its
// Close refused (a programmatic session caught where it can't be carried
// over), and the caller stops it instead.
func (a *agent) letGoLasting(ctx context.Context, s *session) bool {
	l, ok := s.lasting()
	if !ok {
		return false
	}
	s.letGo.Do(func() {
		if s.hasExited() {
			return
		}
		if !s.caps.Joinable && a.deps.stopEndsSessions != nil && a.deps.stopEndsSessions() {
			// A person may be in a joinable one, which no stop ends.
			s.closeRefused = true
			return
		}
		if err := l.Close(); err != nil && !s.caps.Joinable {
			a.deps.logger.Warn("agents: couldn't let go of a session to outlive the daemon; stopping it", "agent", a.id, "err", err)
			s.closeRefused = true
			return
		}
		a.deps.host.requeue(ctx, a.id, s.conv.Undelivered())
	})
	return !s.closeRefused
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
	force, cancel := withTimeout(context.WithoutCancel(ctx), a.deps.clock, ForceStopGrace)
	defer cancel()
	go func() { _ = s.conv.Stop(force, true) }()
	select {
	case <-s.exited:
		return nil
	case <-force.Done():
		a.deps.logger.Error("agents: a conversation didn't exit when forced to stop", "agent", a.id)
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
	if a.status.Load().Over && !a.store.Dirty() && !a.owes() && !a.status.Load().Resuming && (s == nil || s.hasExited()) {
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

func (k actorClock) AfterFunc(d time.Duration, f func()) chartactor.Timer {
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
