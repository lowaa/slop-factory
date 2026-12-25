package daemon

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/forge"
	"github.com/lowaa/slop-factory/slop-bot/internal/githubhook"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/slop-bot/internal/reviews"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// checkForge is a forge whose review, checks and required checks a test sets.
type checkForge struct {
	forge.Forge
	rv          *forge.Review
	runs        map[string][]forge.CheckRun
	required    []string
	unknown     bool
	reviewErr   error
	reviewNil   bool
	checksErr   error
	requiredErr error
}

func (c *checkForge) Resolve(string, *forge.Setting) (forge.Forge, *forge.Project, error) {
	return c, &forge.Project{Host: "github.com", Path: "owner/app"}, nil
}

func (c *checkForge) Review(_ context.Context, _ *forge.Project, _ string) (*forge.Review, error) {
	if c.reviewErr != nil {
		return nil, c.reviewErr
	}
	if c.reviewNil {
		return nil, nil
	}
	rv := *c.rv
	return &rv, nil
}

func (c *checkForge) Checks(_ context.Context, _ *forge.Project, rv *forge.Review) ([]forge.CheckRun, error) {
	if c.checksErr != nil {
		return nil, c.checksErr
	}
	// Like the GitHub forge: runs are read by head commit, so a review
	// without one is an error, not an empty result.
	if rv.Head == "" {
		return nil, fmt.Errorf("checkForge: review %s has no head commit", rv.URL)
	}
	return c.runs[rv.Head], nil
}

func (c *checkForge) RequiredChecks(context.Context, *forge.Project, string) ([]string, bool, error) {
	if c.requiredErr != nil {
		return nil, false, c.requiredErr
	}
	return c.required, !c.unknown, nil
}

// checkRunner is f's daemon with its review service answering from cf.
func (f *forgeDaemon) checkRunner(cf *checkForge) *forgeDaemon {
	f.t.Helper()
	svc := reviews.New(&reviews.Options{
		Store: f.state.Reviews, Agents: f.state.Agents, Names: f.names, Repos: f.live,
		Git: noGit{}, Forges: cf, Logger: f.opts.Logger, Clock: f.opts.Clock,
	})
	f.t.Cleanup(svc.Close)
	out := *f
	out.Daemon = &Daemon{
		opts: f.opts, state: f.state, names: f.names, tickets: f.tickets,
		machine: f.machine, live: f.live, agents: f.agents, reviews: svc,
		ghLogin: ghLogin{login: "slop-bot"},
	}
	return &out
}

func newCheckDaemon(t *testing.T) (*forgeDaemon, *checkForge, *paths.Paths) {
	t.Helper()
	f, p := newWorkflowDaemon(t, "")
	cf := &checkForge{
		rv: &forge.Review{URL: pull12, Number: 12, State: forge.StateOpen, Branch: "b", Head: "h1", Base: "main", Project: "owner/app"},
		runs: map[string][]forge.CheckRun{
			"h1": {{Name: "ci-ok", ID: "1", Status: "completed", Conclusion: "failure", Completed: true, URL: "https://github.com/owner/app/runs/1"}},
		},
		required: []string{"ci-ok"},
	}
	return f.checkRunner(cf), cf, p
}

func addCheckTask(t *testing.T, f *forgeDaemon, wf *tickets.Workflow) ident.TicketID {
	t.Helper()
	if wf.Ctx.Kind == "" {
		wf.Ctx.Kind = tickets.WorkflowTask
	}
	if len(wf.Ctx.PRs) == 0 {
		wf.Ctx.PRs = []tickets.PullRequest{{ID: pull12, Head: "h1"}}
	}
	task := f.workflowTicket("task", wf)
	require.NoError(t, f.state.Reviews.Put(t.Context(), &state.Review{
		Ticket: task, Repo: "app", URL: pull12, Number: 12, State: "open", Branch: "b", Head: "h1", Verified: true,
	}))
	return task
}

