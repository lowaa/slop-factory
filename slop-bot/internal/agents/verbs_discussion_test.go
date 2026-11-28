package agents_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/tickets"
)

func TestDiscussionDecisionIsTheNewestRequestForReview(t *testing.T) {
	t.Parallel()
	const header = "**Discussion: a risky decision needs review.**"
	comments := []tickets.Comment{
		{Body: header + "\n\nold?"},
		{Body: "**Discussion resolved:** yes"},
		{Body: header + "\n\nnew?"},
		{Body: "a person chatting"},
	}
	assert.Equal(t, header+"\n\nnew?", agents.DiscussionDecision(comments))
	assert.Empty(t, agents.DiscussionDecision(comments[1:2]), "a resolution isn't a decision")
	assert.Empty(t, agents.DiscussionDecision(nil))
}
