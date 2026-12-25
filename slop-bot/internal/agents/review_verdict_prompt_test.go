package agents_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

const promptPR = "https://example.test/pr/1"

func startReviewForPrompt(t *testing.T) (*fixture, *tickets.Ticket, *fake.Session, ident.Principal) {
	t.Helper()
	f := newFixture(t, roleCfg)
	f.reviews = feedbackReviews{[]state.Review{{URL: promptPR, Head: "h1", State: "open", Verified: true}}}
	f.restartWith(nil)
	ctx := context.Background()
	tk := f.workflowTask("review verdict prompt")
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	s1 := f.session()
	f.user(s1)
	dev := f.agentFor(tk.ID)
	f.roleTurn(s1, func() {
		require.NoError(t, f.mgr.Review(ctx, ident.AgentPrincipal(dev.ID, tk.ID), "submit", promptPR, "ready"))
	})
	f.await(agents.EventFinished, of(dev.ID))
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	s2 := f.session()
	f.user(s2)
	rev := f.agentFor(tk.ID)
	require.Equal(t, state.PoolReview, rev.Pool)
	return f, tk, s2, ident.AgentPrincipal(rev.ID, tk.ID)
}

func assertVerdictPrompt(t *testing.T, text string) {
	t.Helper()
	assert.Contains(t, text, "/usr/bin/slop-bot review approve --note")
	assert.Contains(t, text, "/usr/bin/slop-bot review request-changes --note")
	assert.Contains(t, text, promptPR+" at h1")
	assert.Contains(t, text, "PR comment does not record a verdict")
}

func exhaustReviewerPrompts(t *testing.T, f *fixture, s *fake.Session) {
	t.Helper()
	f.turn(s, nil)
	assertVerdictPrompt(t, f.user(s).Text)
	f.turn(s, nil)
	assertVerdictPrompt(t, f.user(s).Text)
	f.turn(s, nil)
}

// awaitFreshReviewer waits for old's end, logged as end, and the start of the
// reviewer that replaces it, which takes nothing over from old and so may
// start before old's end is logged.
func awaitFreshReviewer(t *testing.T, f *fixture, tk *tickets.Ticket, old ident.AgentID, end string) (*state.Agent, *fake.Session) {
	t.Helper()
	f.inAnyOrder(
		func() { f.await(end, of(old)) },
		func() {
			f.await(agents.EventSpawned, func(e *state.Event) bool { return e.Ticket == tk.ID && e.Agent != old })
		},
	)
	f.mgr.WaitStarts()
	fresh := f.agentFor(tk.ID)
	require.NotEqual(t, old, fresh.ID, "a fresh reviewer replaced the old one")
	require.Equal(t, state.PoolReview, fresh.Pool)
	s := f.session()
	f.user(s)
	return fresh, s
}

func TestReviewerThatIgnoresPromptsIsReplacedAndFreshVerdictMovesWorkflow(t *testing.T) {
	t.Parallel()
	f, tk, s, _ := startReviewForPrompt(t)
	ctx := context.Background()
	rev := f.agentFor(tk.ID)

	exhaustReviewerPrompts(t, f, s)
	fresh, freshSession := awaitFreshReviewer(t, f, tk, rev.ID, agents.EventFinished)

	wf, err := f.workflow(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StageReviewing, wf.Stage)
	assert.Equal(t, fresh.ID, wf.Ctx.Reviewer)
	assert.Equal(t, 2, wf.Ctx.ReviewAttempts)
	assert.Zero(t, wf.Ctx.ReviewPrompts, "the replacement starts a fresh prompt count")
	assert.Empty(t, wf.Ctx.ReviewPromptAgent)
	assert.False(t, wf.Ctx.ReviewAbandoned)

	f.roleTurn(freshSession, func() {
		require.NoError(t, f.mgr.Review(ctx, ident.AgentPrincipal(fresh.ID, tk.ID), "approve", "", "looks good"))
	})
	wf, err = f.workflow(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StageApproved, wf.Stage)
	assert.Zero(t, wf.Ctx.ReviewAttempts, "a recorded verdict resets the round")
	assert.False(t, wf.Ctx.ReviewAbandoned)
}

