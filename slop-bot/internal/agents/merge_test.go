package agents_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func (f *fixture) mergeGranted(ticket ident.TicketID) bool {
	f.t.Helper()
	ok, err := f.state.MergeGrants.Granted(context.Background(), ticket)
	require.NoError(f.t, err)
	return ok
}

// authorise is AuthoriseMerge's error, for a test that doesn't look at the
// pull requests it names.
func (f *fixture) authorise(p ident.Principal, to string) error {
	_, err := f.mgr.AuthoriseMerge(f.ctx(), p, to)
	return err
}

func TestAMergeAuthorisationIsTheUsersAndEndsWithTheTicket(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, tk, agent := f.startedAgent("t", nil)

	assert.ErrorIs(t, f.authorise(agent, string(agent.Agent)), agents.ErrUserOnly)
	assert.False(t, f.mergeGranted(tk.ID))
	assert.ErrorIs(t, f.authorise(ident.UserPrincipal(), "nobody"), agents.ErrUnknownTarget)

	require.NoError(t, f.authorise(ident.UserPrincipal(), string(tk.ID)), "by the ticket's id")
	f.await(agents.EventMergeAuthorised, nil)
	assert.True(t, f.mergeGranted(tk.ID))

	f.turn(s, func() { require.NoError(t, f.mgr.Done(f.ctx(), agent, "merged")) })
	f.await(agents.EventFinished, nil)
	assert.False(t, f.mergeGranted(tk.ID), "a reopened ticket needs a new go-ahead")
}

func TestACancelledTicketLosesItsMergeAuthorisation(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, tk, agent := f.startedAgent("t", nil)
	require.NoError(t, f.authorise(ident.UserPrincipal(), string(agent.Agent)), "by the agent's id")
	f.do(s, fake.Command{Cmd: fake.CmdTurnStart})
	st := tickets.StatusCancelled
	_, err := f.tickets.Update(context.Background(), ident.UserPrincipal(), tk.ID, &tickets.TicketChange{Status: &st})
	require.NoError(t, err)
	f.await(agents.EventFinished, nil)
	assert.False(t, f.mergeGranted(tk.ID))
}

func TestATicketMarkedDoneByHandLosesItsMergeAuthorisation(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, tk, _ := f.startedAgent("t", nil)
	require.NoError(t, f.authorise(ident.UserPrincipal(), string(tk.ID)))
	f.do(s, fake.Command{Cmd: fake.CmdTurnStart})
	for _, st := range []tickets.Status{tickets.StatusOpen, tickets.StatusInProgress, tickets.StatusDone} {
		cur := f.ticket(tk.ID).Status
		if cur == st || !tickets.CanTransition(cur, st) {
			continue
		}
		_, err := f.tickets.Update(context.Background(), ident.UserPrincipal(), tk.ID, &tickets.TicketChange{Status: &st})
		require.NoError(t, err)
	}
	require.Equal(t, tickets.StatusDone, f.ticket(tk.ID).Status)
	f.await(agents.EventFinished, nil)
	assert.False(t, f.mergeGranted(tk.ID))

	err := f.authorise(ident.UserPrincipal(), string(tk.ID))
	assert.Error(t, err, "nothing to authorise: the ticket's agent has ended")
}

func TestAnEndedTicketCantBeAuthorised(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	_, tk, _ := f.startedAgent("t", nil)
	cancelled := tickets.StatusCancelled
	_, err := f.tickets.Update(context.Background(), ident.UserPrincipal(), tk.ID, &tickets.TicketChange{Status: &cancelled})
	require.NoError(t, err)
	// Whether or not its agent has been ended yet (then there's no target),
	// an ended ticket gets no go-ahead.
	assert.Error(t, f.authorise(ident.UserPrincipal(), string(tk.ID)))
	assert.False(t, f.mergeGranted(tk.ID))
}

// A ticket that ends between the authorisation's read of it and its grant
// has already had its go-ahead revoked: the grant written after must not
// stand, or a reopened ticket would inherit it.
func TestAGrantRacingTheTicketsEndDoesntOutliveIt(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	_, a := f.waitingAgent("t", nil)
	// The spawn's closing sync reads the ticket too, late under load: the
	// hook is for the authorisation's read.
	f.mgr.WaitStarts()
	f.racing.afterGet(a.Ticket, func() {
		f.setStatus(a.Ticket, tickets.StatusCancelled)
		f.await(agents.EventFinished, of(a.Agent)) // its revoke has run
	})
	err := f.authorise(ident.UserPrincipal(), string(a.Agent))
	require.ErrorIs(t, err, agents.ErrTicketEnded)
	assert.False(t, f.mergeGranted(a.Ticket))
}

func TestSaysMerge(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]bool{
		"merge": true, "Merge.": true, "  MERGE!  ": true,
		"don't merge": false, "merge it after CI": false, "": false, "emerge": false,
	} {
		assert.Equal(t, want, agents.SaysMerge(text), "%q", text)
	}
}

