package cli

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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

func TestApprovalCommitsAreShownAndNamed(t *testing.T) {
	t.Parallel()
	heads := map[string]string{"pr-1": "h1", "pr-2": "h2"}
	got, err := namedCommits(heads, []string{"pr-1=h1", "pr-2=h2"})
	require.NoError(t, err)
	assert.Equal(t, heads, got)
	for _, flags := range [][]string{
		{"pr-1=h1"},
		{"pr-1=wrong", "pr-2=h2"},
		{"pr-9=h9", "pr-2=h2"},
		{"nonsense"},
	} {
		_, err := namedCommits(heads, flags)
		assert.Error(t, err, "flags %v", flags)
	}
	var out strings.Builder
	require.NoError(t, writeCommits(&out, heads))
	assert.Contains(t, out.String(), "pr-1 @ h1")
	assert.Contains(t, out.String(), "pr-2 @ h2")

	var shown strings.Builder
	require.NoError(t, writeTicket(&shown, &api.Ticket{
		ID: "1", Title: "T",
		Workflow: &api.Workflow{Kind: "task", Stage: "reviewing", PRs: []api.WorkflowPR{{ID: "pr-1", Head: "h1"}}},
	}))
	assert.Contains(t, shown.String(), "commit pr-1 @ h1")
}