func newCheckFixture(t *testing.T, mutate func(*tickets.Workflow)) (*forgeDaemon, *checkForge, ident.TicketID, *paths.Paths) {
	t.Helper()
	f, cf, p := newCheckDaemon(t)
	wf := &tickets.Workflow{Stage: tickets.StageApproved, Ctx: tickets.WorkflowCtx{
		Kind: tickets.WorkflowTask,
		PRs:  []tickets.PullRequest{{ID: pull12, Head: "h1"}},
	}}
	if mutate != nil {
		mutate(wf)
	}
	return f, cf, addCheckTask(t, f, wf), p
}

func checkEvent(action, title, body, head string) *githubhook.Event {
	return &githubhook.Event{
		Kind: "check_run", Action: action, Repo: "owner/app", HeadRepo: "owner/app", Branch: "b",
		PRNumber: "12", Actor: "github-actions", Title: title, Body: body, HeadSHA: head, RunID: "1",
		HTMLURL: "https://github.com/owner/app/runs/1",
	}
}

func workflowEvent(action, title, body, head string) *githubhook.Event {
	return &githubhook.Event{
		Kind: "workflow_run", Action: action, Repo: "owner/app", HeadRepo: "owner/app", Branch: "b",
		Actor: "github-actions", Title: title, Body: body, HeadSHA: head, RunID: "1",
		HTMLURL: "https://github.com/owner/app/actions/runs/1",
	}
}

// messagesTo is party's mail but for the periodic lead sweeps: the running
// daemon sends those by itself, at a moment no test here controls.
func messagesTo(t *testing.T, d *Daemon, party state.Party) []state.Message {
	t.Helper()
	msgs, err := d.state.Messages.Log(t.Context(), &state.LogQuery{Party: party})
	require.NoError(t, err)
	return slices.DeleteFunc(msgs, func(m state.Message) bool { return state.IsLeadSweep(&m) })
}

func userInbox(t *testing.T, d *Daemon) []state.Message {
	t.Helper()
	var out []state.Message
	for _, m := range messagesTo(t, d, state.UserParty) {
		if m.To == state.UserParty {
			out = append(out, m)
		}
	}
	return out
}

func TestAFailedRequiredCheckNotifiesTheLiveAgentOnce(t *testing.T) {
	f, cf, task, p := newCheckFixture(t, nil)
	liveAgent(t, f.Daemon, p, string(task))
	before := len(messagesTo(t, f.Daemon, state.AgentParty("a1")))

	f.dispatchGitHub(t.Context(), checkEvent("completed", "ci-ok", "failure", "h1"))
	msgs := messagesTo(t, f.Daemon, state.AgentParty("a1"))[before:]
	require.Len(t, msgs, 1)
	assert.Equal(t, state.KindSystem, msgs[0].Kind)
	assert.Contains(t, msgs[0].Body, "ci-ok")

	// A repeated delivery and a workflow_run for the same PR/commit/check
	// don't notify again.
	f.dispatchGitHub(t.Context(), checkEvent("completed", "ci-ok", "failure", "h1"))
	f.dispatchGitHub(t.Context(), workflowEvent("completed", "ci", "failure", "h1"))
	assert.Len(t, messagesTo(t, f.Daemon, state.AgentParty("a1"))[before:], 1)

	// A new commit failing the same check is a new notice.
	cf.rv.Head = "h2"
	cf.runs["h2"] = []forge.CheckRun{{Name: "ci-ok", Status: "completed", Conclusion: "failure", Completed: true}}
	f.dispatchGitHub(t.Context(), checkEvent("completed", "ci-ok", "failure", "h2"))
	assert.Len(t, messagesTo(t, f.Daemon, state.AgentParty("a1"))[before:], 2)
}

func TestARepeatedFailedCheckDoesNotNotifyTheUserTwice(t *testing.T) {
	f, _, _, _ := newCheckFixture(t, nil)
	f.dispatchGitHub(t.Context(), checkEvent("completed", "ci-ok", "failure", "h1"))
	f.dispatchGitHub(t.Context(), checkEvent("completed", "ci-ok", "failure", "h1"))
	assert.Len(t, userInbox(t, f.Daemon), 1, "a second delivery is durably deduped")
}

