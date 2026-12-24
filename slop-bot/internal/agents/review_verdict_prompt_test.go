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

func TestReviewerEndingWithoutVerdictIsPromptedForAVerdict(t *testing.T) {
	t.Parallel()
	f, tk, s, _ := startReviewForPrompt(t)
	ctx := context.Background()
	rev := f.agentFor(tk.ID)

	f.do(s, fake.Command{Cmd: fake.CmdTurnStart})
	require.NoError(t, f.mgr.NoticeExternal(ctx, tk.ID, `@reviewer commented on PR: "Needs work"`))
	comment := f.user(s)
	assert.Contains(t, comment.Text, "Needs work")
	f.do(s, fake.Command{Cmd: fake.CmdTurnEnd})

	prompt := f.user(s)
	assertVerdictPrompt(t, prompt.Text)
	wf, err := f.workflow(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StageReviewing, wf.Stage)
	assert.Empty(t, wf.Ctx.Approved)
	assert.Equal(t, 1, wf.Ctx.ReviewPrompts)
	assert.Equal(t, rev.ID, wf.Ctx.ReviewPromptAgent)

	// A second quiet turn gets the second prompt, then the cap sends the agent
	// to the stall path instead of prompting again.
	f.turn(s, nil)
	assertVerdictPrompt(t, f.user(s).Text)
	wf, err = f.workflow(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, 2, wf.Ctx.ReviewPrompts)
	f.turn(s, nil)
	told := f.await(agents.EventUserTold, of(rev.ID))
	body := payloadOf[api.UserToldPayload](t, told).Body
	assert.Contains(t, body, string(rev.ID))
	assert.Contains(t, body, string(tk.ID))
	assert.Contains(t, body, "keeps stopping without saying why")
	assert.Equal(t, state.StateStalled, f.agentFor(tk.ID).State)
	wf, err = f.workflow(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, 2, wf.Ctx.ReviewPrompts)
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
	f.await(agents.EventState, toState(state.StateStalled))
	wf, err = f.workflow(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, 2, wf.Ctx.ReviewPrompts, "the cap holds from the shared count")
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
