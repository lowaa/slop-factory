// Package agents runs slop-bot's agents: one per ticket, for the ticket's
// whole life. The Manager spawns an agent when a ticket becomes eligible,
// turns its harness's events into agent states, delivers messages, nudges an
// agent that stops without saying why, and finishes the agent when it says
// the ticket is done.
package agents

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/transcript"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents/keptworktrees"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents/planlimits"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/briefing"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/fileinput"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/slop-bot/internal/shutdown"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/teamflow"
	"github.com/lowaa/slop-factory/slop-bot/internal/ticketlock"
	"github.com/lowaa/slop-factory/slop-bot/internal/worktree"
	ticketapi "github.com/lowaa/slop-factory/ticketing/api"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Harnesses finds the implementation configured for a harness name.
type Harnesses interface {
	Harness(name string) (harness.AIHarness, bool)
}

// stopEndsSessions says this stop was asked to end the agents' sessions
// (paths.StopEndsAgents).
func (m *Manager) stopEndsSessions() bool {
	if m.opts.Paths == nil {
		return false
	}
	_, err := os.Stat(m.opts.Paths.StopEndsAgents())
	return err == nil
}

// OutlivesRestart says the sessions of harness name run on through a
// daemon restart, for the next daemon to take back.
func (m *Manager) OutlivesRestart(name string) bool {
	h, ok := m.opts.Harnesses.Harness(name)
	return ok && h.Capabilities().OutlivesDaemon && h.Features().Adopt != nil
}

// Worktrees creates and cleans up a ticket's worktrees.
type Worktrees interface {
	Create(ctx context.Context, ticket ident.TicketID, repos []string, primary string) ([]*worktree.Worktree, error)
	Cleanup(ctx context.Context, ticket ident.TicketID, wts []*worktree.Worktree) []*worktree.CleanupResult
	// Check is what Cleanup would keep a worktree for, removing nothing.
	Check(ctx context.Context, ticket ident.TicketID, wt *worktree.Worktree) (*worktree.Findings, error)
	// ForceCleanup discards a worktree whatever it holds, on the user's
	// say-so.
	ForceCleanup(ctx context.Context, ticket ident.TicketID, wt *worktree.Worktree) error
	// Scan lists the ticket worktrees on disk, recorded or not.
	Scan(ctx context.Context) ([]*worktree.Worktree, error)
	// Publish pushes a worktree's work for another machine to carry on, and
	// says what it couldn't.
	Publish(ctx context.Context, ticket ident.TicketID, wt *worktree.Worktree, wip bool) (*worktree.Published, error)
	// Describe is where a worktree's work stands, for a handover.
	Describe(ctx context.Context, wt *worktree.Worktree) (*worktree.Description, error)
	// Prefix is what the ticket's new branches are named under, which its
	// agent is told to keep to.
	Prefix(ctx context.Context, ticket ident.TicketID) (string, error)
	// CurrentBranch is the branch a worktree is on, "" when detached.
	CurrentBranch(ctx context.Context, wt *worktree.Worktree) (string, error)
}

// Config is the config in force, read afresh at each use: a reload or an
// override changes it under a running manager (liveconfig.Live). A
// *config.Config is one that never changes.
type Config interface {
	Current() *config.Config
}

