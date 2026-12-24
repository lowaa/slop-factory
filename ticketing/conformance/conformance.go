// Package conformance is the suite every TicketingSystem runs, so that
// local mode and slop-tickets are held to the same rules: the permission
// rules, the blocker graph (lifted from slop-haus's blocker tests), the
// status transitions, claims, paging and conditional writes, and the event
// feed's per-ticket order, resume, gap-freedom and backpressure.
//
// An implementation's test calls Run with a NewBackend: that is the
// contract. RunTotalOrder adds what only a system with one total order
// across tickets keeps (local mode's single SQLite writer); a sharded one
// needn't. The suite tests behaviour only through the TicketingSystem
// interface, and through the optional hooks below, so a failure here is a
// rule the implementation doesn't keep, not a detail of how it keeps it.
package conformance

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Backend is one store of tickets, empty when made.
type Backend interface {
	// Open returns a new TicketingSystem over the backend's store. Every
	// system one Backend opens sees the same tickets and the same feed, the
	// way a restarted daemon sees what the last one left: the suite's resume
	// tests stop one and open the next. Open releases what it opens when
	// the test ends.
	Open(t *testing.T) tickets.TicketingSystem
}

// NewBackend makes an empty Backend enforcing cfg. It is called once per
// test, from a parallel test, so backends must not share a store: a remote
// system gives each a tenant of its own. Empty matters because List and
// CountOutstandingAgentCreated count everything in the store.
//
// The suite takes a backend rather than a system because a system can't be
// restarted (Start runs once), and resuming from a cursor is only proven
// across a real restart.
type NewBackend func(t *testing.T, cfg *tickets.Config) Backend

// WriteHolder is a Backend that can hold one write open part way, for the
// case of a slow write still open while a later one commits: the one that
// catches a feed ordered by when positions were handed out rather than by
// commit. A backend without it skips that case, so implement it.
type WriteHolder interface {
	// HoldComment starts sys.Comment by the user on ticket and returns once
	// its write has done everything but commit, having taken whatever place
	// in the log the system hands out before commit. commit lets it
	// finish, and returns Comment's error.
	HoldComment(t *testing.T, sys tickets.TicketingSystem, ticket ident.TicketID, body string) (commit func() error)
	// SerialisesWrites reports whether other writes wait for a held one
	// (one writer, as SQLite has) rather than commit around it.
	SerialisesWrites() bool
}

type test struct {
	name string
	run  func(t *testing.T, nb NewBackend)
}

// Run runs the contract, each test in parallel on a backend of its own.
func Run(t *testing.T, nb NewBackend) {
	t.Helper()
	run(t, nb, crudTests, statusTests, permissionTests, blockerTests, claimTests, feedTests, workflowTests, workflowLegacyAndLinks)
}

// RunTotalOrder runs the cases that hold only for a system whose feed has
// one order across tickets, matching commit order: exact sequences across
// tickets, and a replay that repeats the cursors it first handed out. Run
// it as well as Run for such a system, so a change that loses the stronger
// order shows.
func RunTotalOrder(t *testing.T, nb NewBackend) {
	t.Helper()
	run(t, nb, totalOrderTests)
}

// RunSharing runs the contract of Ticket.Share. It is apart from Run only
// because a server built before there was sharing is still held to the rest;
// every system in this repo runs it.
func RunSharing(t *testing.T, nb NewBackend) {
	t.Helper()
	run(t, nb, shareTests)
}

// RunReleases runs the contract of a released claim on the feed. It is apart
// from Run only because a server built before releases were on the feed is
// still held to the rest; every system in this repo runs it.
func RunReleases(t *testing.T, nb NewBackend) {
	t.Helper()
	run(t, nb, releaseTests)
}

// RunDependents runs the contract of cancelling a ticket others wait on, each
// case with the ticket outside the team workflow and in it. It is apart from
// Run only because a server built before that took a decision is still held to
// the rest; every system in this repo runs it.
func RunDependents(t *testing.T, nb NewBackend) {
	t.Helper()
	for _, tc := range dependentsTests {
		inBothModes(t, nb, tc.name, tc.run)
	}
	run(t, nb, epicDependentsTests)
}

// RunDependentsRetried is RunDependents for a system that does a write sent
// again under its request id once (tickets.WithRequestID).
func RunDependentsRetried(t *testing.T, nb NewBackend) {
	t.Helper()
	inBothModes(t, nb, "SentAgainIsDoneOnce", (*cancelFixture).sentAgain)
}

func inBothModes(t *testing.T, nb NewBackend, name string, run func(*cancelFixture)) {
	t.Helper()
	for _, m := range cancelModes {
		t.Run("Dependents/workflow="+m.name+"/"+name, func(t *testing.T) {
			t.Parallel()
			run(&cancelFixture{fixture: newFixture(t, nb), mode: m})
		})
	}
}

func run(t *testing.T, nb NewBackend, groups ...[]test) {
	t.Helper()
	for _, group := range groups {
		for _, tc := range group {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				tc.run(t, nb)
			})
		}
	}
}

