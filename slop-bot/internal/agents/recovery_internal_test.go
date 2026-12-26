package agents

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/briefing"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// These test recovery at its own seam: what it decides for an agent whose
// harness died, and how it brings a conversation back. The agent's record
// is a real state.db; the ticket, the harness and the workspace are fakes
// that return what they're given and record what they were asked.

// oneTicket is the ticketing system's answer for every ticket.
type oneTicket struct {
	t   *tickets.Ticket
	err error
}

func (o *oneTicket) Get(_ context.Context, id ident.TicketID) (*tickets.Ticket, error) {
	if o.err != nil {
		return nil, o.err
	}
	t := *o.t
	t.ID = id
	return &t, nil
}

// stubHarness starts (or adopts) what it is told to, recording each start.
type stubHarness struct {
	harness.AIHarness
	adopt    func(ctx context.Context, agent ident.AgentID, known string) (harness.Conversation, error)
	startErr error
	started  []*harness.ConversationRef
}

func (h *stubHarness) Features() *harness.Features { return &harness.Features{Adopt: h.adopt} }

func (h *stubHarness) Capabilities() harness.Capabilities {
	return harness.Capabilities{MidTurnSteer: true}
}

func (h *stubHarness) Start(_ context.Context, _ *harness.Workspace, ref *harness.ConversationRef) (harness.Conversation, error) {
	h.started = append(h.started, ref)
	if h.startErr != nil {
		return nil, h.startErr
	}
	return idleConv{}, nil
}

type stubHarnesses map[string]harness.AIHarness

func (s stubHarnesses) Harness(name string) (harness.AIHarness, bool) {
	h, ok := s[name]
	return h, ok
}

// recovering is storedAgent's agent's recovery, over a ticket in progress
// and a claude-code harness h, its workspace recorded rather than made.
type recovering struct {
	// notice is what the workspace says a resumed agent must be told.
	notice *briefing.Notice
	v      *recovery
	r      *agent
	h      *stubHarness
	tk     *oneTicket
	ws     []*workspaceArgs
	run    bool
}

func newRecovering(t *testing.T) *recovering {
	t.Helper()
	r := storedAgent(t)
	x := &recovering{r: r, h: &stubHarness{}, tk: &oneTicket{t: &tickets.Ticket{Status: tickets.StatusInProgress}}}
	x.v = r.mgr().recovery
	x.v.tickets, x.v.harnesses = x.tk, stubHarnesses{"claude-code": x.h}
	x.v.running = func(ident.AgentID) bool { return x.run }
	x.v.workspace = func(args *workspaceArgs) (*harness.Workspace, *briefing.Notice, error) {
		x.ws = append(x.ws, args)
		return &harness.Workspace{Dir: "/work/" + string(args.id)}, x.notice, nil
	}
	require.NoError(t, r.mgr().opts.State.Agents.SetConversation(context.Background(), r.id, "conv-1", "/started/here"))
	return x
}

func (x *recovering) agent(t *testing.T) *state.Agent {
	t.Helper()
	a, err := x.r.mgr().opts.State.Agents.Get(context.Background(), x.r.id)
	require.NoError(t, err)
	return a
}

// An agent whose harness died is resumed, told its turn was cut short. The
// verdict counts nothing: its machine counts the resume, and gives the
// agent up past the limit (agentfsm's TestARecoveryPastTheLimitGivesUp).
func TestARecoveryResumes(t *testing.T) {
	t.Parallel()
	x := newRecovering(t)
	for i := range recoveryLimit + 1 {
		v := x.v.verdict(context.Background(), x.r.id)
		require.Equal(t, recoverResume, v.kind, "resume %d", i+1)
		assert.Equal(t, recoveredNote, v.note)
		assert.Equal(t, x.r.id, v.agent.ID)
	}
	assert.Zero(t, x.agent(t).Recoveries, "not counted here")
}

// What else a recovery can find: the ticket finished meanwhile (the agent
// ends done), or nothing to do: the agent has ended, already runs again (a
// start it waited for brought it back).
func TestARecoveryLooksBeforeItCounts(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, x *recovering)
		kind  recoverKind
		why   string
	}{
		{name: "ticket done", kind: recoverEnd, why: "the ticket was marked done",
			setup: func(_ *testing.T, x *recovering) { x.tk.t.Status = tickets.StatusDone }},
		{name: "ticket cancelled", kind: recoverEnd, why: "the ticket was cancelled",
			setup: func(_ *testing.T, x *recovering) { x.tk.t.Status = tickets.StatusCancelled }},
		{name: "already running", kind: recoverNone,
			setup: func(_ *testing.T, x *recovering) { x.run = true }},
		{name: "ended", kind: recoverNone, setup: func(t *testing.T, x *recovering) {
			_, err := x.r.mgr().opts.State.Agents.SetState(context.Background(), &state.Transition{Agent: x.r.id, To: state.StateReleased, Reason: "test"})
			require.NoError(t, err)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			x := newRecovering(t)
			tc.setup(t, x)

			v := x.v.verdict(context.Background(), x.r.id)

			assert.Equal(t, tc.kind, v.kind)
			assert.Equal(t, tc.why, v.why)
		})
	}
}

