package agents

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func workflowEffectManager(t *testing.T, withAgent bool) (*Manager, *state.State) {
	t.Helper()
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC))
	st := openState(t, clk)
	if withAgent {
		_, err := st.Agents.Create(ctx, &state.NewAgent{
			ID: "a1", Ticket: "1", Harness: "claude-code", Driver: "test", Pool: state.PoolNormal,
			State: state.StateWorking, Reason: "test", TokenHash: control.HashToken("token"),
		})
		require.NoError(t, err)
	}
	m := bareManager(t, 1)
	m.opts.State, m.opts.Clock, m.opts.Logger = st, clk, slog.New(slog.DiscardHandler)
	m.opts.Credentials = control.AgentTokens{}
	m.wire()
	m.kick = make(chan struct{}, 1)
	return m, st
}

func TestDeliverWorkflowMessageHandlesNoOwnerNoAgentAndNotices(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	m, _ := workflowEffectManager(t, false)
	assert.NoError(t, m.DeliverWorkflowMessage(ctx, nil, tickets.WorkflowMessage{}))
	assert.NoError(t, m.DeliverWorkflowMessage(ctx, &tickets.Workflow{
		Ticket: "1", Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask},
	}, tickets.WorkflowMessage{Kind: "outbox", Body: "note"}))
	wf := &tickets.Workflow{Ticket: "1", Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}}
	require.ErrorContains(t, m.DeliverWorkflowMessage(ctx, wf, tickets.WorkflowMessage{
		Stage: tickets.StageDevReady, Body: "dev",
	}), "no dev owner")
	wf.Ctx.Lead = "missing"
	assert.ErrorIs(t, m.DeliverWorkflowMessage(ctx, wf, tickets.WorkflowMessage{
		Stage: tickets.StageMerging, Event: tickets.WorkflowEventPRMerged, Body: "merged",
	}), state.ErrNotFound)
	wf.Ctx.Lead = "a1"
	assert.ErrorIs(t, m.DeliverWorkflowMessage(ctx, wf, tickets.WorkflowMessage{
		Stage: tickets.StageMerging, Event: tickets.WorkflowEventPRMerged, Body: "merged",
	}), state.ErrNotFound)

	m2, st := workflowEffectManager(t, true)
	assert.NoError(t, m2.DeliverWorkflowMessage(ctx, wf, tickets.WorkflowMessage{
		Stage: tickets.StageMerging, Event: tickets.WorkflowEventPRMerged, Body: "merged",
	}))
	pending, err := st.Messages.Pending(ctx, state.AgentParty("a1"))
	require.NoError(t, err)
	require.Len(t, pending, 1)
	assert.Equal(t, "merged", pending[0].Body)
	assert.NoError(t, m2.DeliverWorkflowMessage(ctx, wf, tickets.WorkflowMessage{
		Stage: tickets.StageMerging, Event: tickets.WorkflowEventPRMerged, Body: "merged",
	}), "the same notice is only enqueued once")

	wfEpic := &tickets.Workflow{Ticket: "2", Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic, Lead: "missing"}}
	assert.ErrorIs(t, m2.DeliverWorkflowMessage(ctx, wfEpic, tickets.WorkflowMessage{
		Stage: tickets.StageChangesRequested, Body: "changes",
	}), state.ErrNotFound)
	assert.NoError(t, m2.WorkflowEffect(ctx, "2", nil, wf, tickets.EffectStopLiveAgents, nil))
}

func TestAddWorkflowPRsKeepsMergedAndClosedRows(t *testing.T) {
	t.Parallel()
	open := map[string]string{"new": "h0"}
	wf := &tickets.Workflow{Ctx: tickets.WorkflowCtx{PRs: []tickets.PullRequest{
		{ID: "new", Head: "h1"},
		{ID: "merged", Head: "h2", Merged: true},
		{ID: "closed", Head: "h3", Closed: true},
		{ID: "another slop-bot's", Head: "h4"},
	}}}
	addWorkflowPRs(open, wf, map[string]bool{"another slop-bot's": true})
	assert.Equal(t, map[string]string{"new": "h0", "merged": "h2", "closed": "h3"}, open, "not an unproven link the row names")
}