// fixture is one test's system and the helpers its tests share.
type fixture struct {
	t       *testing.T
	ctx     context.Context
	backend Backend
	sys     tickets.TicketingSystem
}

func newFixture(t *testing.T, nb NewBackend) *fixture {
	return newFixtureWith(t, nb, &tickets.Config{AgentsMaySetUrgent: true})
}

func newFixtureWith(t *testing.T, nb NewBackend, cfg *tickets.Config) *fixture {
	t.Helper()
	b := nb(t, cfg)
	return &fixture{t: t, ctx: t.Context(), backend: b, sys: b.Open(t)}
}

var user = ident.UserPrincipal()

func (f *fixture) create(by ident.Principal, nt *tickets.NewTicket) *tickets.Ticket {
	f.t.Helper()
	created, err := f.sys.Create(f.ctx, by, nt)
	require.NoError(f.t, err)
	return created
}

// ticket is a person's ticket, open.
func (f *fixture) ticket(title string) *tickets.Ticket {
	f.t.Helper()
	return f.create(user, &tickets.NewTicket{Title: title, Status: tickets.StatusOpen})
}

// agent is an agent working a ticket of its own, which a person filed and
// the work on which has started on m1, which holds its claim as a daemon
// does before it starts an agent: a system that several machines reach
// refuses the agent otherwise.
func (f *fixture) agent(name string) ident.Principal {
	f.t.Helper()
	home := f.ticket(name + "'s ticket")
	f.reach(home.ID, tickets.StatusInProgress)
	f.claimed(home.ID)
	return ident.AgentPrincipal(ident.AgentID(name), home.ID)
}

// claimed has m1 hold the ticket's claim.
func (f *fixture) claimed(id ident.TicketID) {
	f.t.Helper()
	_, err := f.sys.Claim(f.ctx, user, id, machine("m1"))
	require.NoError(f.t, err)
}

// filedBy is a ticket agent a filed, which starts preparing.
func (f *fixture) filedBy(a ident.Principal, title string, blockedOn ...ident.TicketID) *tickets.Ticket {
	f.t.Helper()
	return f.create(a, &tickets.NewTicket{Title: title, BlockedOn: blockedOn})
}

func (f *fixture) get(id ident.TicketID) *tickets.Ticket {
	f.t.Helper()
	got, err := f.sys.Get(f.ctx, id)
	require.NoError(f.t, err)
	return got
}

// list is every ticket matching q, paged through.
func (f *fixture) list(q *tickets.Query) ([]*tickets.Ticket, error) {
	return tickets.ListAll(f.ctx, f.sys, q)
}

func (f *fixture) setStatus(by ident.Principal, id ident.TicketID, to tickets.Status) (*tickets.Ticket, error) {
	return f.sys.Update(f.ctx, by, id, &tickets.TicketChange{Status: &to})
}

// pathFromOpen is how the user takes an open ticket to each status.
var pathFromOpen = map[tickets.Status][]tickets.Status{
	tickets.StatusPreparing:     {tickets.StatusPreparing},
	tickets.StatusDiscussion:    {tickets.StatusDiscussion},
	tickets.StatusOpen:          {},
	tickets.StatusInProgress:    {tickets.StatusInProgress},
	tickets.StatusMisconfigured: {tickets.StatusMisconfigured},
	tickets.StatusDone:          {tickets.StatusInProgress, tickets.StatusDone},
	tickets.StatusCancelled:     {tickets.StatusCancelled},
}

// reach has the user move the ticket to status, by way of open, keeping what
// waits on it blocked.
func (f *fixture) reach(id ident.TicketID, status tickets.Status) {
	f.t.Helper()
	if f.get(id).Status != tickets.StatusOpen {
		_, err := f.setStatus(user, id, tickets.StatusOpen)
		require.NoError(f.t, err)
	}
	for _, s := range pathFromOpen[status] {
		_, err := f.setStatus(user, id, s)
		if errors.Is(err, tickets.ErrNeedsDependentsDecision) {
			// Asked for only when it is: a server from before there were
			// decisions takes none.
			_, err = f.sys.Update(f.ctx, user, id, &tickets.TicketChange{Status: &s, Dependents: keepBlocked()})
		}
		require.NoError(f.t, err, "moving %s to %s", id, s)
	}
}

// blockedBy has the user make ticket wait on blocker.
func (f *fixture) blockedBy(ticket, blocker ident.TicketID) {
	f.t.Helper()
	change, err := f.sys.AddBlocker(f.ctx, user, ticket, blocker)
	require.NoError(f.t, err)
	require.True(f.t, change.Changed)
}

func (f *fixture) comments(id ident.TicketID) []tickets.Comment {
	f.t.Helper()
	return f.get(id).Comments
}

func ids(refs []tickets.TicketRef) []ident.TicketID {
	out := []ident.TicketID{}
	for _, r := range refs {
		out = append(out, r.ID)
	}
	return out
}

func ptr[T any](v T) *T { return &v }

// missing is an id no test's backend issues.
const missing ident.TicketID = "999999"