// Options are the Manager's dependencies.
type Options struct {
	Files  fileinput.Target
	Config Config
	// Concurrency is the limits the pools admit by, read at every
	// admission: the file's (Config itself), or with the user's runtime
	// overrides over them (concurrency.Limits).
	Concurrency ConcurrencyLimits
	Paths       *paths.Paths
	State       *state.State
	Tickets     tickets.TicketingSystem
	// CursorKey is the ticket feed's entry in state.db's cursors, the
	// system's own (backends.Backend.CursorKey).
	CursorKey string
	// Machine is this installation, which claims the tickets it works.
	Machine   ident.MachineID
	Harnesses Harnesses
	Worktrees Worktrees
	// User is who slop-bot runs for: eligible tickets are assigned to them.
	User tickets.UserID
	// RequireAssignment stops work when a remote owner takes it back.
	RequireAssignment bool
	Logger            *slog.Logger
	Clock             clock.Clock
	// CLI is the absolute path agents run slop-bot by.
	CLI string
	// CLIReference is the briefing's command list, generated from the CLI's
	// command tree so it can't drift from it.
	CLIReference briefing.Commands
	// StartTimeout bounds starting or resuming one agent, git and the
	// harness's handshake included; zero means DefaultStartTimeout.
	StartTimeout time.Duration
	// Transcripts keeps an agent's transcript once it ends.
	Transcripts Retainer
	// Credentials issues the tokens agents call slop-bot with
	// (control.AgentTokens).
	Credentials Credentials
	// Reviews finds tickets' reviews; nil finds none.
	Reviews Reviews
	// Projects resolves a repo to its GitHub project (githubapi.Projects);
	// nil knows none.
	Projects Projects
}

// Projects says where a repo is on GitHub.com, as owner/repo in lowercase.
type Projects interface {
	Of(ctx context.Context, r *config.Repo) (string, error)
}

// ConcurrencyLimits is the concurrency limits in force now.
type ConcurrencyLimits interface {
	ConcurrencyLimits() config.Concurrency
}

// Credentials issues agents' tokens. state.db keeps only a token's hash, so
// a resumed or attached agent is issued a new one. The hash must be what the
// socket's auth looks a token up by (control.AgentTokens). The token reaches
// the agent's harness under api.AgentTokenEnv, which the CLI reads: the
// variable is the wire's, not the issuer's, to choose.
type Credentials interface {
	// Issue is a new token and the hash state.db keeps of it.
	Issue() (token, hash string, err error)
}

// agentStates is where an agent's state moves are recorded (state.Agents).
type agentStates interface {
	SetState(ctx context.Context, t *state.Transition) (bool, error)
}

// slotQueueStore is where the slot queue is kept (state.Queue).
type slotQueueStore interface {
	PushFront(ctx context.Context, pool state.Pool, ticket ident.TicketID) error
	Remove(ctx context.Context, ticket ident.TicketID) (bool, error)
}

// Retainer copies an ended agent's transcript to where slop-bot keeps it,
// and reads it, from the harness or from there (store.Library).
type Retainer interface {
	Retain(ctx context.Context, a *state.Agent) error
	Read(ctx context.Context, a *state.Agent) ([]transcript.Entry, error)
}

// DefaultStartTimeout is Options.StartTimeout's default: generous, since a
// harness's first start may install or update itself.
const DefaultStartTimeout = 2 * time.Minute