func TestAFailedCheckReachesTheEpicLeadNotTheEndedAgent(t *testing.T) {
	f, _, _ := newCheckDaemon(t)
	epic := f.workflowTicket("epic", &tickets.Workflow{Stage: tickets.StageLeadIntake, Ctx: tickets.WorkflowCtx{
		Kind: tickets.WorkflowEpic, Lead: "lead",
	}})
	_, err := f.state.Agents.Create(t.Context(), &state.NewAgent{
		ID: "lead", Ticket: epic, Harness: "claude-code", Driver: "stream-json",
		Pool: state.PoolNormal, State: state.StateStarting, TokenHash: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
	})
	require.NoError(t, err)
	task := addCheckTask(t, f, &tickets.Workflow{
		Stage: tickets.StageApproved, Parent: epic, Epic: epic,
		Ctx: tickets.WorkflowCtx{
			Kind: tickets.WorkflowTask, Lead: "lead",
			PRs: []tickets.PullRequest{{ID: pull12, Head: "h1"}},
		},
	})
	_, err = f.state.Agents.Create(t.Context(), &state.NewAgent{
		ID: "dev", Ticket: task, Harness: "claude-code", Driver: "stream-json",
		Pool: state.PoolNormal, State: state.StateWorking, TokenHash: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
	})
	require.NoError(t, err)
	_, err = f.state.Agents.SetState(t.Context(), &state.Transition{Agent: "dev", To: state.StateDone})
	require.NoError(t, err)

	f.dispatchGitHub(t.Context(), checkEvent("completed", "ci-ok", "failure", "h1"))
	lead := messagesTo(t, f.Daemon, state.AgentParty("lead"))
	require.Len(t, lead, 1)
	assert.Contains(t, lead[0].Body, "ci-ok")
	assert.Empty(t, messagesTo(t, f.Daemon, state.AgentParty("dev")), "the ended agent gets nothing new")
	assert.Empty(t, userInbox(t, f.Daemon))
}

func TestAFailedCheckWithNoLiveAgentOrLeadReachesTheUser(t *testing.T) {
	f, _, _ := newCheckDaemon(t)
	epic := f.workflowTicket("epic", &tickets.Workflow{Stage: tickets.StageLeadIntake, Ctx: tickets.WorkflowCtx{
		Kind: tickets.WorkflowEpic, Lead: "lead",
	}})
	addCheckTask(t, f, &tickets.Workflow{
		Stage: tickets.StageApproved, Parent: epic, Epic: epic,
		Ctx: tickets.WorkflowCtx{
			Kind: tickets.WorkflowTask, Lead: "lead",
			PRs: []tickets.PullRequest{{ID: pull12, Head: "h1"}},
		},
	})

	f.dispatchGitHub(t.Context(), checkEvent("completed", "ci-ok", "failure", "h1"))
	msgs := userInbox(t, f.Daemon)
	require.NotEmpty(t, msgs)
	assert.Contains(t, msgs[len(msgs)-1].Body, "ci-ok")
	unread, err := f.state.Messages.Unread(t.Context(), state.UserParty)
	require.NoError(t, err)
	assert.NotEmpty(t, unread)
}

func TestAFailedCheckOnAStaleCommitIsIgnored(t *testing.T) {
	f, cf, task, p := newCheckFixture(t, nil)
	liveAgent(t, f.Daemon, p, string(task))
	cf.rv.Head = "h2"
	cf.runs["h2"] = []forge.CheckRun{{Name: "ci-ok", Status: "completed", Conclusion: "failure", Completed: true}}

	f.dispatchGitHub(t.Context(), checkEvent("completed", "ci-ok", "failure", "h1"))
	assert.Empty(t, messagesTo(t, f.Daemon, state.AgentParty("a1")))
}

func TestNonRequiredCheckAndInProgressEventsAreIgnored(t *testing.T) {
	f, cf, task, p := newCheckFixture(t, nil)
	liveAgent(t, f.Daemon, p, string(task))
	cf.runs["h1"] = []forge.CheckRun{
		{Name: "ci-ok", Status: "completed", Conclusion: "success", Completed: true},
		{Name: "macos", Status: "completed", Conclusion: "failure", Completed: true},
	}

	f.dispatchGitHub(t.Context(), checkEvent("completed", "macos", "failure", "h1"))
	f.dispatchGitHub(t.Context(), checkEvent("in_progress", "ci-ok", "failure", "h1"))
	f.dispatchGitHub(t.Context(), workflowEvent("completed", "macos", "failure", "h1"))
	assert.Empty(t, messagesTo(t, f.Daemon, state.AgentParty("a1")))
}

