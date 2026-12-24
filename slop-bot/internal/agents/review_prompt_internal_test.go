package agents

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/teamflow"
	ticketapi "github.com/lowaa/slop-factory/ticketing/api"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

type promptTickets struct {
	tickets.TicketingSystem
	wf        *tickets.Workflow
	getErr    error
	changeErr error
	changes   []*tickets.WorkflowChange
}

func (s *promptTickets) GetWorkflow(context.Context, ident.TicketID) (*tickets.Workflow, error) {
	return s.wf, s.getErr
}

func (s *promptTickets) ChangeWorkflow(_ context.Context, _ ident.Principal, _ ident.TicketID, ch *tickets.WorkflowChange) (*tickets.WorkflowResult, error) {
	s.changes = append(s.changes, ch)
	if s.changeErr != nil {
		return nil, s.changeErr
	}
	return &tickets.WorkflowResult{Workflow: s.wf}, nil
}

func promptManager(t *testing.T, enabled bool, cli string, ts tickets.TicketingSystem, st *state.State) *Manager {
	t.Helper()
	m := bareManager(t, 1)
	m.opts.Config = &config.Config{Workflow: config.Workflow{Enabled: enabled}}
	m.opts.CLI, m.opts.State = cli, st
	m.opts.Logger = slog.New(slog.DiscardHandler)
	m.flow = teamflow.New(teamflow.Options{Tickets: ts})
	return m
}

func reviewingWorkflow(agent ident.AgentID) *tickets.Workflow {
	return &tickets.Workflow{
		Ticket: "9", Stage: tickets.StageReviewing,
		Ctx: tickets.WorkflowCtx{
			Kind: tickets.WorkflowTask, Reviewer: agent, ReviewPromptAgent: agent, ReviewPrompts: 1,
			PRs: []tickets.PullRequest{{ID: "pr1", Head: "h1"}},
		},
	}
}

func TestReviewPromptFactBranches(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	agent := ident.AgentID("rev")

	// Workflow default off and an older server without workflow support
	// returns no prompt.
	ts := &promptTickets{getErr: ticketapi.ErrUnsupported}
	m := promptManager(t, false, "/bin/slop-bot", ts, nil)
	text, count, err := m.reviewPrompt(ctx, agent, "9")
	require.NoError(t, err)
	assert.Empty(t, text)
	assert.Zero(t, count)

	// An explicit workflow ticket uses the chart even with the default off.
	ts = &promptTickets{wf: reviewingWorkflow(agent)}
	m = promptManager(t, false, "/bin/slop-bot", ts, nil)
	text, count, err = m.reviewPrompt(ctx, agent, "9")
	require.NoError(t, err)
	assert.Equal(t, 1, count)
	assert.Contains(t, text, "slop-bot review approve --note")

	// Workflow on but not this agent's open review returns no prompt.
	m = promptManager(t, true, "/bin/slop-bot", &promptTickets{wf: reviewingWorkflow("other")}, nil)
	text, count, err = m.reviewPrompt(ctx, agent, "9")
	require.NoError(t, err)
	assert.Empty(t, text)
	assert.Zero(t, count)

	// A missing basis still names the workflow's current head, and an empty
	// CLI falls back to slop-bot.
	ts = &promptTickets{wf: reviewingWorkflow(agent)}
	m = promptManager(t, true, "", ts, nil)
	text, count, err = m.reviewPrompt(ctx, agent, "9")
	require.NoError(t, err)
	assert.Equal(t, 1, count)
	assert.Contains(t, text, "slop-bot review approve --note")
	assert.Contains(t, text, "pr1 at h1")

	// No recorded PR head is also stated plainly.
	assert.Contains(t, reviewPromptMessage("slop-bot", "9", &tickets.Workflow{Stage: tickets.StageReviewing}, nil),
		"no PR head is recorded")

	// A state error reading the review basis is returned.
	st := openState(t, clock.NewFake(m.opts.Clock.Now()))
	require.NoError(t, st.Close())
	m = promptManager(t, true, "/bin/slop-bot", ts, st)
	_, _, err = m.reviewPrompt(ctx, agent, "9")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "reading review basis")
}

func TestRecordReviewPromptBranches(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	agent := ident.AgentID("rev")

	m := bareManager(t, 1)
	ok, err := m.recordReviewPrompt(ctx, agent, "9", 2)
	require.NoError(t, err)
	assert.False(t, ok)

	// Non-refusal errors are surfaced.
	ts := &promptTickets{changeErr: errors.New("boom")}
	m = promptManager(t, true, "/bin/slop-bot", ts, nil)
	ok, err = m.recordReviewPrompt(ctx, agent, "9", 2)
	require.Error(t, err)
	assert.False(t, ok)
	require.Len(t, ts.changes, 1)
	ev, isPrompt := ts.changes[0].Event.(tickets.WorkflowReviewPrompt)
	require.True(t, isPrompt)
	assert.Equal(t, tickets.WorkflowEventReviewPrompt, ev.Kind())

	// Refused because the review moved on: a read error is surfaced, a
	// different stage/reviewer or advanced count sends nothing, and a
	// same-count refusal is an applied retry.
	refusal := &tickets.WorkflowRefusal{Stage: tickets.StageReviewing, Event: tickets.WorkflowEventReviewPrompt, Reason: "already recorded"}
	ts = &promptTickets{wf: reviewingWorkflow(agent), changeErr: refusal, getErr: errors.New("read")}
	m = promptManager(t, true, "/bin/slop-bot", ts, nil)
	ok, err = m.recordReviewPrompt(ctx, agent, "9", 2)
	require.Error(t, err)
	assert.False(t, ok)

	ts.getErr = nil
	ts.wf.Stage = tickets.StageApproved
	ok, err = m.recordReviewPrompt(ctx, agent, "9", 2)
	require.NoError(t, err)
	assert.False(t, ok)

	ts.wf = reviewingWorkflow(agent)
	ts.wf.Ctx.ReviewPromptAgent, ts.wf.Ctx.ReviewPrompts = agent, 2
	ok, err = m.recordReviewPrompt(ctx, agent, "9", 2)
	require.NoError(t, err)
	assert.True(t, ok, "a retry of an applied prompt is accepted")

	ts.wf.Ctx.ReviewPromptAgent, ts.wf.Ctx.ReviewPrompts = agent, 3
	ok, err = m.recordReviewPrompt(ctx, agent, "9", 2)
	require.NoError(t, err)
	assert.False(t, ok, "a stale prompt does not send again")
}
