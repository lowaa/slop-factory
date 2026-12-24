package agents

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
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
		conversation string
		resumes      bool
	}{
		"the dev":                          {briefing.RoleDev, "conv-1", true},
		"a dev that never had one":         {briefing.RoleDev, "", false},
		"the lead":                         {briefing.RoleLead, "conv-1", true},
		"a lead that never had one":        {briefing.RoleLead, "", false},
		"a reviewer, always a fresh agent": {briefing.RoleReview, "conv-1", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := storedAgent(t).mgr()
			talkedAgent(t, m, "old", "2", tc.conversation)
			require.NoError(t, m.opts.State.WorkflowSessions.Add(t.Context(), "old", "2", briefing.RoleLead))
			workflowOf(t, m, state.Workflow{TicketID: "2", Kind: "task", Role: tc.role, Stage: "approved", ResumeAgent: "old"})

			ar, err := m.prepareRole(t.Context(), &tickets.Ticket{ID: "2"})
			require.NoError(t, err)
			require.Equal(t, tc.role, ar.role)
			assert.Equal(t, tc.resumes, ar.resume != nil)
			assert.Equal(t, "approved", ar.wf.Stage, "a stage the role doesn't start from is left alone")
		})
	}
}

func TestAnOwnersSessionIsItsRolesLatest(t *testing.T) {
	t.Parallel()
	m := storedAgent(t).mgr()
	wf := &state.Workflow{TicketID: "1", DevAgent: "dev"}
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
	require.NoError(t, m.notifyTicketOwner(t.Context(), ident.UserPrincipal(), a.ticket, "look at this"))
	pending, err := m.opts.State.Messages.Pending(t.Context(), state.AgentParty(a.id))
	require.NoError(t, err)
	require.Len(t, pending, 1)
	assert.Equal(t, "look at this", pending[0].Body)
}

func TestAnOwnerThatHasEndedIsRevived(t *testing.T) {
	t.Parallel()
	m := storedAgent(t).mgr()
	talkedAgent(t, m, "old", "2", "conv-1")
	wf := state.Workflow{TicketID: "2", Kind: "task", Role: briefing.RoleDev, Stage: "dev_working"}
	workflowOf(t, m, wf)
	require.NoError(t, m.reviveOwner(t.Context(), ident.UserPrincipal(), &tickets.Ticket{ID: "2", Status: tickets.StatusInProgress}, &wf, briefing.RoleDev, "again"))
	pending, err := m.opts.State.Messages.Pending(t.Context(), state.AgentParty("old"))
	require.NoError(t, err)
	assert.Len(t, pending, 1, "for its successor to read")
	old, err := m.opts.State.Agents.Get(t.Context(), "old")
	require.NoError(t, err)
	assert.Equal(t, "claude-code", old.MovedTo.Harness)
}

func TestAFinishedTicketsWorkflowIsDoneWithNoRoleLeft(t *testing.T) {
	t.Parallel()
	m := storedAgent(t).mgr()
	m.cfg().Workflow.Enabled = true
	assert.NotPanics(t, func() { m.markWorkflowDone(t.Context(), "1") }, "outside the workflow")
	for _, wf := range []state.Workflow{
		{TicketID: "1", Stage: "dev_working"},
		{TicketID: "1", Stage: "done", Role: briefing.RoleDev},
	} {
		workflowOf(t, m, wf)
		m.markWorkflowDone(t.Context(), "1")
		got, err := m.opts.State.Workflow.Get(t.Context(), "1")
		require.NoError(t, err)
		assert.Equal(t, "done", got.Stage, "%+v", wf)
		assert.Empty(t, got.Role, "%+v", wf)
	}
}