// Manager runs every agent. It is a lifecycle component: Start resumes the
// agents that were running and starts scheduling; Stop stops them.
type Manager struct {
	// flow says which tickets are in the team workflow; nil, none.
	flow *teamflow.Membership
	// workflowInUse is set from each scheduler pass's workflow rows, so the
	// role pools admit explicit workflow tickets even when the new-ticket
	// default (workflow.enabled) is off.
	workflowInUse atomic.Bool

	opts *Options
	// states records the agents' state moves: opts.State's, but its own
	// seam, so a test can hold a move's record and see what waits for it.
	states agentStates
	// ticketAgents is opts.State's, but its own field, for a test to act
	// between the scheduler's reads.
	ticketAgents ticketAgents
	// queue keeps the slot queue: opts.State's, its own seam so a test can
	// hold a write.
	queue slotQueueStore

	// The components an agent's effects run on (see wire): what the agent
	// machine will hand its work to, one effect each.
	handOver *handOver
	deliver  *deliverer
	recovery *recovery
	sweep    *sweeper
	notices  *noticeSettler
	verbs    *agentVerbs
	// agentDeps is what every agent's runner uses (agentDeps).
	agentDeps *agentDeps

	// slots owns the pool: agents, slot queue, parked agents, starts in
	// flight, streams and the stop's phase (pool.go).
	slots *slotScheduler
	// startBusy, set by tests, runs when a caller finds its ticket's start
	// in flight: a start on the caller's goroutine (claimStart), or an
	// agent's call that waits for its own start (awaitStart).
	startBusy func(ident.TicketID)
	// parkChosen, set by tests, runs when a park's agent has had
	// ParkChosen, before the park reads what came of it.
	parkChosen func(id ident.AgentID)
	// afterReopen, set by tests, runs in reopenWithMessage once the ticket
	// is open and before its last agent is armed.
	afterReopen func()
	// slotRefused, set by tests, runs on the scheduler's goroutine when a
	// pass finds no slot for a ticket, before it offers the next.
	slotRefused func(ident.TicketID)

	// runLoop, set by tests, runs the scheduler's loop in place of
	// schedulerLoop.run, for passes that come only when the test asks.
	runLoop func(*schedulerLoop)

	// host is the host's state in force, nil until Start loads it; hostMu
	// makes a change of it one step with its record (hostservice.go).
	hostMu sync.Mutex
	host   *state.HostService

	// limits is each harness's plan windows and the holds they make
	// (limits.go); wire builds it, Start loads it.
	limits *planlimits.Book
	// kept lists and cleans the recorded worktrees (worktrees.go); wire
	// builds it.
	kept *keptworktrees.Keeper
	// outageTold is whether the user has been told of the outage under way
	// (network.go). Only the scheduler goroutine touches it, once started.
	outageTold bool
	// overfull is the pools over their limit (overfull.go). Only the
	// scheduler goroutine touches it.
	overfull overfull
	// spawning fences the config changes that take a harness or repo away
	// (Reconfigure, the write side) from the starts that may be about to
	// use one (createAgent, the read side).
	spawning sync.RWMutex
	// background is which tickets run on spare capacity only (background.go).
	background *backgroundTickets
	// wake fires when the earliest held harness's window resets, at
	// wakeTime; only the scheduler goroutine touches them.
	wake     <-chan time.Time
	wakeTime time.Time
	// syncLocks serialise keeping an agent in step with its ticket, per
	// ticket: the scheduler does it on every ticket event and a finished
	// start does it once, and two at once on one ticket would both release
	// it, or both start its work. Different tickets don't wait on each
	// other, nor on each other's remote ticket reads.
	syncLocks ticketlock.Locks

	// base is cancelled by Stop, so a start in flight gives up rather than
	// holding the stop.
	base       context.Context
	cancelBase context.CancelFunc
	// starts are the goroutines starting or resuming agents, which Stop
	// waits for. Each Add happens before Stop waits: on the slotScheduler,
	// while not stopping.
	starts sync.WaitGroup

	kick chan struct{}
	stop chan struct{}
	done chan struct{}
	// swept is closed when the lease sweeper has stopped.
	swept chan struct{}
	// stopped is closed when the first Stop returns, with its result in
	// stopErr.
	stopped chan struct{}
	stopErr error
	// exited is closed once everything Stop stopped has really gone (see
	// Exited).
	exited chan struct{}
}

// New makes a Manager; nothing runs until Start. Its slotScheduler runs
// from Start until Stop has finished, or until a Start that fails.
func New(opts *Options) (*Manager, error) {
	if opts == nil || opts.Config == nil || opts.Concurrency == nil || opts.Paths == nil || opts.State == nil || opts.Tickets == nil ||
		opts.CursorKey == "" || opts.Machine == "" ||
		opts.Harnesses == nil || opts.Worktrees == nil || opts.Logger == nil || opts.Clock == nil || opts.Transcripts == nil ||
		opts.Credentials == nil {
		return nil, errors.New("agents: New is missing a dependency")
	}
	return newManager(opts), nil
}

// Flow is the team workflow service: the one place to ask whether a ticket
// is in the workflow and to send it a chart event.
func (m *Manager) Flow() *teamflow.Membership { return m.flow }

