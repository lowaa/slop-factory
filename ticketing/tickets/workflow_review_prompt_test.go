package tickets

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/ticketing/ident"
)

func reviewPromptEv(agent string, count int) WorkflowReviewPrompt {
	return WorkflowReviewPrompt{WorkflowEventBase: base("system"), Agent: ident.AgentID(agent), Count: count}
}

func TestReviewPromptCountsAreBoundedAndReset(t *testing.T) {
	tm := machineAt(t, WorkflowTask, StageReviewing, taskBase())
	got := allowed(t, tm.fire(t, reviewPromptEv("rev1", 1)), StageReviewing)
	assert.Equal(t, 1, got.ctx.ReviewPrompts)
	assert.Equal(t, ident.AgentID("rev1"), got.ctx.ReviewPromptAgent)
	got = allowed(t, tm.fire(t, reviewPromptEv("rev1", 2)), StageReviewing)
	assert.Equal(t, 2, got.ctx.ReviewPrompts)
	refused(t, tm.fire(t, reviewPromptEv("rev1", 2)))
	refused(t, tm.fire(t, reviewPromptEv("rev1", 1)))
	refused(t, tm.fire(t, reviewPromptEv("rev2", 1)))
	refused(t, tm.fire(t, WorkflowReviewPrompt{WorkflowEventBase: base("user"), Agent: "rev1", Count: 3}))

	got = allowed(t, tm.fire(t, changes("rev", "needs work")), StageChangesRequested)
	assert.Zero(t, got.ctx.ReviewPrompts)
	assert.Empty(t, got.ctx.ReviewPromptAgent)

	// A new round on the same reviewer starts its count again and an approval
	// clears it.
	allowed(t, tm.fire(t, startEv("dev")), StageDevWorking)
	allowed(t, tm.fire(t, submitPRs("dev", PullRequest{ID: "pr1", Head: "h1"})), StageInReview)
	allowed(t, tm.fire(t, revStart("rev")), StageReviewing)
	got = allowed(t, tm.fire(t, reviewPromptEv("rev1", 1)), StageReviewing)
	assert.Equal(t, 1, got.ctx.ReviewPrompts)
	got = allowed(t, tm.fire(t, approve("rev", map[string]string{"pr1": "h1"})), StageApproved)
	assert.Zero(t, got.ctx.ReviewPrompts)
	assert.Empty(t, got.ctx.ReviewPromptAgent)

	// Reopening clears it too.
	ctx := taskBase()
	ctx.ReviewPrompts = 2
	ctx.ReviewPromptAgent = "rev1"
	reopened := allowed(t, machineAt(t, WorkflowTask, StageDone, ctx).fire(t, reopen("user")), StageDevReady)
	assert.Zero(t, reopened.ctx.ReviewPrompts)
	assert.Empty(t, reopened.ctx.ReviewPromptAgent)

	// Moving the PR head gives the reviewer fresh prompts for the new commit.
	ctx = taskBase()
	ctx.ReviewPrompts = 2
	ctx.ReviewPromptAgent = "rev1"
	movedHead := allowed(t, machineAt(t, WorkflowTask, StageReviewing, ctx).fire(t, moved("pr1", "h2")), StageReviewing)
	assert.Zero(t, movedHead.ctx.ReviewPrompts)
	assert.Empty(t, movedHead.ctx.ReviewPromptAgent)
}

func TestReviewPromptRefusesUnmatchedReviewer(t *testing.T) {
	ctx := taskBase()
	ctx.ReviewPromptAgent = "rev1"
	ctx.ReviewPrompts = 2
	tm := machineAt(t, WorkflowTask, StageReviewing, ctx)
	refused(t, tm.fire(t, reviewPromptEv("rev2", 1)))
	refused(t, tm.fire(t, reviewPromptEv("rev1", 2)))
}