func TestApprovingATaskWhoseReviewerHasGoneKeepsWhoReviewedIt(t *testing.T) {
	t.Parallel()
	m := storedAgent(t).mgr()
	for _, reviewer := range []ident.AgentID{"", "r1"} {
		wf := state.Workflow{TicketID: "2", Kind: "task", Role: briefing.RoleReview, Stage: "reviewing", ReviewAgent: reviewer}
		workflowOf(t, m, wf)
		require.NoError(t, m.approveTask(t.Context(), ident.UserPrincipal(), &tickets.Ticket{ID: "2"}, &wf, ""))
		got, err := m.opts.State.Workflow.Get(t.Context(), "2")
		require.NoError(t, err)
		assert.Equal(t, "approved", got.Stage)
		assert.Equal(t, reviewer, got.ReviewAgent)
	}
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

// projectsOf is a Projects map for a test's repos.
type projectsOf map[string]string

func (p projectsOf) Of(_ context.Context, r *config.Repo) (string, error) {
	if project, ok := p[r.Name]; ok {
		return project, nil
	}
	return "", errors.New("no project")
}

// parentClosingNear matches a GitHub closing keyword on the same line as
// issue, which would make GitHub close the issue from the pull request body.
func parentClosingNear(issue string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)\b(close[sd]?|fix(es|ed)?|resolve[sd]?)\b[^\n]*` + regexp.QuoteMeta(issue))
}

// A child of a shared epic is told its parent's issue, to link its pull
// request with Part of; its own share keeps its Closes line.
func TestAChildAgentIsToldItsParentEpicsGitHubIssue(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		ticket *tickets.Ticket
		want   []string
		absent []string
	}{
		"child of a shared parent": {
			ticket: &tickets.Ticket{ID: "9", Parent: "1", Repos: []string{"app"}},
			want:   []string{"Put `Part of o/app#34` in the description of your pull request", "keep that issue open"},
			absent: []string{"Closes o/app#34"},
		},
		"no parent": {
			ticket: &tickets.Ticket{ID: "9", Repos: []string{"app"}},
			absent: []string{"Part of", "GitHub issue"},
		},
		"unshared parent": {
			ticket: &tickets.Ticket{ID: "9", Parent: "2", Repos: []string{"app"}},
			absent: []string{"Part of", "GitHub issue"},
		},
		"parent shared in another repo": {
			ticket: &tickets.Ticket{ID: "9", Parent: "3", Repos: []string{"app"}},
			absent: []string{"Part of", "GitHub issue", "o/private"},
		},
		"own share and shared parent": {
			ticket: &tickets.Ticket{ID: "9", Parent: "1", Repos: []string{"app"}, Share: tickets.Share{Project: "o/app", Issue: 7}},
			want:   []string{"Put `Closes o/app#7` in the description", "Put `Part of o/app#34` in the description"},
			absent: []string{"Closes o/app#34"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := storedAgent(t).mgr()
			m.opts.Paths = pathstest.Linux(t, t.TempDir(), "/tmp")
			urgent := false
			m.cfg().AgentsMaySetUrgent = &urgent
			m.cfg().Repos = []config.Repo{{Name: "app", Path: "/app"}}
			m.opts.Projects = projectsOf{"app": "o/app"}
			withTickets(m,
				&tickets.Ticket{ID: "1", Share: tickets.Share{Project: "o/app", Issue: 34}},
				&tickets.Ticket{ID: "2", Share: tickets.Share{Project: "o/app"}},
				&tickets.Ticket{ID: "3", Share: tickets.Share{Project: "o/private", Issue: 34}},
				tc.ticket,
			)
			ws, _, err := m.workspace(&workspaceArgs{ctx: t.Context(), id: "a9", ticket: tc.ticket})
			require.NoError(t, err)
			for _, want := range tc.want {
				assert.Contains(t, ws.Briefing, want)
			}
			for _, absent := range tc.absent {
				assert.NotContains(t, ws.Briefing, absent)
			}
			if tc.ticket.Parent == "1" {
				assert.False(t, parentClosingNear("o/app#34").MatchString(ws.Briefing), "no closing keyword by the parent issue")
			}
		})
	}
}

// A transient failure reading the parent keeps the parent issue the agent
// was last told, and doesn't claim it stopped being shared.
func TestAResumeKeepsTheParentsIssueWhenItCantBeRead(t *testing.T) {
	t.Parallel()
	m := storedAgent(t).mgr()
	dir := pathstest.Linux(t, t.TempDir(), "/tmp")
	m.opts.Paths = dir
	urgent := false
	m.cfg().AgentsMaySetUrgent = &urgent
	m.cfg().Repos = []config.Repo{{Name: "app", Path: "/app"}}
	m.opts.Projects = projectsOf{"app": "o/app"}
	ticket := &tickets.Ticket{ID: "9", Parent: "1", Repos: []string{"app"}}
	k := withTickets(m,
		&tickets.Ticket{ID: "1", Share: tickets.Share{Project: "o/app", Issue: 34}},
		ticket,
	)
	args := &workspaceArgs{ctx: t.Context(), id: "a9", ticket: ticket}
	first, notice, err := m.workspace(args)
	require.NoError(t, err)
	require.Nil(t, notice)
	require.Contains(t, first.Briefing, "Put `Part of o/app#34` in the description")

	perms := filepath.Join(dir.AgentDir("a9"), "briefing-permissions.json")
	b, err := os.ReadFile(perms)
	require.NoError(t, err)
	require.Contains(t, string(b), `"parent_issue":"o/app#34"`)

	k.failGet = map[ident.TicketID]error{"1": errors.New("tickets: unreachable")}
	_, notice, err = m.workspace(args)
	require.NoError(t, err)
	assert.Nil(t, notice, "a failed read says nothing")
	b, err = os.ReadFile(perms)
	require.NoError(t, err)
	assert.Contains(t, string(b), `"parent_issue":"o/app#34"`, "saved parent issue unchanged")

	ticket.AutoMerge = true
	_, notice, err = m.workspace(args)
	require.NoError(t, err)
	require.NotNil(t, notice, "another permission change still gets a notice")
	assert.NotContains(t, notice.Text, "parent ticket is no longer shared")
	require.NoError(t, notice.Told())
	b, err = os.ReadFile(perms)
	require.NoError(t, err)
	assert.Contains(t, string(b), `"parent_issue":"o/app#34"`, "saved parent issue survives the notice")
}

// Reading the parent uses the start's context, not a background one a
// cancelled start would outlive.
func TestReadingAParentUsesTheStartsContext(t *testing.T) {
	t.Parallel()
	m := storedAgent(t).mgr()
	m.opts.Paths = pathstest.Linux(t, t.TempDir(), "/tmp")
	urgent := false
	m.cfg().AgentsMaySetUrgent = &urgent
	m.cfg().Repos = []config.Repo{{Name: "app", Path: "/app"}}
	m.opts.Projects = projectsOf{"app": "o/app"}
	ticket := &tickets.Ticket{ID: "9", Parent: "1", Repos: []string{"app"}}
	withTickets(m,
		&tickets.Ticket{ID: "1", Share: tickets.Share{Project: "o/app", Issue: 34}},
		ticket,
	)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	ws, _, err := m.workspace(&workspaceArgs{ctx: ctx, id: "a9", ticket: ticket})
	require.NoError(t, err)
	assert.NotContains(t, ws.Briefing, "Part of", "a cancelled read gives no parent line")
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