// checkLegacyWorkflow refuses to start the workflow while state.db still
// holds rows from the old slop-bot stage machine. Those rows are not read
// or migrated here; the message says so plainly rather than ignoring them.
//
// compat-shim: remove after 2027-02-01, the row check only (the ticket
// server check stays), with daemon.checkLegacyWorkflowBeforeOpen and a
// migration dropping workflow_tickets (debt 144).
func (m *Manager) checkLegacyWorkflow(ctx context.Context) error {
	if !m.cfg().WorkflowDefaultsOn() {
		return nil
	}
	if m.opts.Tickets != nil {
		if _, err := m.opts.Tickets.ListWorkflows(ctx, false); errors.Is(err, ticketapi.ErrUnsupported) {
			return errors.New("slop-bot: the workflow is enabled, but the ticket server is older and has no workflow support: upgrade the ticket server first")
		}
	}
	if m.opts.State == nil || m.opts.State.WorkflowJournal == nil {
		return nil
	}
	ids, err := m.opts.State.WorkflowJournal.LegacyTicketIDs(ctx)
	if err != nil {
		return err
	}
	if len(ids) > 0 && m.opts.Tickets != nil {
		ids, err = teamflow.ActiveLegacyRows(ctx, m.opts.Tickets, ids)
		if err != nil {
			return fmt.Errorf("slop-bot: checking the old workflow rows against ticketing: %w", err)
		}
	}
	if len(ids) > 0 {
		path := ""
		if m.opts.Paths != nil {
			path = m.opts.Paths.StateDB()
		}
		return state.LegacyWorkflowError(len(ids), path)
	}
	return nil
}

// cfg is the config in force.
func (m *Manager) cfg() *config.Config { return m.opts.Config.Current() }

// Reconfigure runs fn with no agent being created. A start holds the other
// side from looking its harness up until its agent's record is in
// state.db, worktrees made, so what fn reads of the live agents is every
// one there is, and none starts on a harness or repo fn takes away.
func (m *Manager) Reconfigure(fn func() error) error {
	m.spawning.Lock()
	defer m.spawning.Unlock()
	return fn()
}

// newManager is New, unchecked: its slotScheduler runs until everything
// Stop stopped has gone (see watchExit).
func newManager(opts *Options) *Manager {
	if opts.Reviews == nil {
		opts.Reviews = noReviews{}
	}
	base, cancel := context.WithCancel(context.Background())
	m := &Manager{
		opts:       opts,
		background: newBackgroundTickets(), overfull: overfull{},
		base:       base,
		cancelBase: cancel,
		kick:       make(chan struct{}, 1),
		stop:       make(chan struct{}),
		done:       make(chan struct{}),
		swept:      make(chan struct{}),
		stopped:    make(chan struct{}),
		exited:     make(chan struct{}),
	}
	m.slots = newSlotScheduler(m)
	m.wire()
	return m
}

// wire builds the components over opts' stores. A manager made without a
// state.db (a test of the scheduling rules alone) gets components with no
// stores, which only what touches a store would find; a test that gives it
// one later wires it again.
func (m *Manager) wire() {
	var (
		agents   *state.Agents
		messages *state.Messages
		grants   *state.MergeGrants
	)
	if st := m.opts.State; st != nil {
		if st.WorkflowJournal != nil && m.opts.Tickets != nil {
			m.flow = teamflow.New(teamflow.Options{
				Tickets: m.opts.Tickets, Journal: st.WorkflowJournal,
				Sessions: st.WorkflowSessions, Machine: m.opts.Machine,
				Effects: m, Logger: m.opts.Logger,
			})
		}
		m.states, m.ticketAgents, m.queue = st.Agents, st.Agents, st.Queue
		agents, messages, grants = st.Agents, st.Messages, st.MergeGrants
	}
	m.limits = m.newPlanLimits()
	m.kept = m.newKeeper(agents)
	m.handOver = m.newHandOver(agents)
	m.deliver = m.newDeliverer(messages)
	m.recovery = m.newRecovery(agents)
	m.notices = m.newNoticeSettler(agents, messages, grants)
	m.sweep = m.newSweeper(agents, messages)
	m.verbs = m.newAgentVerbs(agents, messages)
	m.agentDeps = m.newAgentDeps(&agentStores{records: agents, messages: messages, grants: grants, tickets: m.opts.Tickets})
}