func TestReviewAttemptsAreBoundedAndReset(t *testing.T) {
	tm := machineAt(t, WorkflowTask, StageReviewing, taskBase())
	got := allowed(t, tm.fire(t, appoint(RoleReviewer, "rev2")), StageReviewing)
	assert.Equal(t, 1, got.ctx.ReviewAttempts)
	assert.Equal(t, ident.AgentID("rev2"), got.ctx.Reviewer)
	got = allowed(t, tm.fire(t, appoint(RoleReviewer, "rev3")), StageReviewing)
	assert.Equal(t, 2, got.ctx.ReviewAttempts)
	assert.Equal(t, ident.AgentID("rev3"), got.ctx.Reviewer)
	// A third reviewer is refused: the round has used its two attempts.
	refused(t, tm.fire(t, appoint(RoleReviewer, "rev4")))
	// Re-appointing the recorded reviewer is not a replacement.
	got = allowed(t, tm.fire(t, appoint(RoleReviewer, "rev3")), StageReviewing)
	assert.Equal(t, 2, got.ctx.ReviewAttempts)

	// Abandoning needs exhausted attempts and a system caller.
	ctx0 := taskBase()
	ctx0.ReviewAttempts = 1
	refused(t, machineAt(t, WorkflowTask, StageReviewing, ctx0).fire(t, WorkflowReviewAbandon{WorkflowEventBase: base("system")}))
	refused(t, machineAt(t, WorkflowTask, StageReviewing, ctx0).fire(t, WorkflowReviewAbandon{WorkflowEventBase: base("user")}))
	spent := taskBase()
	spent.ReviewAttempts = 2
	tmSpent := machineAt(t, WorkflowTask, StageReviewing, spent)
	got = allowed(t, tmSpent.fire(t, WorkflowReviewAbandon{WorkflowEventBase: base("system")}), StageReviewing)
	assert.True(t, got.ctx.ReviewAbandoned)
	refused(t, tmSpent.fire(t, WorkflowReviewAbandon{WorkflowEventBase: base("system")}))
	refused(t, tmSpent.fire(t, appoint(RoleReviewer, "rev2")))

	// A verdict resets the round.
	ctx0 = taskBase()
	ctx0.ReviewAttempts = 2
	ctx0.ReviewAbandoned = true
	approved := allowed(t, machineAt(t, WorkflowTask, StageReviewing, ctx0).fire(t, approve("rev", map[string]string{"pr1": "h1"})), StageApproved)
	assert.Zero(t, approved.ctx.ReviewAttempts)
	assert.False(t, approved.ctx.ReviewAbandoned)
	ctx1 := taskBase()
	ctx1.ReviewAttempts = 2
	ctx1.ReviewAbandoned = true
	changesReq := allowed(t, machineAt(t, WorkflowTask, StageReviewing, ctx1).fire(t, changes("rev", "needs work")), StageChangesRequested)
	assert.Zero(t, changesReq.ctx.ReviewAttempts)
	assert.False(t, changesReq.ctx.ReviewAbandoned)

	// Reopening resets the round too.
	ctx2 := taskBase()
	ctx2.ReviewAttempts = 2
	ctx2.ReviewAbandoned = true
	reopened := allowed(t, machineAt(t, WorkflowTask, StageDone, ctx2).fire(t, reopen("user")), StageDevReady)
	assert.Zero(t, reopened.ctx.ReviewAttempts)
	assert.False(t, reopened.ctx.ReviewAbandoned)

	// A new round gets a full attempt budget again.
	ctx3 := taskBase()
	ctx3.ReviewAttempts = 2
	ctx3.ReviewAbandoned = true
	tm3 := machineAt(t, WorkflowTask, StageChangesRequested, ctx3)
	got = allowed(t, tm3.fire(t, startEv("dev")), StageDevWorking)
	assert.Zero(t, got.ctx.ReviewAttempts)
	got = allowed(t, tm3.fire(t, submitPRs("dev", PullRequest{ID: "pr1", Head: "h2"})), StageInReview)
	assert.Zero(t, got.ctx.ReviewAttempts)
	assert.False(t, got.ctx.ReviewAbandoned)
}

func TestAUsersCommentOpensANewRoundAfterAbandonment(t *testing.T) {
	ctx := taskBase()
	ctx.ReviewAttempts = ReviewAttemptLimit
	ctx.ReviewAbandoned = true
	ctx.ReviewPrompts = 2
	ctx.ReviewPromptAgent = "rev1"
	tm := machineAt(t, WorkflowTask, StageReviewing, ctx)
	again := WorkflowReviewAgain{WorkflowEventBase: base("user")}
	got := allowed(t, tm.fire(t, again), StageReviewing)
	assert.Equal(t, ident.AgentID("rev1"), got.ctx.Reviewer)
	assert.Zero(t, got.ctx.ReviewAttempts)
	assert.False(t, got.ctx.ReviewAbandoned)
	assert.Zero(t, got.ctx.ReviewPrompts)
	assert.Empty(t, got.ctx.ReviewPromptAgent)
	// The new round has its full budget again.
	got = allowed(t, tm.fire(t, appoint(RoleReviewer, "rev2")), StageReviewing)
	assert.Equal(t, 1, got.ctx.ReviewAttempts)

	// An agent or system caller cannot open the round.
	fresh := taskBase()
	fresh.ReviewAttempts = ReviewAttemptLimit
	fresh.ReviewAbandoned = true
	for _, who := range []string{"rev", "system"} {
		refused(t, machineAt(t, WorkflowTask, StageReviewing, fresh).fire(t,
			WorkflowReviewAgain{WorkflowEventBase: base(who)}))
	}
	// A comment on a round that is not abandoned changes nothing.
	refused(t, machineAt(t, WorkflowTask, StageReviewing, taskBase()).fire(t,
		WorkflowReviewAgain{WorkflowEventBase: base("user")}))
}