func TestFreshReviewerThatAlsoRecordsNothingStopsAndTellsTheUser(t *testing.T) {
	t.Parallel()
	f, tk, s, _ := startReviewForPrompt(t)
	ctx := context.Background()
	rev := f.agentFor(tk.ID)

	exhaustReviewerPrompts(t, f, s)
	fresh, freshSession := awaitFreshReviewer(t, f, tk, rev.ID, agents.EventFinished)

	exhaustReviewerPrompts(t, f, freshSession)
	var body string
	f.inAnyOrder(
		func() { f.await(agents.EventFinished, of(fresh.ID)) },
		func() {
			told := f.await(agents.EventUserTold, toldContaining(string(tk.ID)))
			body = payloadOf[api.UserToldPayload](t, told).Body
		},
	)
	require.NoError(t, f.mgr.SchedulerPass(ctx))
	assert.Contains(t, body, string(tk.ID))
	assert.Contains(t, body, promptPR)
	assert.Contains(t, body, "not approved")
	wf, err := f.workflow(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StageReviewing, wf.Stage)
	assert.True(t, wf.Ctx.ReviewAbandoned)
	assert.Equal(t, tickets.ReviewAttemptLimit, wf.Ctx.ReviewAttempts)
	assert.Empty(t, wf.Ctx.Approved, "the ticket stays unapproved")

	// Another pass, and a restart reading the shared workflow row, relaunch
	// nothing and do not tell the user again.
	assert.Equal(t, 1, f.count(func(e *state.Event) bool {
		return string(e.Type) == agents.EventUserTold && toldContaining(string(tk.ID))(e)
	}))
	from := f.cursor
	f.restartWith(nil)
	require.NoError(t, f.mgr.SchedulerPass(ctx))
	f.noLiveAgent(tk.ID)
	assert.Zero(t, f.count(func(e *state.Event) bool {
		return e.Seq > from && string(e.Type) == agents.EventSpawned
	}))
	assert.Equal(t, 1, f.count(func(e *state.Event) bool {
		return string(e.Type) == agents.EventUserTold && toldContaining(string(tk.ID))(e)
	}))
	wf, err = f.workflow(ctx, tk.ID)
	require.NoError(t, err)
	assert.True(t, wf.Ctx.ReviewAbandoned)
	assert.Equal(t, tickets.StageReviewing, wf.Stage)
}

// A user comment arriving on a host that never ran the reviewer still opens
// the shared abandoned review round.
func TestACommentOpensAnAbandonedReviewOnAHostWithoutTheReviewer(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := context.Background()
	tk := f.fileInWorkflow(ident.UserPrincipal(), &tickets.NewTicket{
		Title: "shared abandoned review", Assignee: "ada", Repos: []string{"app"}, Status: tickets.StatusOpen,
	}, &tickets.Workflow{
		Stage: tickets.StageReviewing,
		Ctx: tickets.WorkflowCtx{
			Kind: tickets.WorkflowTask, Dev: "dev", Reviewer: "remote-rev",
			ReviewAttempts: tickets.ReviewAttemptLimit, ReviewAbandoned: true,
			PRs: []tickets.PullRequest{{ID: promptPR, Head: "h1"}},
		},
	})
	f.setStatus(tk.ID, tickets.StatusInProgress)
	f.mgr.NoticeComment(ctx, ident.UserPrincipal(), tk.ID, "please review this again")
	wf, err := f.workflow(ctx, tk.ID)
	require.NoError(t, err)
	assert.False(t, wf.Ctx.ReviewAbandoned)
	assert.Less(t, wf.Ctx.ReviewAttempts, tickets.ReviewAttemptLimit)
}

// If the chart refuses a start, the scheduler tries once, parks the ticket
// as misconfigured, tells the user once, and then waits.
func TestAChartRefusedStartFailsOnceThenWaits(t *testing.T) {
	t.Parallel()
	f, tk, s, _ := startReviewForPrompt(t)
	ctx := context.Background()
	rev := f.agentFor(tk.ID)
	exhaustReviewerPrompts(t, f, s)
	fresh, freshSession := awaitFreshReviewer(t, f, tk, rev.ID, agents.EventFinished)
	exhaustReviewerPrompts(t, f, freshSession)
	f.inAnyOrder(
		func() { f.await(agents.EventFinished, of(fresh.ID)) },
		func() {
			f.await(agents.EventUserTold, toldContaining("Comment on the ticket to ask for another review"))
		},
	)

	// A ticket change revives the ended reviewer, and the scheduler starts a
	// successor whose appointment the chart refuses: the round is used up.
	f.mgr.NoticeChange(ctx, ident.UserPrincipal(), tk.ID, "title changed")
	failed := f.await(agents.EventSpawnFailed, func(e *state.Event) bool { return e.Ticket == tk.ID })
	told := f.await(agents.EventUserTold, toldContaining("won't be scheduled"))
	assert.Contains(t, payloadOf[api.UserToldPayload](t, told).Body, string(tk.ID))
	f.mgr.WaitStarts()

	got, err := f.tickets.Get(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StatusMisconfigured, got.Status)
	wf, err := f.workflow(ctx, tk.ID)
	require.NoError(t, err)
	assert.True(t, wf.Ctx.ReviewAbandoned)
	assert.Equal(t, tickets.ReviewAttemptLimit, wf.Ctx.ReviewAttempts)

	// More scheduler passes must not retry the refused start or tell again.
	for range 3 {
		require.NoError(t, f.mgr.SchedulerPass(ctx))
		f.mgr.WaitStarts()
	}
	assert.Equal(t, 1, f.count(func(e *state.Event) bool {
		return string(e.Type) == agents.EventSpawnFailed && e.Ticket == tk.ID
	}))
	assert.Equal(t, 1, f.count(func(e *state.Event) bool {
		return string(e.Type) == agents.EventUserTold && toldContaining("won't be scheduled")(e)
	}))
	assert.Equal(t, 1, f.count(func(e *state.Event) bool {
		return string(e.Type) == agents.EventUserTold && toldContaining("Comment on the ticket to ask for another review")(e)
	}))
	assert.GreaterOrEqual(t, failed.Seq, int64(0))
}