func TestAFailedCheckNoticeKeepsApprovalAndANewPushClearsIt(t *testing.T) {
	f, _, task, p := newCheckFixture(t, func(wf *tickets.Workflow) {
		wf.Ctx.Approved = map[string]string{pull12: "h1"}
	})
	liveAgent(t, f.Daemon, p, string(task))

	f.dispatchGitHub(t.Context(), checkEvent("completed", "ci-ok", "failure", "h1"))
	wf, err := f.agents.Flow().Of(t.Context(), task)
	require.NoError(t, err)
	assert.Equal(t, tickets.StageApproved, wf.Stage)
	assert.Equal(t, "h1", wf.Ctx.Approved[pull12])

	f.dispatchGitHub(t.Context(), &githubhook.Event{
		Kind: "pull_request", Action: "synchronize", Repo: "owner/app", PRNumber: "12",
		Actor: "bob", HTMLURL: pull12, HeadSHA: "h2",
	})
	wf, err = f.agents.Flow().Of(t.Context(), task)
	require.NoError(t, err)
	assert.Nil(t, wf.Ctx.Approved, "a new push clears approval")
	assert.Equal(t, tickets.StageInReview, wf.Stage)
}

func TestAFailedCheckNoticeDoesNotAnswerAnOpenAsk(t *testing.T) {
	f, _, task, p := newCheckFixture(t, nil)
	liveAgent(t, f.Daemon, p, string(task))
	_, err := f.state.Messages.Ask(t.Context(), &state.NewAsk{From: "a1", Question: "which way?"})
	require.NoError(t, err)

	f.dispatchGitHub(t.Context(), checkEvent("completed", "ci-ok", "failure", "h1"))
	asks, err := f.state.Messages.OpenAsksFrom(t.Context(), "a1")
	require.NoError(t, err)
	assert.Len(t, asks, 1)
}

func TestAFailedCheckEventDoesNotBorrowAnotherChecksFailure(t *testing.T) {
	f, cf, task, p := newCheckFixture(t, nil)
	liveAgent(t, f.Daemon, p, string(task))
	cf.runs["h1"] = []forge.CheckRun{
		{Name: "ci-ok", Status: "completed", Conclusion: "failure", Completed: true},
		{Name: "macos", Status: "completed", Conclusion: "failure", Completed: true},
	}
	// A non-required check_run event doesn't borrow another check's failure.
	f.dispatchGitHub(t.Context(), checkEvent("completed", "macos", "failure", "h1"))
	assert.Empty(t, messagesTo(t, f.Daemon, state.AgentParty("a1")))

	// Direct helpers skip no review and reject a notice with no PR URL.
	assert.Nil(t, failedRuns(nil))
	require.Error(t, f.Daemon.noticeFailedCheck(t.Context(), task, "", "h1", forge.CheckRun{Name: "ci-ok"}, true))
}

func TestAFailedCheckWithNoRequiredListNotifiesEveryFailedCheck(t *testing.T) {
	f, cf, task, p := newCheckFixture(t, nil)
	liveAgent(t, f.Daemon, p, string(task))
	// No required list anywhere: the forge has none configured and the repo
	// config sets none.
	cf.required, cf.unknown = nil, true
	cf.runs["h1"] = []forge.CheckRun{
		{Name: "ci-ok", ID: "1", Status: "completed", Conclusion: "failure", Completed: true},
		{Name: "macos", ID: "2", Status: "completed", Conclusion: "failure", Completed: true},
	}
	f.dispatchGitHub(t.Context(), checkEvent("completed", "macos", "failure", "h1"))
	msgs := messagesTo(t, f.Daemon, state.AgentParty("a1"))
	require.Len(t, msgs, 1)
	assert.Contains(t, msgs[0].Body, "macos")
	assert.Contains(t, msgs[0].Body, "Whether this check is required is unknown")
}

