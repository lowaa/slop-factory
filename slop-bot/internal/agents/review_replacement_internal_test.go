package agents

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// abandonTickets serves one workflow row and fails changes on request.
type abandonTickets struct {
	tickets.TicketingSystem
	wf        *tickets.Workflow
	current   *tickets.Workflow
	changeErr error
}

func (s *abandonTickets) GetWorkflow(context.Context, ident.TicketID) (*tickets.Workflow, error) {
	if s.current != nil {
		return s.current, nil
	}
	return s.wf, nil
}

func (s *abandonTickets) ChangeWorkflow(context.Context, ident.Principal, ident.TicketID, *tickets.WorkflowChange) (*tickets.WorkflowResult, error) {
	if s.changeErr != nil {
		return nil, s.changeErr
	}
	return &tickets.WorkflowResult{Workflow: s.wf}, nil
}

func exhaustedReviewWorkflow() *tickets.Workflow {
	return &tickets.Workflow{
		Ticket: "9", Stage: tickets.StageReviewing,
		Ctx: tickets.WorkflowCtx{
			Kind: tickets.WorkflowTask, Reviewer: "rev", ReviewAttempts: tickets.ReviewAttemptLimit,
			PRs: []tickets.PullRequest{{ID: "pr1", Head: "h1"}},
		},
	}
}

func TestAbandonExhaustedReviewErrorBranches(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tk := &tickets.Ticket{ID: "9", Status: tickets.StatusInProgress}

	// A refusal reads the row back, and changes nothing else.
	cur := exhaustedReviewWorkflow()
	cur.Ctx.ReviewAbandoned = true
	ts := &abandonTickets{wf: exhaustedReviewWorkflow(), current: cur, changeErr: fmt.Errorf("%w: already abandoned", tickets.ErrWorkflowRefused)}
	m := promptManager(t, true, "/bin/slop-bot", ts, nil)
	assert.False(t, m.abandonExhaustedReview(ctx, nil, tk))

	// Any other change error is logged, not fatal.
	ts = &abandonTickets{wf: exhaustedReviewWorkflow(), changeErr: errors.New("boom")}
	m = promptManager(t, true, "/bin/slop-bot", ts, nil)
	assert.False(t, m.abandonExhaustedReview(ctx, nil, tk))

	// A row that is not exhausted is left alone.
	ts = &abandonTickets{wf: exhaustedReviewWorkflow()}
	ts.wf.Ctx.ReviewAttempts = 1
	m = promptManager(t, true, "/bin/slop-bot", ts, nil)
	assert.False(t, m.abandonExhaustedReview(ctx, nil, tk))

	// The user note names PRs with and without a recorded head, and says so
	// when none are recorded.
	msg := reviewAbandonedMessage(tk, &tickets.Workflow{
		Stage: tickets.StageReviewing,
		Ctx:   tickets.WorkflowCtx{PRs: []tickets.PullRequest{{ID: "pr1"}, {ID: "pr2", Head: "h2"}, {Head: "orphan"}}},
	})
	assert.Contains(t, msg, "pr1, pr2@h2")
	assert.Contains(t, reviewAbandonedMessage(tk, &tickets.Workflow{Stage: tickets.StageReviewing}), "no PR recorded")
}

func TestReopenAbandonedReviewBranches(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	m := bareManager(t, 1)
	_ = m.reopenAbandonedReview(ctx, ident.UserPrincipal(), "9")

	abandoned := exhaustedReviewWorkflow()
	abandoned.Ctx.ReviewAbandoned = true
	ts := &promptTickets{wf: abandoned, changeErr: errors.New("boom")}
	m = promptManager(t, true, "/bin/slop-bot", ts, nil)
	_ = m.reopenAbandonedReview(ctx, ident.AgentPrincipal("a", "9"), "9")
	_ = m.reopenAbandonedReview(ctx, ident.UserPrincipal(), "9")
	require.Len(t, ts.changes, 1, "the agent's comment opened no round")

	// A comment whose owner lookup fails is logged and kept in the ticket.
	down := &promptTickets{getErr: errors.New("ticketing is down")}
	m = promptManager(t, true, "/bin/slop-bot", down, nil)
	assert.NotPanics(t, func() { m.NoticeComment(ctx, ident.UserPrincipal(), "9", "hello") })
}

type misconfigureTickets struct {
	tickets.TicketingSystem
	updateErrs []error
	updates    int
	releaseErr error
}

func (s *misconfigureTickets) Update(_ context.Context, _ ident.Principal, id ident.TicketID, ch *tickets.TicketChange) (*tickets.Ticket, error) {
	i := s.updates
	s.updates++
	if i < len(s.updateErrs) && s.updateErrs[i] != nil {
		return nil, s.updateErrs[i]
	}
	status := tickets.StatusOpen
	if ch.Status != nil {
		status = *ch.Status
	}
	return &tickets.Ticket{ID: id, Status: status}, nil
}

func (s *misconfigureTickets) Release(_ context.Context, _ ident.Principal, id ident.TicketID, _ ident.MachineID) (*tickets.Ticket, error) {
	if s.releaseErr != nil {
		return nil, s.releaseErr
	}
	return &tickets.Ticket{ID: id, Status: tickets.StatusMisconfigured}, nil
}

func misconfigureManager(t *testing.T, ts tickets.TicketingSystem) *Manager {
	t.Helper()
	clk := clock.NewFake(time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC))
	st := openState(t, clk)
	m := bareManager(t, 1)
	m.opts.State, m.opts.Clock, m.opts.Tickets, m.opts.Logger = st, clk, ts, slog.New(slog.DiscardHandler)
	m.wire()
	return m
}

func TestMisconfigureParkingErrorBranches(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	cause := errors.New("no such binary")
	inProgress := &tickets.Ticket{ID: "9", Status: tickets.StatusInProgress}

	// Losing the step back to open stops the park, as does the ticket moving.
	ts := &misconfigureTickets{updateErrs: []error{tickets.ErrStatusChanged}}
	m := misconfigureManager(t, ts)
	err := m.misconfigure(ctx, inProgress, cause)
	require.ErrorIs(t, err, errMisconfigured)
	assert.Equal(t, 1, ts.updates)

	// A non-refusal error logs and leaves the ticket unparked.
	ts = &misconfigureTickets{updateErrs: []error{nil, errors.New("invalid")}}
	m = misconfigureManager(t, ts)
	err = m.misconfigure(ctx, inProgress, cause)
	require.ErrorIs(t, err, errMisconfigured)
	assert.Equal(t, 2, ts.updates)

	// An unreachable ticket server is retried once it is back, not parked.
	ts = &misconfigureTickets{updateErrs: []error{nil, tickets.ErrUnreachable}}
	m = misconfigureManager(t, ts)
	err = m.misconfigure(ctx, inProgress, cause)
	require.ErrorIs(t, err, errMisconfigured)
	assert.Equal(t, 2, ts.updates)

	// Releasing the claim after parking is best effort; the ticket is parked.
	ts = &misconfigureTickets{releaseErr: errors.New("unreachable")}
	m = misconfigureManager(t, ts)
	err = m.misconfigure(ctx, &tickets.Ticket{ID: "9", Status: tickets.StatusPreparing}, cause)
	require.ErrorIs(t, err, errMisconfigured)
	require.Equal(t, 1, ts.updates)
}