// What the user is told to do once reviews are given up has to work: the
// comment starts a reviewer, whose verdict moves the ticket on.
func TestACommentAfterAnAbandonedReviewGetsAnotherOne(t *testing.T) {
	t.Parallel()
	f, tk, s, _ := startReviewForPrompt(t)
	ctx := context.Background()
	rev := f.agentFor(tk.ID)
	exhaustReviewerPrompts(t, f, s)
	fresh, freshSession := awaitFreshReviewer(t, f, tk, rev.ID, agents.EventFinished)
	exhaustReviewerPrompts(t, f, freshSession)
	f.inAnyOrder(
		func() { f.await(agents.EventFinished, of(fresh.ID)) },
		func() {
			f.await(agents.EventUserTold, toldContaining("Comment on the ticket to ask for another review"))
		},
	)

	_, err := f.tickets.Comment(ctx, ident.UserPrincipal(), tk.ID, "please review this again")
	require.NoError(t, err)
	f.mgr.OnReopened(func() {
		require.NoError(t, f.mgr.SchedulerPass(ctx))
		f.mgr.WaitStarts()
	})
	f.setStatus(tk.ID, tickets.StatusInProgress)
	f.mgr.NoticeComment(ctx, ident.UserPrincipal(), tk.ID, "please review this again")
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	again := f.agentFor(tk.ID)
	assert.Equal(t, state.PoolReview, again.Pool)
	third := f.session()
	assert.Contains(t, f.user(third).Text, "please review this again")
	f.roleTurn(third, func() {
		require.NoError(t, f.mgr.Review(ctx, ident.AgentPrincipal(again.ID, tk.ID), "approve", "", "looks good"))
	})
	wf, err := f.workflow(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StageApproved, wf.Stage)
}

func TestAReviewerThatDiesIsReplacedByAFreshReviewer(t *testing.T) {
	t.Parallel()
	f, tk, s, _ := startReviewForPrompt(t)
	ctx := context.Background()
	rev := f.agentFor(tk.ID)

	for range 3 {
		f.do(s, fake.Command{Cmd: fake.CmdExit, Code: 3})
		s = f.session()
		require.True(t, s.Resumed)
		f.user(s)
	}
	f.do(s, fake.Command{Cmd: fake.CmdExit, Code: 3})
	fresh, _ := awaitFreshReviewer(t, f, tk, rev.ID, agents.EventReleased)

	wf, err := f.workflow(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, fresh.ID, wf.Ctx.Reviewer)
	assert.Equal(t, 2, wf.Ctx.ReviewAttempts)
	assert.False(t, wf.Ctx.ReviewAbandoned)
}

func TestAFailedReviewerTurnIsNotPromptedForAVerdict(t *testing.T) {
	t.Parallel()
	f, tk, s, _ := startReviewForPrompt(t)
	ctx := context.Background()
	rev := f.agentFor(tk.ID)

	f.do(s, fake.Command{Cmd: fake.CmdTurnStart})
	f.do(s, fake.Command{Cmd: fake.CmdTurnEnd, Outcome: string(harness.TurnFailed), Text: "boom"})
	told := f.await(agents.EventUserTold, of(rev.ID))
	body := payloadOf[api.UserToldPayload](t, told).Body
	assert.Contains(t, body, "turn failed")
	assert.NotContains(t, body, "review approve")
	assert.Equal(t, state.StateStalled, f.agentFor(tk.ID).State)
	wf, err := f.workflow(ctx, tk.ID)
	require.NoError(t, err)
	assert.Zero(t, wf.Ctx.ReviewPrompts)
}