// Start resumes live agents, each on its own goroutine (a parked one stays
// parked until it has work), and starts the scheduler.
func (m *Manager) Start(ctx context.Context) (err error) {
	defer func() {
		if err != nil {
			// Nothing will Stop a component whose Start failed.
			m.slots.close()
		}
	}()
	m.slots.start()
	// One left by a stop whose CLI died before removing it would end the
	// next restart's sessions.
	if m.opts.Paths != nil {
		_ = os.Remove(m.opts.Paths.StopEndsAgents())
	}
	if err := m.checkLegacyWorkflow(ctx); err != nil {
		return err
	}
	if err := m.limits.Load(ctx); err != nil {
		return err
	}
	if m.outageTold, err = m.opts.State.Settings.OutageTold(ctx); err != nil {
		return err
	}
	if err := m.loadHost(ctx); err != nil {
		return err
	}
	// Before any resume: a resuming agent takes its place in the queue.
	if err := m.loadQueue(ctx); err != nil {
		return err
	}
	// Before any agent resumes: deliver or retry whatever the workflow row
	// and slop-bot's journal still owe, and rebuild the role journal from
	// the ticketing rows (read only: their workers/approved commits stay).
	if m.flow != nil {
		if err := m.flow.Resume(ctx); err != nil {
			return err
		}
	}
	// Before any start or resume can make a worktree of its own.
	m.kept.SweepUnrecorded(ctx)
	m.reconcileWorktreeBranches(ctx)
	if err := m.resumeAll(ctx); err != nil {
		return err
	}
	go m.runSchedulers(m.opts.Clock.NewTicker(ReconcileEvery))                       // #nosec G118 -- the scheduler outlives Start's ctx; Stop ends it
	go m.sweep.run(m.base, m.opts.Clock.NewTicker(m.sweep.every()), m.stop, m.swept) // #nosec G118 -- like the scheduler, it runs until Stop
	m.Kick()
	return nil
}

// Stop has each agent finish its current turn and stop, so it can be
// resumed by id when the daemon starts again. Starts in flight are
// abandoned. ctx bounds the wait: past it, the agents are forced to stop
// rather than waited for, and what is still settling gets ForceStopGrace
// more; Stop returns ctx's error, and names what didn't finish. A second
// Stop waits for the first, within its own ctx, and returns its result.
func (m *Manager) Stop(ctx context.Context) error {
	// Stopping from here, so a turn that ends starts nothing new; adopt
	// tells the agents that starts in flight bring.
	if !m.slots.beginStop() {
		// Not nil while the first is still stopping: the daemon would close the
		// databases under it.
		if err := waitCtx(ctx, m.stopped); err != nil {
			return err
		}
		return m.stopErr
	}
	m.stopErr = m.stopAll(ctx)
	if m.stopErr == nil {
		// Everything has gone (the daemon goes on without waiting for
		// Exited), so the pool with it: a tell through the socket, which
		// outlives the agents, then finds no agent and writes nothing to a
		// state.db being closed.
		m.slots.close()
	}
	close(m.stopped)
	return m.stopErr
}

