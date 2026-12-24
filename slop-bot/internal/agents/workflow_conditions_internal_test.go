package agents

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/briefing"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths/pathstest"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/worktree"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// As conditions_internal_test.go, for the team workflow and an agent's start
// and end.

// talkedAgent records an ended agent of ticket, with conversation, if any.
func talkedAgent(t *testing.T, m *Manager, id ident.AgentID, ticket ident.TicketID, conversation string) {
	t.Helper()
	_, err := m.opts.State.Agents.Create(t.Context(), &state.NewAgent{
		ID: id, Ticket: ticket, Harness: "claude-code", Driver: "test", Pool: state.PoolNormal,
		State: state.StateWorking, Reason: "test", TokenHash: control.HashToken(string(id)),
	})
	require.NoError(t, err)
	if conversation != "" {
		require.NoError(t, m.opts.State.Agents.SetConversation(t.Context(), id, conversation, "/ws"))
	}
	_, err = m.opts.State.Agents.SetState(t.Context(), &state.Transition{Agent: id, To: state.StateDone})
	require.NoError(t, err)
}

// A role that comes back to its ticket carries on its own conversation, and
// no other role's.
func TestARoleResumesOnlyItsOwnConversation(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		role         string
		kind         tickets.WorkflowKind
		stage        tickets.Stage
		conversation string
		resumes      bool
	}{
		"the dev":                          {briefing.RoleDev, tickets.WorkflowTask, tickets.StageDevWorking, "conv-1", true},
		"a dev that never had one":         {briefing.RoleDev, tickets.WorkflowTask, tickets.StageApproved, "", false},
		"the lead":                         {briefing.RoleLead, tickets.WorkflowEpic, tickets.StageApproved, "conv-1", true},
		"a lead that never had one":        {briefing.RoleLead, tickets.WorkflowEpic, tickets.StageLeadWorking, "", false},
		"a reviewer, always a fresh agent": {briefing.RoleReview, tickets.WorkflowTask, tickets.StageInReview, "conv-1", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := storedAgent(t).mgr()
			talkedAgent(t, m, "old", "2", tc.conversation)
			require.NoError(t, m.opts.State.WorkflowSessions.Add(t.Context(), "old", "2", tc.role))
			workflowRow(t, m, &tickets.Workflow{Ticket: "2", Stage: tc.stage, Ctx: tickets.WorkflowCtx{Kind: tc.kind}})

			ar, err := m.prepareRole(t.Context(), nil, &tickets.Ticket{ID: "2"})
			require.NoError(t, err)
			require.Equal(t, tc.role, ar.role)
			assert.Equal(t, tc.resumes, ar.resume != nil)
			assert.Equal(t, tc.stage, ar.wf.Stage, "a stage the role doesn't start from is left alone")
		})
	}
}

func TestAnOwnersSessionIsItsRolesLatest(t *testing.T) {
	t.Parallel()
	m := storedAgent(t).mgr()
	wf := &tickets.Workflow{Ticket: "1", Ctx: tickets.WorkflowCtx{Dev: "dev"}}
	got, err := m.ownerSession(t.Context(), wf, briefing.RoleDev)
	require.NoError(t, err)
	assert.Equal(t, ident.AgentID("dev"), got, "none recorded: the one the workflow names")
	require.NoError(t, m.opts.State.WorkflowSessions.Add(t.Context(), "a1", "1", briefing.RoleDev))
	got, err = m.ownerSession(t.Context(), wf, briefing.RoleDev)
	require.NoError(t, err)
	assert.Equal(t, ident.AgentID("a1"), got)
}

func TestAMessageForATicketOutsideTheWorkflowGoesToItsAgent(t *testing.T) {
	t.Parallel()
	a := storedAgent(t)
	m := a.mgr()
	m.cfg().Workflow.Enabled = true
	withTickets(m, &tickets.Ticket{ID: a.ticket})
	require.NoError(t, m.notifyTicketOwner(t.Context(), ticketNoticeReq{
		from: ident.UserPrincipal(), id: a.ticket, msg: "look at this", reopen: true, answers: true,
	}))
	pending, err := m.opts.State.Messages.Pending(t.Context(), state.AgentParty(a.id))
	require.NoError(t, err)
	require.Len(t, pending, 1)
	assert.Equal(t, "look at this", pending[0].Body)
}