// "merge" authorises only an agent waiting on the go-ahead: to one with a
// question open it is an answer, and to a working one it is just a tell.
func TestOnlyAnAgentWaitingToMergeTakesMergeAsTheGoAhead(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "concurrency: {max_active: 2, max_live: 4}\n")
	ready, readyTk, readyAgent := f.startedAgent("ready", nil)
	asking, _, askingAgent := f.startedAgent("asking", nil)
	ctx := f.ctx()
	assert.False(t, f.mgr.IsMergeGoAhead(ctx, string(readyAgent.Agent), "merge"), "working")

	f.turn(ready, func() { require.NoError(t, f.mgr.ReadyToMerge(f.ctx(), readyAgent, "")) })
	f.await(agents.EventState, func(e *state.Event) bool { return e.Agent == readyAgent.Agent && toState(state.StateWaitingMerge)(e) })
	f.turn(asking, func() {
		_, err := f.mgr.Ask(f.ctx(), askingAgent, "rebase or merge main in?", nil, "")
		require.NoError(t, err)
	})
	f.await(agents.EventState, func(e *state.Event) bool { return e.Agent == askingAgent.Agent && toState(state.StateWaitingUser)(e) })

	assert.True(t, f.mgr.IsMergeGoAhead(ctx, string(readyAgent.Agent), "merge"), "by the agent's id")
	assert.True(t, f.mgr.IsMergeGoAhead(ctx, string(readyTk.ID), " Merge! "), "by the ticket's id, as said casually")
	assert.False(t, f.mgr.IsMergeGoAhead(ctx, string(readyAgent.Agent), "don't merge yet"), "only the bare word")
	assert.False(t, f.mgr.IsMergeGoAhead(ctx, string(askingAgent.Agent), "merge"), "an answer to the open question")
	assert.False(t, f.mgr.IsMergeGoAhead(ctx, "nobody", "merge"))
}

// approval is what the web sends to approve by's wait as its record shows
// it, with the receipt already reserved.
func (f *fixture) approval(by ident.Principal) *state.MergeApproval {
	f.t.Helper()
	ctx := f.ctx()
	a, err := f.state.Agents.Get(ctx, by.Agent)
	require.NoError(f.t, err)
	move, err := f.state.Agents.LatestMove(ctx, by.Agent)
	require.NoError(f.t, err)
	receipt := &state.Decision{RequestID: "approve", Digest: []byte("same approval")}
	_, err = f.state.Messages.BeginDecision(ctx, receipt)
	require.NoError(f.t, err)
	return &state.MergeApproval{Agent: a.ID, Ticket: a.Ticket, Since: a.StateSince, WaitID: move, Receipt: receipt}
}

// notApproved checks that a refused req left nothing behind, and was
// refused though the agent's record still shows the wait it names.
func (f *fixture) notApproved(req *state.MergeApproval) {
	f.t.Helper()
	ctx := f.ctx()
	assert.False(f.t, f.mergeGranted(req.Ticket))
	replay, err := f.state.Messages.BeginDecision(ctx, req.Receipt)
	assert.False(f.t, replay)
	assert.ErrorIs(f.t, err, state.ErrUnconfirmed)
	msgs, err := f.state.Messages.Pending(ctx, state.AgentParty(req.Agent))
	require.NoError(f.t, err)
	assert.Empty(f.t, msgs)
	a, err := f.state.Agents.Get(ctx, req.Agent)
	require.NoError(f.t, err)
	assert.Equal(f.t, state.StateWaitingMerge, a.State)
	assert.Equal(f.t, req.Since, a.StateSince)
}

func TestWaitingApprovalRollsBackIfTicketChanges(t *testing.T) {
	for _, scenario := range []string{"edit", "read failure"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, "")
			ctx := f.ctx()
			s, tk, by := f.startedAgent("ready", nil)
			f.turn(s, func() { require.NoError(t, f.mgr.ReadyToMerge(ctx, by, "")) })
			f.await(agents.EventState, toState(state.StateWaitingMerge))
			f.mgr.WaitStarts()
			version := f.ticket(tk.ID).Version
			req := f.approval(by)
			require.ErrorIs(t, f.mgr.ApproveWaitingMerge(ctx, by, req, version), agents.ErrUserOnly)
			want := state.ErrConflict
			if scenario == "read failure" {
				want = errBackendAway
			}
			f.racing.afterGet(tk.ID, func() {
				if scenario == "read failure" {
					f.racing.failGet(tk.ID, errBackendAway)
					return
				}
				_, err := f.tickets.Update(ctx, ident.UserPrincipal(), tk.ID, &tickets.TicketChange{Title: new("changed")})
				require.NoError(t, err)
			})
			require.ErrorIs(t, f.mgr.ApproveWaitingMerge(ctx, ident.UserPrincipal(), req, version), want)
			f.racing.healGet(tk.ID)
			f.notApproved(req)
		})
	}
}