func (m *Manager) stopAll(ctx context.Context) error {
	close(m.stop)
	m.cancelBase()
	// Past ctx, what is still settling gets ForceStopGrace more: starts
	// were cancelled with the base context and give up fast, and an ended
	// agent's cleanup writes to the stores the daemon closes next.
	grace, cancelGrace := m.graceAfter(ctx)
	defer cancelGrace()
	// A wait cut short by ctx doesn't skip the agents: they are still
	// stopped below, and with ctx done that forces them, rather than
	// leaving harnesses running once the daemon has gone.
	err := waitCtx(ctx, m.done)
	var late []error
	// The sweeper is waited for whatever the scheduler did: it writes to
	// state.db, and its sweep in flight ends with the base context.
	if werr := waitCtx(grace, m.swept); werr != nil {
		late = append(late, fmt.Errorf("agents: the lease sweeper still running: %w", werr))
	}
	if werr := waitGroup(grace, &m.starts); werr != nil {
		late = append(late, fmt.Errorf("agents: starts still in flight: %w", werr))
	}
	// Only now is the set of agents final: a start that was in flight has
	// adopted its agent, or given up, and the fence keeps one still going
	// past the grace from adopting one after this look. An agent that
	// ended and is still being cleaned up is among them, and is waited for
	// before the daemon closes the databases under it.
	agents := m.slots.fence()
	go m.watchExit(agents) // #nosec G118 -- it outlives Stop by design: Exited says when everything has gone
	// Each shutdown is bounded (by ctx, then ForceStopGrace, then grace),
	// so this is.
	errs := make([]error, len(agents))
	var wg sync.WaitGroup
	for i, a := range agents {
		wg.Go(func() { errs[i] = a.shutdown(ctx, grace) })
	}
	wg.Wait()
	if err == nil {
		// The deadline passed as the agents stopped: some were forced.
		err = ctx.Err()
	}
	return errors.Join(append(append([]error{err}, errs...), late...)...)
}

// Exited is closed once everything Stop stopped has really gone: the
// scheduler, the sweeper, every start, and every agent's actor and what it
// started. Stop gives up on
// them at its deadline and grace, and says so; the daemon waits on this
// (lifecycle.Exiter) before closing the stores they write to.
func (m *Manager) Exited() <-chan struct{} { return m.exited }

// watchExit closes exited once the stop's agents and everything else it
// waited on have gone, however long after Stop that is. Starts are waited
// for before agents: the fence keeps a late one from adding one. An agent
// whose close timed out has the record it couldn't write tried once more
// once it is done.
func (m *Manager) watchExit(agents []*agent) {
	<-m.done
	<-m.swept
	m.starts.Wait()
	for _, a := range agents {
		<-a.actor.Done()
		a.flush(context.Background())
	}
	// The slotScheduler last, and before Exited says so: a tell after the
	// stop can still reach it (the socket outlives the agents) and write
	// the slot queue, and the daemon closes state.db once Exited closes.
	m.slots.close()
	close(m.exited)
}

// graceAfter is a context that ends ForceStopGrace after ctx does, on the
// injected clock: the last bound on what the stop still waits for.
func (m *Manager) graceAfter(ctx context.Context) (context.Context, context.CancelFunc) {
	grace, cancel := context.WithCancel(context.WithoutCancel(ctx))
	go func() {
		select {
		case <-ctx.Done():
		case <-grace.Done():
			return
		}
		select {
		case <-m.opts.Clock.After(ForceStopGrace):
			cancel()
		case <-grace.Done():
		}
	}()
	return grace, cancel
}

// ForceStopGrace bounds the wait for a conversation forced to stop once the
// stop's deadline has passed, and for starts and cleanups still settling:
// what still hasn't finished is reported, not waited on for ever. It is
// part of the daemon's stop budget (shutdown).
const ForceStopGrace = shutdown.Grace

// withTimeout is context.WithTimeout measured on clk, so a fake clock
// drives the deadline: a context's own deadline runs on the wall clock.
func withTimeout(parent context.Context, clk clock.Clock, d time.Duration) (context.Context, context.CancelFunc) {
	return clock.WithDeadline(parent, clk, clk.Now().Add(d))
}

// startTimeout is Options.StartTimeout, defaulted.
func (m *Manager) startTimeout() time.Duration {
	if m.opts.StartTimeout > 0 {
		return m.opts.StartTimeout
	}
	return DefaultStartTimeout
}

// goStart runs start on its own goroutine, holding a place for ticket's
// agent in pool until it returns (see pool.goStart).
func (m *Manager) goStart(ticket ident.TicketID, pool state.Pool, admit admission, start func(context.Context)) bool {
	return m.slots.goStart(ticket, pool, admit, start)
}

// settled gives back ticket's start place, and has the scheduler look
// again.
func (m *Manager) settled(ticket ident.TicketID) {
	m.slots.settled(ticket)
	m.Kick()
}

