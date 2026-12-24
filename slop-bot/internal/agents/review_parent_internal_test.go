package agents

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-bot/internal/forge"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func TestBodyLinksParentIssue(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		body string
		want bool
	}{
		"bare hash":            {body: "Part of #34", want: true},
		"project hash":         {body: "Part of o/app#34", want: true},
		"case-insensitive":     {body: "part of O/APP#34", want: true},
		"punctuation":          {body: "Part of #34 — do not close #34", want: true},
		"missing Part of":      {body: "Closes #34", want: false},
		"different number":     {body: "Part of #340", want: false},
		"different project":    {body: "Part of o/other#34", want: false},
		"no issue reference":   {body: "Part of the epic", want: false},
		"project wrong prefix": {body: "Part of x/o/app#34", want: false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, bodyLinksParentIssue(tc.body, "o/app", 34))
		})
	}
}

func TestClosesIssue(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		refs []forge.IssueRef
		want bool
	}{
		"same project":       {refs: []forge.IssueRef{{Project: "o/app", Number: 34}}, want: true},
		"case-insensitive":   {refs: []forge.IssueRef{{Project: "O/APP", Number: 34}}, want: true},
		"no project on fake": {refs: []forge.IssueRef{{Number: 34}}, want: true},
		"other project":      {refs: []forge.IssueRef{{Project: "o/other", Number: 34}}, want: false},
		"other number":       {refs: []forge.IssueRef{{Project: "o/app", Number: 3}}, want: false},
		"empty":              {want: false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, closesIssue(tc.refs, "o/app", 34))
		})
	}
}

func TestSplitIssueRef(t *testing.T) {
	t.Parallel()
	project, number, ok := splitIssueRef("o/app#34")
	assert.True(t, ok)
	assert.Equal(t, "o/app", project)
	assert.Equal(t, 34, number)
	for _, bad := range []string{"", "o/app", "#34", "o/app#", "o/app#x", "o/app#0"} {
		_, _, ok := splitIssueRef(bad)
		assert.False(t, ok, bad)
	}
}

func TestWorkflowPRMerged(t *testing.T) {
	t.Parallel()
	wf := &tickets.Workflow{Ctx: tickets.WorkflowCtx{PRs: []tickets.PullRequest{
		{ID: "https://example.test/pr/1", Merged: true},
		{ID: "https://example.test/pr/2"},
	}}}
	assert.True(t, workflowPRMerged(wf, "https://example.test/pr/1"))
	assert.False(t, workflowPRMerged(wf, "https://example.test/pr/2"))
	assert.False(t, workflowPRMerged(nil, "https://example.test/pr/1"))
}