func TestAFailedCheckWithUnreadableRequiredListNotifies(t *testing.T) {
	f, cf, task, p := newCheckFixture(t, nil)
	liveAgent(t, f.Daemon, p, string(task))
	cf.requiredErr = assert.AnError
	f.dispatchGitHub(t.Context(), checkEvent("completed", "ci-ok", "failure", "h1"))
	msgs := messagesTo(t, f.Daemon, state.AgentParty("a1"))
	require.Len(t, msgs, 1)
	assert.Contains(t, msgs[0].Body, "Whether this check is required is unknown")
}

func TestAFailedCheckReadErrorsStillNotifyFromTheEvent(t *testing.T) {
	t.Run("reading the PR fails", func(t *testing.T) {
		f, cf, task, p := newCheckFixture(t, nil)
		liveAgent(t, f.Daemon, p, string(task))
		cf.reviewErr = assert.AnError
		f.dispatchGitHub(t.Context(), checkEvent("completed", "ci-ok", "failure", "h1"))
		msgs := messagesTo(t, f.Daemon, state.AgentParty("a1"))
		require.Len(t, msgs, 1)
		assert.Contains(t, msgs[0].Body, "ci-ok")
		assert.Contains(t, msgs[0].Body, "Whether this check is required is unknown")
	})
	t.Run("reading the checks fails", func(t *testing.T) {
		f, cf, task, p := newCheckFixture(t, nil)
		liveAgent(t, f.Daemon, p, string(task))
		cf.checksErr = assert.AnError
		f.dispatchGitHub(t.Context(), checkEvent("completed", "ci-ok", "failure", "h1"))
		assert.Len(t, messagesTo(t, f.Daemon, state.AgentParty("a1")), 1)
	})
	t.Run("a missing review notifies nobody", func(t *testing.T) {
		f, cf, task, p := newCheckFixture(t, nil)
		liveAgent(t, f.Daemon, p, string(task))
		cf.reviewNil = true
		f.dispatchGitHub(t.Context(), checkEvent("completed", "ci-ok", "failure", "h1"))
		assert.Empty(t, messagesTo(t, f.Daemon, state.AgentParty("a1")))
	})
	t.Run("a failed read on a stale commit stays quiet", func(t *testing.T) {
		f, cf, task, p := newCheckFixture(t, nil)
		liveAgent(t, f.Daemon, p, string(task))
		cf.reviewErr = assert.AnError
		f.dispatchGitHub(t.Context(), checkEvent("completed", "ci-ok", "failure", "h2"))
		assert.Empty(t, messagesTo(t, f.Daemon, state.AgentParty("a1")))
	})
}

func TestASecondFailureOnTheSameCommitNotifiesAgain(t *testing.T) {
	f, cf, task, p := newCheckFixture(t, nil)
	liveAgent(t, f.Daemon, p, string(task))
	f.dispatchGitHub(t.Context(), checkEvent("completed", "ci-ok", "failure", "h1"))
	f.dispatchGitHub(t.Context(), checkEvent("completed", "ci-ok", "failure", "h1"))
	assert.Len(t, messagesTo(t, f.Daemon, state.AgentParty("a1")), 1, "the same run notifies once")
	// A re-run of the check on the same commit is a new run.
	cf.runs["h1"][0].ID = "2"
	f.dispatchGitHub(t.Context(), checkEvent("completed", "ci-ok", "failure", "h1"))
	assert.Len(t, messagesTo(t, f.Daemon, state.AgentParty("a1")), 2, "a second run failing notifies again")
}

func TestAnUnverifiedReviewDoesNotGetAFailedCheckNotice(t *testing.T) {
	f, _, task, _ := newCheckFixture(t, nil)
	require.NoError(t, f.state.Reviews.Put(t.Context(), &state.Review{
		Ticket: task, Repo: "app", URL: pull12, Number: 12, State: "open", Branch: "b", Head: "h1",
	}))
	f.dispatchGitHub(t.Context(), checkEvent("completed", "ci-ok", "failure", "h1"))
	assert.Empty(t, userInbox(t, f.Daemon))
}