func TestReviewerPromptedThenRequestChangesResumesDev(t *testing.T) {
	t.Parallel()
	f, tk, s, revP := startReviewForPrompt(t)
	ctx := context.Background()
	rev := f.agentFor(tk.ID)

	f.turn(s, nil)
	assertVerdictPrompt(t, f.user(s).Text)

	f.roleTurn(s, func() {
		require.NoError(t, f.mgr.Review(ctx, revP, "request-changes", "", "Needs work: add tests"))
	})
	wf, err := f.workflow(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StageChangesRequested, wf.Stage)
	assert.Zero(t, wf.Ctx.ReviewPrompts)
	assert.Empty(t, wf.Ctx.ReviewPromptAgent)
	f.await(agents.EventFinished, of(rev.ID))
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	dev := f.agentFor(tk.ID)
	assert.Equal(t, state.PoolDev, dev.Pool)
}

func TestReviewerPromptCountSurvivesRestart(t *testing.T) {
	t.Parallel()
	f, tk, s, _ := startReviewForPrompt(t)
	ctx := context.Background()
	rev := f.agentFor(tk.ID)

	f.turn(s, nil)
	assertVerdictPrompt(t, f.user(s).Text)
	wf, err := f.workflow(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, 1, wf.Ctx.ReviewPrompts)

	// Cut the reviewer's next turn short by unassigning the ticket so the
	// daemon can stop and come back, then resume the same conversation.
	f.do(s, fake.Command{Cmd: fake.CmdTurnStart})
	f.assign(tk.ID, "")
	_, err = s.Expect(f.ctx(), fake.RepInterrupt)
	require.NoError(t, err)
	f.stopped(rev.ID)
	f.restartWith(nil)
	f.assign(tk.ID, "ada")
	f.await(agents.EventReassigned, of(rev.ID))
	resumed := f.session()
	require.Equal(t, s.ID, resumed.ID)
	got := f.user(resumed).Text
	for !strings.Contains(got, "review approve --note") {
		f.turn(resumed, nil)
		got += f.user(resumed).Text
	}
	assertVerdictPrompt(t, got)
	wf, err = f.workflow(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, 2, wf.Ctx.ReviewPrompts, "the restarted daemon read the count from the shared workflow row")
}

func TestReviewerPromptCountComesFromSharedWorkflowState(t *testing.T) {
	t.Parallel()
	f, tk, s, _ := startReviewForPrompt(t)
	ctx := context.Background()
	rev := f.agentFor(tk.ID)

	// Another host has already recorded the first prompt in ticketing; this
	// daemon has no local count and must continue from the shared row.
	_, err := f.tickets.ChangeWorkflow(ctx, ident.UserPrincipal(), tk.ID, &tickets.WorkflowChange{
		Event: tickets.WorkflowReviewPrompt{
			WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorSystem}},
			Agent:             rev.ID,
			Count:             1,
		},
	})
	require.NoError(t, err)

	f.turn(s, nil)
	assertVerdictPrompt(t, f.user(s).Text)
	wf, err := f.workflow(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, 2, wf.Ctx.ReviewPrompts)

	f.turn(s, nil)
	fresh, _ := awaitFreshReviewer(t, f, tk, rev.ID, agents.EventFinished)
	wf, err = f.workflow(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, 2, wf.Ctx.ReviewAttempts, "the replacement extends the shared round")
	assert.Equal(t, fresh.ID, wf.Ctx.Reviewer)
	assert.Zero(t, wf.Ctx.ReviewPrompts, "the fresh reviewer starts its own prompt count")
}

func TestALGTMPRCommentWithoutAVerdictNeverApprovesTheTicket(t *testing.T) {
	t.Parallel()
	f, tk, s, _ := startReviewForPrompt(t)
	ctx := context.Background()

	require.NoError(t, f.mgr.NoticeExternal(ctx, tk.ID, `@reviewer commented on PR: "LGTM"`))
	got := f.user(s)
	assert.Contains(t, got.Text, "LGTM")
	f.turn(s, nil)
	assertVerdictPrompt(t, f.user(s).Text)
	wf, err := f.workflow(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StageReviewing, wf.Stage)
	assert.Empty(t, wf.Ctx.Approved, "a PR comment is not a recorded verdict")
}
