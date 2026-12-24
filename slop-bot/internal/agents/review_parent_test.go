package agents_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/forge"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

type mapProjects map[string]string

func (p mapProjects) Of(_ context.Context, r *config.Repo) (string, error) {
	return p[r.Name], nil
}

func (f *fixture) childWorkflow(parentIssue int) *tickets.Ticket {
	f.t.Helper()
	ctx := context.Background()
	parent, err := f.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{
		Title: "epic", Assignee: "ada", Repos: []string{"app"}, Status: tickets.StatusOpen,
	})
	require.NoError(f.t, err)
	if parentIssue != 0 {
		_, err = f.tickets.Update(ctx, ident.UserPrincipal(), parent.ID, &tickets.TicketChange{
			Share: &tickets.Share{Project: "o/app", Issue: parentIssue, Machine: "m1"},
		})
		require.NoError(f.t, err)
	}
	child, err := f.tickets.Create(ctx, ident.AgentPrincipal("lead-x", parent.ID), &tickets.NewTicket{
		Title: "child work", Assignee: "ada", Repos: []string{"app"}, Status: tickets.StatusPreparing,
	})
	require.NoError(f.t, err)
	f.importWorkflow(ctx, &tickets.Workflow{
		Ticket: child.ID, Stage: tickets.StageDevReady, Parent: parent.ID, Epic: parent.ID,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask},
	})
	f.mgr.Kick()
	f.await(agents.EventSpawned, heldFor(child.ID))
	f.mgr.WaitStarts()
	return child
}

const childPR = "https://example.test/pr/7"

func (f *fixture) submitChildPR(t *testing.T, child *tickets.Ticket) error {
	t.Helper()
	ctx := context.Background()
	s := f.session()
	f.user(s)
	dev := f.agentFor(child.ID)
	var err error
	f.roleTurn(s, func() {
		err = f.mgr.Review(ctx, ident.AgentPrincipal(dev.ID, child.ID), "submit", childPR, "ready")
	})
	return err
}

func TestChildReviewSubmitRequiresPartOfParentIssue(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		parentIssue int
		body        string
		closing     []forge.IssueRef
		pulls       bool
		wantErr     []string
		wantStage   tickets.Stage
	}{
		"missing Part of": {
			parentIssue: 34,
			body:        "Updates the form",
			pulls:       true,
			wantErr:     []string{"o/app#34", "Part of #34"},
			wantStage:   tickets.StageDevWorking,
		},
		"negated closing reference": {
			parentIssue: 34,
			body:        "Part of #34 — do not close #34",
			closing:     []forge.IssueRef{{Project: "o/app", Number: 34}},
			pulls:       true,
			wantErr:     []string{"o/app#34", "closes parent epic", "Part of #34"},
			wantStage:   tickets.StageDevWorking,
		},
		"safe Part of hash": {
			parentIssue: 34,
			body:        "Part of #34",
			pulls:       true,
			wantStage:   tickets.StageInReview,
		},
		"safe Part of project hash": {
			parentIssue: 34,
			body:        "Part of o/app#34",
			pulls:       true,
			wantStage:   tickets.StageInReview,
		},
		"unshared parent": {
			parentIssue: 0,
			pulls:       false,
			wantStage:   tickets.StageInReview,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, roleCfg)
			f.projects = mapProjects{"app": "o/app"}
			rv := testReviews{rv: &state.Review{URL: childPR, Head: "h1", State: "open"}}
			if tc.pulls {
				rv.pulls = map[string]*forge.Review{
					childPR: {URL: childPR, Head: "h1", State: forge.StateOpen, Body: tc.body, ClosingIssuesReferences: tc.closing},
				}
			}
			f.reviews = rv
			f.restartWith(nil)
			child := f.childWorkflow(tc.parentIssue)
			err := f.submitChildPR(t, child)
			if len(tc.wantErr) > 0 {
				require.Error(t, err)
				for _, want := range tc.wantErr {
					assert.Contains(t, err.Error(), want)
				}
			} else {
				require.NoError(t, err)
			}
			wf, err := f.workflow(context.Background(), child.ID)
			require.NoError(t, err)
			assert.Equal(t, tc.wantStage, wf.Stage)
		})
	}
}

func TestChildReviewSubmitFailsWhenPRBodyCantBeRead(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	f.projects = mapProjects{"app": "o/app"}
	f.reviews = testReviews{rv: &state.Review{URL: childPR, Head: "h1", State: "open"}}
	f.restartWith(nil)
	child := f.childWorkflow(34)
	err := f.submitChildPR(t, child)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "o/app#34")
	assert.Contains(t, err.Error(), "Part of #34")
	wf, err := f.workflow(context.Background(), child.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StageDevWorking, wf.Stage)
}