// The approval names the ticket's current version, so that only what the
// ticket has become can refuse it.
func TestAWaitingApprovalIsRefusedForATicketThatTakesNone(t *testing.T) {
	t.Parallel()
	update := func(change *tickets.TicketChange) func(*fixture, ident.TicketID) (*tickets.Ticket, error) {
		return func(f *fixture, id ident.TicketID) (*tickets.Ticket, error) {
			return f.tickets.Update(f.ctx(), ident.UserPrincipal(), id, change)
		}
	}
	for name, change := range map[string]func(*fixture, ident.TicketID) (*tickets.Ticket, error){
		"cancelled": update(&tickets.TicketChange{Status: new(tickets.StatusCancelled)}),
		"reassigned": func(f *fixture, id ident.TicketID) (*tickets.Ticket, error) {
			return f.tickets.Assign(f.ctx(), ident.UserPrincipal(), id, "grace")
		},
		"in discussion": update(&tickets.TicketChange{Status: new(tickets.StatusDiscussion)}),
		"auto-merge":    update(&tickets.TicketChange{AutoMerge: new(true)}),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, "")
			ctx := f.ctx()
			s, tk, by := f.startedAgent("ready", nil)
			f.turn(s, func() { require.NoError(t, f.mgr.ReadyToMerge(ctx, by, "")) })
			f.await(agents.EventState, toState(state.StateWaitingMerge))
			f.mgr.WaitStarts()
			// Unheard of by the manager, the change leaves the agent waiting.
			f.racing.lose(tk.ID)
			changed, err := change(f, tk.ID)
			require.NoError(t, err)

			req := f.approval(by)
			require.ErrorIs(t, f.mgr.ApproveWaitingMerge(ctx, ident.UserPrincipal(), req, changed.Version), state.ErrConflict)
			f.notApproved(req)
		})
	}
}

func TestAWaitingApprovalIsRefusedOnceTheMachineHasMovedOn(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	ctx := f.ctx()
	s, tk, by := f.startedAgent("working", nil)
	f.do(s, fake.Command{Cmd: fake.CmdTurnStart})
	f.await(agents.EventState, toState(state.StateRefining))
	_, err := f.state.Agents.SetState(ctx, &state.Transition{Agent: by.Agent, To: state.StateWaitingMerge, Reason: "a stale record"})
	require.NoError(t, err)

	req := f.approval(by)
	require.ErrorIs(t, f.mgr.ApproveWaitingMerge(ctx, ident.UserPrincipal(), req, f.ticket(tk.ID).Version), state.ErrConflict)
	f.notApproved(req)
}

// linkReviews links tk to a PR shown to be its own and one from before
// there was evidence, which may be another slop-bot's.
func (f *fixture) linkReviews(tk ident.TicketID) (own, unproven string) {
	f.t.Helper()
	own, unproven = "https://github.com/o/app/pull/3", "https://github.com/o/lib/pull/3"
	require.NoError(f.t, f.state.Reviews.Put(f.ctx(), &state.Review{Ticket: tk, Repo: "app", URL: own, Number: 3, State: "open", Verified: true}))
	require.NoError(f.t, f.state.Reviews.Put(f.ctx(), &state.Review{Ticket: tk, Repo: "lib", URL: unproven, Number: 3, State: "open"}))
	return own, unproven
}

func (f *fixture) grantedPRs(tk ident.TicketID) []string {
	f.t.Helper()
	g, err := f.state.MergeGrants.Lookup(f.ctx(), tk)
	require.NoError(f.t, err)
	require.NotNil(f.t, g)
	require.True(f.t, g.Named)
	return g.PRs
}

func TestAGoAheadIsForTheTicketsVerifiedPullRequests(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	_, tk, _ := f.startedAgent("t", nil)
	own, unproven := f.linkReviews(tk.ID)

	prs, err := f.mgr.AuthoriseMerge(f.ctx(), ident.UserPrincipal(), string(tk.ID))
	require.NoError(t, err)
	assert.Equal(t, []string{own}, prs, "not the link that may be another slop-bot's")
	assert.Equal(t, []string{own}, f.grantedPRs(tk.ID))
	text := agents.MergeGoAhead(prs)
	assert.Contains(t, text, own)
	assert.NotContains(t, text, unproven)
	assert.Contains(t, agents.MergeGoAhead(nil), "the go-ahead is for the ticket's own work", "a go-ahead with no PR linked is for any PR proven the ticket's")
}

func TestApprovingAWaitingMergeNamesItsPullRequests(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	ctx := f.ctx()
	s, tk, by := f.startedAgent("ready", nil)
	own, _ := f.linkReviews(tk.ID)
	f.turn(s, func() { require.NoError(t, f.mgr.ReadyToMerge(ctx, by, "")) })
	f.await(agents.EventState, toState(state.StateWaitingMerge))
	f.mgr.WaitStarts()
	req := f.approval(by)
	require.NoError(t, f.mgr.ApproveWaitingMerge(ctx, ident.UserPrincipal(), req, f.ticket(tk.ID).Version))
	assert.Equal(t, []string{own}, f.grantedPRs(tk.ID))
	msgs, err := f.state.Messages.Log(ctx, &state.LogQuery{Party: state.AgentParty(by.Agent)})
	require.NoError(t, err)
	require.NotEmpty(t, msgs)
	assert.Contains(t, msgs[len(msgs)-1].Body, own, "the go-ahead names the pull request")
}
