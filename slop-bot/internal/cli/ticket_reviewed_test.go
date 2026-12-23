package cli

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/spf13/cobra"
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

func TestConfirmReadsYesAndNo(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]bool{"y\n": true, "YES\n": true, "n\n": false, "": false} {
		cmd := &cobra.Command{}
		cmd.SetIn(bytes.NewBufferString(in))
		var out bytes.Buffer
		cmd.SetOut(&out)
		got, err := confirm(cmd, "go? ")
		require.NoError(t, err)
		assert.Equal(t, want, got, "input %q", in)
		assert.Contains(t, out.String(), "go? ")
	}
	var b strings.Builder
	writeWorkflowCommits(&b, nil)
	assert.Empty(t, b.String())
	writeWorkflowCommits(&b, &api.Workflow{Kind: "task", Stage: "approved", PRs: []api.WorkflowPR{
		{ID: "pr-1", Head: "h1", Merged: true, MergedHead: "h2"},
		{ID: "pr-2", Head: "h3", Closed: true},
	}})
	assert.Contains(t, b.String(), "commit pr-1 @ h2 (merged)")
	assert.Contains(t, b.String(), "commit pr-2 @ h3 (closed)")
}

func TestDecideCommitsShowsAsksOrTakesFlags(t *testing.T) {
	t.Parallel()
	heads := map[string]string{"pr-1": "h1"}
	got, err := decideCommits(heads, nil, true, &strings.Builder{}, func(string) (bool, error) {
		t.Fatal("asked despite --yes")
		return false, nil
	})
	require.NoError(t, err)
	assert.Equal(t, heads, got)
	got, err = decideCommits(heads, nil, false, &strings.Builder{}, func(string) (bool, error) { return true, nil })
	require.NoError(t, err)
	assert.Equal(t, heads, got)
	_, err = decideCommits(heads, nil, false, &strings.Builder{}, func(string) (bool, error) { return false, nil })
	require.Error(t, err)
	_, err = decideCommits(heads, nil, false, &strings.Builder{}, func(string) (bool, error) { return false, errors.New("boom") })
	require.Error(t, err)
	got, err = decideCommits(heads, []string{"pr-1=h1"}, false, &strings.Builder{}, nil)
	require.NoError(t, err)
	assert.Equal(t, heads, got)
	got, err = decideCommits(nil, nil, false, &strings.Builder{}, nil)
	require.NoError(t, err)
	assert.Nil(t, got)
}