// A session that outlived the daemon is taken back as it runs, with
// nothing started; one that didn't is resumed by id where its conversation
// started, with a fresh token.
func TestAResumeAdoptsASessionThatOutlivedTheDaemon(t *testing.T) {
	t.Parallel()
	x := newRecovering(t)
	var asked string
	x.h.adopt = func(_ context.Context, _ ident.AgentID, known string) (harness.Conversation, error) {
		asked = known
		return idleConv{}, nil
	}

	s, adopted, err := x.v.resumeConv(context.Background(), x.agent(t), false)

	require.NoError(t, err)
	assert.True(t, adopted)
	assert.Equal(t, "conv-1", asked)
	assert.Equal(t, "/started/here", s.dir, "still running where it started")
	assert.Empty(t, x.h.started)
}

func TestAResumeWithNoSessionStartsTheConversationByID(t *testing.T) {
	t.Parallel()
	x := newRecovering(t)
	x.h.adopt = func(context.Context, ident.AgentID, string) (harness.Conversation, error) {
		return nil, harness.ErrNoSession
	}

	s, adopted, err := x.v.resumeConv(context.Background(), x.agent(t), false)

	require.NoError(t, err)
	assert.False(t, adopted)
	require.Len(t, x.h.started, 1)
	assert.Equal(t, "conv-1", x.h.started[0].ID)
	assert.Equal(t, "/work/a1", s.dir)
	require.Len(t, x.ws, 1)
	assert.Equal(t, "/started/here", x.ws[0].cwd, "resumed where it started")
	p, err := x.r.mgr().opts.State.Agents.AgentForTokenHash(context.Background(), control.HashToken(x.ws[0].token))
	require.NoError(t, err, "the workspace's token is the agent's now")
	assert.Equal(t, x.r.id, p.Agent)
}

// A resume that can't go ahead says why, starting nothing more: a session
// there but not adoptable (a second would start under its name), a harness
// this build doesn't have, a ticket it can't read, or a start that fails.
func TestAResumeThatCantGoAheadSaysWhy(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	for _, tc := range []struct {
		name   string
		setup  func(x *recovering)
		starts int
	}{
		{name: "an unadoptable session", setup: func(x *recovering) {
			x.h.adopt = func(context.Context, ident.AgentID, string) (harness.Conversation, error) { return nil, boom }
		}},
		{name: "no such harness", setup: func(x *recovering) { x.v.harnesses = stubHarnesses{} }},
		{name: "an unreadable ticket", setup: func(x *recovering) { x.tk.err = boom }},
		{name: "a failed start", setup: func(x *recovering) { x.h.startErr = boom }, starts: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			x := newRecovering(t)
			tc.setup(x)

			s, adopted, err := x.v.resumeConv(context.Background(), x.agent(t), false)

			require.Error(t, err)
			assert.Nil(t, s)
			assert.False(t, adopted)
			assert.Len(t, x.h.started, tc.starts)
		})
	}
}

// A conversation the harness has no record of is said to be gone, rather
// than leaving the user a protocol error; anything else is said as it is.
func TestWhyAResumeFailedIsSaidPlainly(t *testing.T) {
	t.Parallel()
	gone := fmt.Errorf("resume: %w", harness.ErrConversationGone)
	assert.Equal(t, "its conversation is gone, so it couldn't be resumed after a restart (resume: "+harness.ErrConversationGone.Error()+")",
		notResumed(" after a restart", gone))
	assert.Equal(t, "it couldn't be resumed: boom", notResumed("", errors.New("boom")))
}

// A ticket no longer the user's has its agent recovered stopped, not ended:
// a session that outlived the daemon is taken back, to be stopped, but no
// conversation is started again for it. A remote owner's ticket is read
// before its session is taken back.
func TestARecoveryOfATicketNoLongerTheUsersStartsNoConversation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	x := newRecovering(t)
	x.v.requiredAssignee, x.v.remoteOwner = "ada", true
	x.tk.t.AssigneeID = "grace"
	a := x.agent(t)
	assert.Equal(t, recoverResume, x.v.verdict(ctx, a.ID).kind, "stopped, not ended")
	_, err := x.v.start(ctx, a)
	require.ErrorIs(t, err, tickets.ErrNotPermitted)

	x.h.adopt = func(context.Context, ident.AgentID, string) (harness.Conversation, error) {
		return nil, harness.ErrNoSession
	}
	_, adopted, err := x.v.resumeConv(ctx, a, true)
	require.NoError(t, err)
	assert.False(t, adopted, "no session, and none started")
	x.h.adopt = func(context.Context, ident.AgentID, string) (harness.Conversation, error) { return idleConv{}, nil }
	_, adopted, err = x.v.resumeConv(ctx, a, true)
	require.NoError(t, err)
	assert.True(t, adopted, "taken back, for its machine to stop")

	x.tk.err = errors.New("offline")
	_, _, err = x.v.resumeConv(ctx, a, true)
	require.ErrorIs(t, err, x.tk.err)
	assert.Empty(t, x.h.started)
}

