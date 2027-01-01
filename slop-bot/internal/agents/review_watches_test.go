package agents_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/forge"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

const watchedPR = "https://github.com/example/app/pull/34"

type reviewChecks struct {
	stored []state.Review
	check  func(context.Context, ident.TicketID, string) (*state.Review, error)
	pull   func(context.Context, ident.TicketID, string) (*forge.Review, error)
}

func (r *reviewChecks) Check(ctx context.Context, id ident.TicketID, url string) (*state.Review, error) {
	return r.check(ctx, id, url)
}

func (r *reviewChecks) PullRequest(ctx context.Context, id ident.TicketID, url string) (*forge.Review, error) {
	if r.pull != nil {
		return r.pull(ctx, id, url)
	}
	return nil, nil
}
func (r *reviewChecks) Refresh(context.Context, ident.TicketID) []state.Review { return r.stored }
func (*reviewChecks) RefreshSoon(ident.TicketID)                               {}

func (f *fixture) readyForReview() (*fake.Session, ident.Principal) {
	f.t.Helper()
	s, _, p := f.openAndStarted("upstream")
	f.turn(s, func() { require.NoError(f.t, f.mgr.ReadyToMerge(f.ctx(), p, watchedPR)) })
	f.await(agents.EventState, toState(state.StateWaitingMerge))
	return s, p
}

func TestReviewPollAfterRestartWakesWithoutFinishing(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	_, p := f.readyForReview()
	downstream := f.file("downstream", func(nt *tickets.NewTicket) {
		nt.Status = tickets.StatusOpen
		nt.BlockedOn = []ident.TicketID{p.Ticket}
	})
	// A manual cache refresh before the next daemon starts must not swallow
	// the transition. A branch lookup might already find another PR.
	merged := &state.Review{Ticket: p.Ticket, Repo: "app", URL: watchedPR, Number: 34, State: "merged"}
	f.restartWith(func() {
		require.NoError(t, f.state.Reviews.Put(f.ctx(), merged))
		f.reviews = &reviewChecks{check: func(_ context.Context, id ident.TicketID, url string) (*state.Review, error) {
			if id != p.Ticket || url != watchedPR {
				t.Errorf("checked %s on %s", url, id)
			}
			return merged, nil
		}}
	})
	resumed := f.session()
	require.True(t, resumed.Resumed)
	f.mgr.WaitStarts()
	f.clock.Advance(agents.ReconcileEvery)
	got := f.user(resumed)
	require.Contains(t, got.Text, watchedPR+" is merged")
	require.False(t, f.mergeGranted(p.Ticket))
	require.Equal(t, tickets.StatusInProgress, f.ticket(p.Ticket).Status)
	require.Len(t, f.ticket(downstream.ID).BlockedBy, 1)
	f.mgr.CheckWaitingReviews(f.ctx())
	require.Equal(t, 1, f.systemMessages(p.Agent, watchedPR+" is merged"))
	f.turn(resumed, func() { require.NoError(t, f.mgr.Done(f.ctx(), p, "verified")) })
	f.await(agents.EventFinished, of(p.Agent))
	require.Empty(t, f.ticket(downstream.ID).BlockedBy)
}

func TestReviewPollRetriesAndResumesAParkedWaiterOnASlot(t *testing.T) {
	t.Parallel()
	f := newFixture(t, twoLive)
	status := "open"
	var failed error
	f.restartWith(func() {
		f.reviews = &reviewChecks{check: func(context.Context, ident.TicketID, string) (*state.Review, error) {
			if failed != nil {
				return nil, failed
			}
			return &state.Review{URL: watchedPR, State: status}, nil
		}}
	})
	first, p := f.readyForReview()
	f.clock.Advance(time.Minute)
	f.waitingAgent("second", nil)
	f.file("third", nil)
	f.await(agents.EventParked, of(p.Agent))
	busy := f.session()
	f.user(busy)
	f.do(busy, fake.Command{Cmd: fake.CmdTurnStart})
	ctx := f.ctx()
	f.mgr.CheckWaitingReviews(ctx)
	failed = errors.New("review unavailable")
	f.mgr.CheckWaitingReviews(ctx)
	require.Zero(t, f.pending(p.Agent))
	failed = nil
	status = "closed"
	f.mgr.CheckWaitingReviews(ctx)
	f.mgr.CheckWaitingReviews(ctx)
	require.Equal(t, 1, f.pending(p.Agent))
	require.True(t, f.mgr.IsParked(p.Agent))
	a := f.agentFor(f.ticketTitled("third"))
	f.ask(ident.AgentPrincipal(a.ID, a.Ticket))
	f.do(busy, fake.Command{Cmd: fake.CmdTurnEnd})
	resumed := f.session()
	require.Equal(t, first.ID, resumed.ID)
	require.Contains(t, f.user(resumed).Text, watchedPR+" is closed")
	require.False(t, f.mergeGranted(p.Ticket))
	require.Equal(t, tickets.StatusInProgress, f.ticket(p.Ticket).Status)
}

func TestReviewPollChecksAllLinkedReposAndRetriesAQueueFailure(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	const lib = "https://github.com/example/lib/pull/45"
	checks := &reviewChecks{
		stored: []state.Review{{URL: watchedPR, Repo: "app", State: "open", Verified: true}, {URL: lib, Repo: "lib", State: "open", Verified: true},
			{URL: "old", State: "merged", Verified: true}, {URL: "unproven", Repo: "web", State: "open"}},
		check: func(_ context.Context, _ ident.TicketID, url string) (*state.Review, error) {
			return &state.Review{URL: url, State: "merged"}, nil
		},
	}
	f.restartWith(func() { f.reviews = checks })
	s, p := f.waitingMerge()
	f.failOn("BEFORE INSERT ON messages WHEN NEW.kind = 'system'")
	f.mgr.CheckWaitingReviews(f.ctx())
	require.Zero(t, f.pending(p.Agent))
	f.dropFailure()
	f.mgr.CheckWaitingReviews(f.ctx())
	got := f.user(s).Text
	require.Contains(t, got, watchedPR+" is merged")
	require.Contains(t, got, lib+" is merged")
	require.NotContains(t, got, "old is merged")
	require.NotContains(t, got, "unproven", "a link stored before there was evidence isn't watched")
	f.turn(s, func() { require.NoError(t, f.mgr.ReadyToMerge(f.ctx(), p, lib)) })
	f.await(agents.EventState, toState(state.StateWaitingMerge))
	watches, err := f.state.Agents.WaitingReviews(f.ctx())
	require.NoError(t, err)
	require.Empty(t, watches, "a review already known to be merged must not cause a wake-up loop")
}

func TestReviewPollDoesNotBlockSchedulingOrShutdown(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	_, p := f.readyForReview()
	entered := make(chan struct{})
	f.restartWith(func() {
		f.reviews = &reviewChecks{check: func(ctx context.Context, _ ident.TicketID, _ string) (*state.Review, error) {
			close(entered)
			<-ctx.Done()
			return nil, ctx.Err()
		}}
	})
	f.session()
	f.mgr.WaitStarts()
	f.clock.Advance(agents.ReconcileEvery)
	select {
	case <-entered:
	case <-f.ctx().Done():
		t.Fatal("no review check started")
	}
	f.setStatus(p.Ticket, tickets.StatusCancelled)
	f.await(agents.EventFinished, of(p.Agent))
	require.NoError(t, f.mgr.Stop(f.ctx()))
}
