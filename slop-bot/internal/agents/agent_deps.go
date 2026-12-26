package agents

import (
	"context"
	"log/slog"
	"math/rand/v2"
	"time"

	"github.com/lowaa/go-server-kit/clock"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/worktree"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// agentDeps is everything an agent's runner uses beyond its own machine:
// the settings it reads, the narrow seams it reads and writes through, the
// components its effects hand work to, and the Manager's work behind
// agentHost. An agent never holds the Manager itself, so what it may reach
// is written down here. wire builds one, shared by every agent.
type agentDeps struct {
	logger *slog.Logger
	clock  clock.Clock
	// stallAfter is how long a conversation may say nothing before it is
	// stalled (0: never); startTimeout bounds a start, resume or sync.
	stallAfter, startTimeout time.Duration
	// jitter draws a TurnEnded's (agentfsm).
	jitter func() float64
	// base is cancelled by Stop: a start or resume under way gives up.
	base context.Context

	stores    *agentStores
	worktrees worktreeCreator
	slots     agentSlots
	deliver   *deliverer
	handOver  *handOver
	recovery  *recovery
	notes     agentNotes
	host      agentHost
	// stopEndsSessions says the daemon's stop is a `service stop`, not a
	// restart: sessions nobody can join are ended rather than let go of.
	stopEndsSessions func() bool
}

// worktreeCreator makes a ticket's worktrees (Worktrees).
type worktreeCreator interface {
	Create(ctx context.Context, ticket ident.TicketID, repos []string, primary string) ([]*worktree.Worktree, error)
}

// agentSlots is the pool as an agent's effects use it (slotScheduler).
type agentSlots interface {
	enqueue(a *agent)
	dequeue(id ident.AgentID)
	forget(id ident.AgentID)
	goRecover(a *agent)
	drop(a *agent)
	claimed(id ident.AgentID) bool
	answer(a *agent, want intent) bool
	keep(a *agent, live bool) bool
	paused(ticket ident.TicketID) bool
}

// agentNotes is how an agent's effects record events and tell the user
// (notifier).
type agentNotes interface {
	event(ctx context.Context, typ string, agent ident.AgentID, ticket ident.TicketID, payload any)
	appendEvent(ctx context.Context, typ string, agent ident.AgentID, ticket ident.TicketID, payload any) error
	queueUserNote(ctx context.Context, from ident.AgentID, body string) error
	queueUserNoteOnce(ctx context.Context, from ident.AgentID, body string) error
}

// agentHost is the Manager's work an agent's effects hand on: what spans
// agents or tickets (the scheduler, the ticket's status, a start's claim on
// its ticket) and so isn't the agent's to do itself.
type agentHost interface {
	Kick()
	forget(id ident.AgentID)
	notifyStall(ctx context.Context, from ident.AgentID, ticket ident.TicketID, after, tool string) error
	reportLimit(ctx context.Context, name string, l *harness.Limit)
	retain(ctx context.Context, id ident.AgentID)
	cleanup(ctx context.Context, id ident.AgentID, ticket ident.TicketID, keepWorktrees bool)
	advanceTo(ctx context.Context, by ident.Principal, id ident.TicketID, target tickets.Status, comment string) (said bool, err error)
	commentsApart() bool
	shared() bool
	afterGiveUp(ctx context.Context, id ident.AgentID, ticket ident.TicketID, why string) error
	requeue(ctx context.Context, id ident.AgentID, held []*harness.Message)
	requeueHeld(ctx context.Context, held []*harness.Message) error
	claimStart(ctx context.Context, ticket ident.TicketID, pool state.Pool) (context.Context, func(), error)
	takeOn(ctx context.Context, a *agent, s *session) error
	syncNow(ctx context.Context, ticket ident.TicketID)
	reviewPrompt(ctx context.Context, id ident.AgentID, ticket ident.TicketID) (string, int, error)
	recordReviewPrompt(ctx context.Context, id ident.AgentID, ticket ident.TicketID, count int) (bool, error)
}

// newAgentDeps is what m's agents run on, over its options and components
// as wire has them.
func (m *Manager) newAgentDeps(stores *agentStores) *agentDeps {
	return &agentDeps{
		logger: m.opts.Logger, clock: m.opts.Clock,
		stallAfter: m.cfg().Agents.StallAfter.D(), startTimeout: m.startTimeout(),
		jitter: rand.Float64, // #nosec G404 -- it spreads retries, and guards nothing
		base:   m.base,
		stores: stores, worktrees: m.opts.Worktrees, slots: m.slots,
		deliver: m.deliver, handOver: m.handOver, recovery: m.recovery,
		notes: m.notify, host: m, stopEndsSessions: m.stopEndsSessions,
	}
}