func TestAnOwnerThatHasEndedIsRevived(t *testing.T) {
	t.Parallel()
	m := storedAgent(t).mgr()
	talkedAgent(t, m, "old", "2", "conv-1")
	wf := &tickets.Workflow{Ticket: "2", Stage: tickets.StageDevWorking, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Dev: "old"}}
	workflowRow(t, m, wf)
	require.NoError(t, m.reviveOwner(t.Context(), ownerNote{from: ident.UserPrincipal(), ticket: &tickets.Ticket{ID: "2", Status: tickets.StatusInProgress}, wf: wf, role: briefing.RoleDev, msg: "again"}))
	pending, err := m.opts.State.Messages.Pending(t.Context(), state.AgentParty("old"))
	require.NoError(t, err)
	assert.Len(t, pending, 1, "for its successor to read")
	old, err := m.opts.State.Agents.Get(t.Context(), "old")
	require.NoError(t, err)
	assert.Equal(t, "claude-code", old.MovedTo.Harness)
}

func TestOnlyARemovedWorktreeIsForgotten(t *testing.T) {
	t.Parallel()
	a := storedAgent(t)
	m := a.mgr()
	require.NoError(t, m.opts.State.Agents.AddWorktree(t.Context(), a.id, &state.Worktree{Repo: "app", Path: "/ws/app"}))
	res := &worktree.CleanupResult{Worktree: &worktree.Worktree{Repo: "app", Path: "/ws/app"}}
	m.reportCleanup(t.Context(), a.id, a.ticket, []*worktree.CleanupResult{res})
	assert.Len(t, a.record(t).Worktrees, 1, "kept, for the work it holds")
	res.Removed = true
	m.reportCleanup(t.Context(), a.id, a.ticket, []*worktree.CleanupResult{res})
	assert.Empty(t, a.record(t).Worktrees)
}

func TestACommentIsLeftAlreadyOnlyIfItsAuthorSaidIt(t *testing.T) {
	t.Parallel()
	me := ident.AgentPrincipal("a1", "1")
	tk := &tickets.Ticket{Comments: []tickets.Comment{{Author: me, Body: "done"}, {Author: me}}}
	assert.True(t, commentAlreadyLeft(tk, me, "done"))
	assert.False(t, commentAlreadyLeft(tk, me, "something else"))
	assert.False(t, commentAlreadyLeft(tk, ident.UserPrincipal(), "done"))
	assert.False(t, commentAlreadyLeft(tk, me, ""))
}

func TestABrowserAttachesOnlyToTheSessionItWasShown(t *testing.T) {
	t.Parallel()
	m := storedAgent(t).mgr()
	talkedAgent(t, m, "old", "2", "")
	running := make(chan struct{})
	for name, tc := range map[string]struct {
		term Terminal
		ok   bool
	}{
		"running":          {Terminal{id: "a1", exited: running}, true},
		"unknown":          {Terminal{id: "ghost", exited: running}, false},
		"ended":            {Terminal{id: "old", exited: running}, false},
		"shown no session": {Terminal{id: "a1"}, false},
	} {
		a, err := m.attachTarget(t.Context(), &AttachRequest{Terminal: &tc.term})
		if tc.ok {
			require.NoError(t, err, name)
			assert.Equal(t, tc.term.id, a.ID)
			continue
		}
		assert.ErrorIs(t, err, ErrNoLiveAgent, name)
	}
}

func TestALeaseThatIsGoneIsNotExpired(t *testing.T) {
	t.Parallel()
	x := newSweeping(t)
	assert.ErrorIs(t, x.s.stillExpired(t.Context(), x.r.id, "cli", x.clk.Now().Add(time.Hour)), errLeaseRenewed)
}

