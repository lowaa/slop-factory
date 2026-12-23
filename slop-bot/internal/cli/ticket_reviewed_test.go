package cli

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
)

func TestReviewedFromWorkflowNamesOnlyTheShownHeads(t *testing.T) {
	t.Parallel()
	assert.Empty(t, reviewedFromWorkflow(nil))
	got := reviewedFromWorkflow(&api.Workflow{PRs: []api.WorkflowPR{
		{ID: "open", Head: "h1"},
		{ID: "merged", Head: "old", Merged: true, MergedHead: "h2"},
		{ID: "merged-no-head", Head: "h3", Merged: true},
		{ID: "closed", Head: "h4", Closed: true},
		{ID: "no-head"},
	}})
	assert.Equal(t, map[string]string{
		"open": "h1", "merged": "h2", "merged-no-head": "h3",
	}, got)
}