func (m *Manager) isStarting(ticket ident.TicketID) bool { return m.slots.isStarting(ticket) }

func waitCtx(ctx context.Context, done <-chan struct{}) error {
	// Done first: with both ready, select picks at random.
	select {
	case <-done:
		return nil
	default:
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func waitGroup(ctx context.Context, wg *sync.WaitGroup) error {
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	return waitCtx(ctx, done)
}

// Kick asks the scheduler to look again.
func (m *Manager) Kick() {
	select {
	case m.kick <- struct{}{}:
	default:
	}
}

// runner is the live agent id (see slotScheduler.runner).
func (m *Manager) runner(id ident.AgentID) (*agent, bool) { return m.slots.runner(id) }

// agentOf is agent id while its machine runs, whatever it is doing.
func (m *Manager) agentOf(id ident.AgentID) (*agent, bool) { return m.slots.agentOf(id) }

// forget drops a gone agent, which mustn't hold its pool's queue.
func (m *Manager) forget(id ident.AgentID) {
	m.slots.forget(id)
	m.Kick()
}

// event records something for `slop-bot events` and the tests that follow it.
func (m *Manager) event(ctx context.Context, typ string, agent ident.AgentID, ticket ident.TicketID, payload any) {
	if err := m.appendEvent(ctx, typ, agent, ticket, payload); err != nil {
		m.opts.Logger.Warn("agents: recording an event", "type", typ, "err", err)
	}
}

// appendEvent is event, giving back a failure.
func (m *Manager) appendEvent(ctx context.Context, typ string, agent ident.AgentID, ticket ident.TicketID, payload any) error {
	var raw json.RawMessage
	if payload != nil {
		b, err := json.Marshal(payload)
		if err == nil {
			raw = b
		}
	}
	_, err := m.opts.State.Events.Append(ctx, &state.NewEvent{Type: state.EventType(typ), Agent: agent, Ticket: ticket, Payload: raw})
	return err
}

// retain keeps an ended agent's transcript, because the harness prunes its
// own. A failure costs the copy, not the ending, so it's told, not
// returned.
func (m *Manager) retain(ctx context.Context, id ident.AgentID) {
	a, err := m.opts.State.Agents.Get(ctx, id)
	if err == nil {
		err = m.opts.Transcripts.Retain(ctx, a)
	}
	// An agent that never got a conversation going has nothing to keep;
	// one that did and has no transcript is worth knowing about.
	if errors.Is(err, transcript.ErrNotFound) && a != nil && a.ConversationID == "" {
		return
	}
	if err != nil {
		m.opts.Logger.Warn("agents: retaining a transcript", "agent", id, "err", err)
		m.tellUser(ctx, id, fmt.Sprintf("agent %s's transcript couldn't be kept: %v", id, err))
		return
	}
	m.event(ctx, EventRetained, id, a.Ticket, nil)
}

// TellUser puts a system message from slop-bot in the user's inbox.
func (m *Manager) TellUser(ctx context.Context, body string) { m.tellUser(ctx, "", body) }

// tellUser puts a system message in the user's inbox.
func (m *Manager) tellUser(ctx context.Context, from ident.AgentID, body string) {
	if err := m.queueUserNote(ctx, from, body); err != nil {
		m.opts.Logger.Warn("agents: telling the user", "err", err)
	}
}

// tellUserOnce is tellUser for a notice that may repeat while nothing has
// changed (state.Messages.EnqueueOnce).
func (m *Manager) tellUserOnce(ctx context.Context, from ident.AgentID, body string) {
	if err := m.queueUserNoteOnce(ctx, from, body); err != nil {
		m.opts.Logger.Warn("agents: telling the user", "err", err)
	}
}

// queueUserNote is tellUser, giving back a failure to queue the message:
// one not queued isn't logged as told.
// queueUserNote is tellUser, giving back a failure to queue the message:
// one not queued isn't logged as told.
func (m *Manager) queueUserNote(ctx context.Context, from ident.AgentID, body string) error {
	if _, err := m.opts.State.Messages.Enqueue(ctx, userNote(from, body)); err != nil {
		return err
	}
	m.userTold(ctx, from, body)
	return nil
}

// UserTold logs that slop-bot's own note is in the user's inbox, for one
// that another store put there.
func (m *Manager) UserTold(ctx context.Context, body string) { m.userTold(ctx, "", body) }

func (m *Manager) userTold(ctx context.Context, from ident.AgentID, body string) {
	m.event(ctx, EventUserTold, from, "", &api.UserToldPayload{Body: body})
}

// queueUserNoteOnce is tellUserOnce, giving back a failure to queue the
// message. One that already stands isn't logged as told again.
func (m *Manager) queueUserNoteOnce(ctx context.Context, from ident.AgentID, body string) error {
	queued, err := m.opts.State.Messages.EnqueueOnce(ctx, userNote(from, body))
	if err != nil || !queued {
		return err
	}
	m.userTold(ctx, from, body)
	return nil
}

// userNote is a system message to the user about agent from, or from
// slop-bot itself when that is empty.
func userNote(from ident.AgentID, body string) *state.NewMessage {
	sender := state.UserParty
	if from != "" {
		sender = state.AgentParty(from)
	}
	return &state.NewMessage{From: sender, To: state.UserParty, Kind: state.KindSystem, Body: body}
}

// notifyStall tells the epic lead when one of its child agents goes quiet
// mid-turn, so the lead can interrupt or steer it without waiting for a
// person. Tickets without a parent or workflow lead don't take this path.
func (m *Manager) notifyStall(ctx context.Context, from ident.AgentID, ticket ident.TicketID, after, tool string) error {
	t, err := m.opts.Tickets.Get(ctx, ticket)
	if err != nil || t.Parent == "" {
		return nil
	}
	et, err := m.opts.Tickets.Get(ctx, t.Parent)
	if err != nil {
		return nil
	}
	if m.flow == nil {
		return nil
	}
	ewf, err := m.flow.Of(ctx, t.Parent)
	if err != nil || ewf == nil {
		return nil
	}
	last := ""
	if tool != "" {
		last = fmt.Sprintf(" (last tool: %s)", tool)
	}
	msg := fmt.Sprintf("Agent %s on child ticket %s has gone quiet for %s mid-turn%s. "+
		"If it is stuck in a tool, `slop-bot tell --interrupt %s \"...\"` stops the turn and steers it; "+
		"otherwise check what is blocking it.", from, ticket, after, last, from)
	return m.notifyOwner(ctx, ownerNote{from: ident.UserPrincipal(), ticket: et, wf: ewf, role: briefing.RoleLead, msg: msg})
}

// newAgentID is t<ticket>-<64 random bits>: unique across every machine
// that works the ticket, not just this one, since a remote system records
// which agent filed a ticket or added a blocker, and lets an agent change
// only what it did itself. The ticket is spelt path-safe, as in worktree
// names, because agent ids name files too.
func newAgentID(ticket ident.TicketID) (ident.AgentID, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return ident.AgentID(fmt.Sprintf("t%s-%s", ident.PathSafe(ticket), hex.EncodeToString(b))), nil
}

// Event types the Manager records: api's vocabulary, which the CLI reads.
const (
	EventSpawned      = string(api.EventSpawned)
	EventResumed      = string(api.EventResumed)
	EventState        = string(api.EventState)
	EventDelivered    = string(api.EventDelivered)
	EventQueued       = string(api.EventQueued)
	EventNudged       = string(api.EventNudged)
	EventUserTold     = string(api.EventUserTold)
	EventAsked        = string(api.EventAsked)
	EventFinished     = string(api.EventFinished)
	EventReleased     = string(api.EventReleased)
	EventSpawnFailed  = string(api.EventSpawnFailed)
	EventMisconfigure = string(api.EventMisconfigure)
	EventHeld         = string(api.EventHeld)
	EventUnassigned   = string(api.EventUnassigned)
	EventReassigned   = string(api.EventReassigned)
	EventRetained     = string(api.EventRetained)
)