type noAdoption struct{ harness.AIHarness }

func (noAdoption) Features() *harness.Features { return &harness.Features{} }

func TestOnlyAHarnessWhoseSessionsOutliveTheDaemonIsAdoptable(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 1)
	rec := &state.Agent{Harness: "pi"}
	m.opts.Harnesses = oneHarness{}
	assert.False(t, m.adoptable(rec), "a harness this daemon doesn't have")
	m.opts.Harnesses = oneHarness{h: noAdoption{}}
	assert.False(t, m.adoptable(rec))
	m.opts.Harnesses = oneHarness{h: &stubHarness{adopt: func(context.Context, ident.AgentID, string) (harness.Conversation, error) { return nil, nil }}}
	assert.True(t, m.adoptable(rec))
}

// An agent logs debt only in repos that keep it, and of those only its
// ticket's, when it has any.
func TestAnAgentIsToldOfTheDebtLogsOfItsOwnRepos(t *testing.T) {
	t.Parallel()
	off := false
	for name, tc := range map[string]struct {
		repos []string
		want  string
	}{
		"its ticket's":        {[]string{"app"}, "`app`"},
		"none, so any":        {nil, "`app`, `lib`"},
		"one that keeps none": {[]string{"off"}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := storedAgent(t).mgr()
			dir := t.TempDir()
			m.opts.Paths = pathstest.Linux(t, dir, "/tmp")
			urgent := false
			m.cfg().AgentsMaySetUrgent = &urgent
			m.cfg().Repos = []config.Repo{{Name: "app"}, {Name: "lib"}, {Name: "off", Debt: config.Debt{Enabled: &off}}}
			ws, _, err := m.workspace(&workspaceArgs{id: "a9", ticket: &tickets.Ticket{ID: "9", Repos: tc.repos}})
			require.NoError(t, err)
			if tc.want == "" {
				assert.NotContains(t, ws.Briefing, "Record debt you notice")
				return
			}
			assert.Contains(t, ws.Briefing, "Record debt you notice and leave unfixed only in "+tc.want+".")
		})
	}
}

func TestNoticeChangeDoesNotReopenAFinishedTicketAndNoPRTaskCloses(t *testing.T) {
	t.Parallel()
	m := storedAgent(t).mgr()
	withTickets(m, &tickets.Ticket{ID: "1", Status: tickets.StatusDone})
	workflowOf(t, m, &tickets.Workflow{Ticket: "1", Stage: tickets.StageDone, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Dev: "a1"}})
	m.NoticeChange(t.Context(), ident.UserPrincipal(), "1", "title")
	wf, err := m.flow.Of(t.Context(), "1")
	require.NoError(t, err)
	assert.Equal(t, tickets.StageDone, wf.Stage)

}

func TestASystemNoticeWakesAnEndedAgentWithoutAnsweringAnAsk(t *testing.T) {
	t.Parallel()
	a := storedAgent(t)
	m := a.mgr()
	live := &state.Agent{ID: "a1", Ticket: "1"}
	require.NoError(t, m.notifyLiveOrHandoff(t.Context(), live, ownerNote{msg: "system one", notice: true}))
	require.NoError(t, m.notifyLiveOrHandoff(t.Context(), live, ownerNote{from: ident.UserPrincipal(), msg: "user one"}))
	_, err := m.opts.State.Agents.SetState(t.Context(), &state.Transition{Agent: "a1", To: state.StateDone, Reason: "test"})
	require.NoError(t, err)
	require.NoError(t, m.notifySystem(t.Context(), "a1", "system two"))
	pending, err := m.opts.State.Messages.Pending(t.Context(), state.AgentParty("a1"))
	require.NoError(t, err)
	require.NotEmpty(t, pending)
	last := pending[len(pending)-1]
	assert.Equal(t, state.KindSystem, last.Kind)
	assert.Equal(t, "system two", last.Body)
}