type remoteRead struct {
	tickets.TicketingSystem
	claimed *tickets.Ticket
	claims  int
	cached  *tickets.Ticket
	fresh   *tickets.Ticket
	err     error
}

func (r *remoteRead) Snapshot(context.Context, ident.TicketID) (*tickets.Ticket, error) {
	return r.cached, nil
}
func (r *remoteRead) Get(context.Context, ident.TicketID) (*tickets.Ticket, error) {
	return r.fresh, r.err
}

func TestRemoteResumeChecksGitHubEvenForAttachedAgent(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	m := storedAgent(t).mgr()
	m.opts.RequireAssignment = true
	m.opts.User = "ada"
	remote := &remoteRead{cached: &tickets.Ticket{ID: "1", AssigneeID: "ada", Status: tickets.StatusInProgress}, err: errors.New("offline")}
	m.opts.Tickets = remote
	tk, err := m.syncTicket(ctx, "1")
	require.NoError(t, err)
	assert.Equal(t, remote.cached, tk)
	require.ErrorIs(t, m.resumeAll(ctx), remote.err)
	require.NoError(t, m.opts.State.Agents.AcquireLease(ctx, "a1", &state.Lease{Holder: "cli", ExpiresAt: m.opts.Clock.Now().Add(time.Minute)}))
	err = m.resumeAll(ctx)
	require.ErrorIs(t, err, remote.err)
	remote.err = nil
	remote.fresh = &tickets.Ticket{ID: "1", AssigneeID: "grace", Status: tickets.StatusInProgress}
	got, err := m.resumeTickets(ctx, []*state.Agent{{ID: "a1", Ticket: "1", Mode: state.ModeAttached}})
	require.NoError(t, err)
	assert.True(t, m.shouldEnd(got["1"]))
}

func (r *remoteRead) Claim(context.Context, ident.Principal, ident.TicketID, *tickets.Machine) (*tickets.Ticket, error) {
	r.claims++
	return r.claimed, nil
}

func TestGitHubClaimSeesNewBlockerBeforeSpawn(t *testing.T) {
	t.Parallel()
	m := storedAgent(t).mgr()
	m.opts.RequireAssignment = true
	m.opts.User = "ada"
	tk := &tickets.Ticket{ID: "app:42", Status: tickets.StatusOpen, AssigneeID: "ada"}
	blocked := *tk
	blocked.BlockedBy = []tickets.TicketRef{{ID: "lib:42"}}
	remote := &remoteRead{fresh: tk, claimed: &blocked}
	m.opts.Tickets = remote
	m.spawn(t.Context(), nil, tk, state.PoolNormal)
	assert.Equal(t, 1, remote.claims)
	_, err := m.opts.State.Agents.LiveForTicket(t.Context(), tk.ID)
	require.ErrorIs(t, err, state.ErrNotFound)
}

// A ticket reassigned since the pass listed it isn't claimed for its old user.
func TestAStartSeesTheTicketWasReassigned(t *testing.T) {
	t.Parallel()
	m := storedAgent(t).mgr()
	m.opts.User = "ada"
	listed := &tickets.Ticket{ID: "app:42", Status: tickets.StatusOpen, AssigneeID: "ada"}
	reassigned := *listed
	reassigned.AssigneeID = "grace"
	remote := &remoteRead{fresh: &reassigned, claimed: &reassigned}
	m.opts.Tickets = remote
	m.spawn(t.Context(), nil, listed, state.PoolNormal)
	assert.Zero(t, remote.claims)
}

func TestGitHubReassignmentForbidsMergeGoAhead(t *testing.T) {
	t.Parallel()
	m := storedAgent(t).mgr()
	m.opts.RequireAssignment = true
	m.opts.User = "ada"
	m.opts.Tickets = &remoteRead{fresh: &tickets.Ticket{ID: "1", Status: tickets.StatusInProgress, AssigneeID: "grace"}}
	_, err := m.AuthoriseMerge(t.Context(), ident.UserPrincipal(), "a1")
	require.ErrorIs(t, err, ErrNotAssigned)
	granted, err := m.opts.State.MergeGrants.Granted(t.Context(), "1")
	require.NoError(t, err)
	assert.False(t, granted)
}
