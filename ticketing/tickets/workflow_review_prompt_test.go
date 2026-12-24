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
