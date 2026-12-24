package memory_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/conformance"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/memory"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// backend is a fresh store, and the hook that holds a comment open.
type backend struct{ store *memory.Store }

func newBackend(_ *testing.T, cfg *tickets.Config) conformance.Backend {
	return &backend{store: memory.NewStore(cfg, time.Now)}
}

func (b *backend) Open(t *testing.T) tickets.TicketingSystem {
	sys := b.store.Open()
	t.Cleanup(func() { assert.NoError(t, sys.Stop(context.Background())) })
	return sys
}

func (b *backend) HoldComment(t *testing.T, sys tickets.TicketingSystem, ticket ident.TicketID, body string) func() error {
	commit, err := memory.HoldComment(sys.(*memory.System), ident.UserPrincipal(), ticket, body)
	require.NoError(t, err)
	return func() error { commit(); return nil }
}

func (b *backend) SerialisesWrites() bool { return false }

func TestConformance(t *testing.T) {
	t.Parallel()
	conformance.Run(t, newBackend)
	conformance.RunSharing(t, newBackend)
	conformance.RunReleases(t, newBackend)
	conformance.RunDependents(t, newBackend)
	conformance.RunStores(t, newBackend)
}

func TestConformanceTotalOrder(t *testing.T) {
	t.Parallel()
	conformance.RunTotalOrder(t, newBackend)
}

func TestStartRefusesACursorPastTheEnd(t *testing.T) {
	t.Parallel()
	sys := memory.NewStore(&tickets.Config{}, nil).Open()
	t.Cleanup(func() { assert.NoError(t, sys.Stop(context.Background())) })
	for _, c := range []tickets.Cursor{"1", "01", "-1"} {
		require.ErrorIs(t, sys.Start(t.Context(), c), tickets.ErrInvalidCursor, "cursor %q", c)
	}
}

func TestListRefusesANegativeLimit(t *testing.T) {
	t.Parallel()
	store := memory.NewStore(&tickets.Config{}, nil)
	_, err := store.List(t.Context(), &tickets.Query{Limit: -1})
	require.ErrorIs(t, err, tickets.ErrInvalid)
}

func TestListOfNoQueryIsEverything(t *testing.T) {
	t.Parallel()
	s := memory.NewStore(&tickets.Config{}, nil)
	_, err := s.Create(t.Context(), ident.UserPrincipal(), &tickets.NewTicket{Title: "x"})
	require.NoError(t, err)
	page, err := s.List(t.Context(), nil)
	require.NoError(t, err)
	assert.Len(t, page.Tickets, 1)
}

func TestListWorkflowsReturnsUnfinishedRows(t *testing.T) {
	t.Parallel()
	sys := memory.NewStore(&tickets.Config{}, time.Now).Open()
	t.Cleanup(func() { assert.NoError(t, sys.Stop(context.Background())) })
	open, err := sys.Create(t.Context(), ident.UserPrincipal(), &tickets.NewTicket{Title: "open"})
	require.NoError(t, err)
	done, err := sys.Create(t.Context(), ident.UserPrincipal(), &tickets.NewTicket{Title: "done"})
	require.NoError(t, err)
	_, err = sys.ImportWorkflow(t.Context(), ident.UserPrincipal(), &tickets.Workflow{
		Ticket: open.ID, Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask},
	})
	require.NoError(t, err)
	_, err = sys.ImportWorkflow(t.Context(), ident.UserPrincipal(), &tickets.Workflow{
		Ticket: done.ID, Stage: tickets.StageDone, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask},
	})
	require.NoError(t, err)
	cancelled, err := sys.Create(t.Context(), ident.UserPrincipal(), &tickets.NewTicket{Title: "cancelled"})
	require.NoError(t, err)
	_, err = sys.ImportWorkflow(t.Context(), ident.UserPrincipal(), &tickets.Workflow{
		Ticket: cancelled.ID, Stage: tickets.StageCancelled, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask},
	})
	require.NoError(t, err)
	second, err := sys.Create(t.Context(), ident.UserPrincipal(), &tickets.NewTicket{Title: "second"})
	require.NoError(t, err)
	_, err = sys.ImportWorkflow(t.Context(), ident.UserPrincipal(), &tickets.Workflow{
		Ticket: second.ID, Stage: tickets.StageReviewing, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask},
	})
	require.NoError(t, err)
	rows, err := sys.ListWorkflows(t.Context(), false)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, open.ID, rows[0].Ticket)
}

func TestRecordWorkflowProgressAcceptsParentHostDelivery(t *testing.T) {
	store := memory.NewStore(&tickets.Config{}, time.Now)
	s := store.Open()
	t.Cleanup(func() { assert.NoError(t, s.Stop(context.Background())) })
	ctx := t.Context()
	user := ident.UserPrincipal()
	epic, err := s.Create(ctx, user, &tickets.NewTicket{Title: "epic", Status: tickets.StatusOpen})
	require.NoError(t, err)
	child, err := s.Create(ctx, user, &tickets.NewTicket{Title: "child", Status: tickets.StatusOpen})
	require.NoError(t, err)
	orphan, err := s.Create(ctx, user, &tickets.NewTicket{Title: "orphan", Status: tickets.StatusOpen})
	require.NoError(t, err)
	_, err = s.ImportWorkflow(ctx, user, &tickets.Workflow{
		Ticket: epic.ID, Stage: tickets.StageLeadWorking,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic, Lead: "lead"},
	})
	require.NoError(t, err)
	_, err = s.ImportWorkflow(ctx, user, &tickets.Workflow{
		Ticket: child.ID, Stage: tickets.StageApproved, Parent: epic.ID, Epic: epic.ID,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: "lead"},
	})
	require.NoError(t, err)
	_, err = s.ImportWorkflow(ctx, user, &tickets.Workflow{
		Ticket: orphan.ID, Stage: tickets.StageDevReady,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask},
	})
	require.NoError(t, err)
	_, err = s.Claim(ctx, user, epic.ID, &tickets.Machine{ID: "epic-host"})
	require.NoError(t, err)
	_, err = s.Claim(ctx, user, child.ID, &tickets.Machine{ID: "task-host"})
	require.NoError(t, err)
	_, err = s.Claim(ctx, user, orphan.ID, &tickets.Machine{ID: "task-host"})
	require.NoError(t, err)

	wf, err := s.RecordWorkflowProgress(ctx, user, child.ID, "epic-host", &tickets.WorkflowProgress{DeliveredMessageID: 1})
	require.NoError(t, err)
	assert.EqualValues(t, 1, wf.DeliveredMessageID)
	_, err = s.RecordWorkflowProgress(ctx, user, child.ID, "epic-host", &tickets.WorkflowProgress{
		DeliveredMessageID: 2, AppliedEffects: []string{"effect"},
	})
	require.ErrorIs(t, err, tickets.ErrClaimed)
	_, err = s.RecordWorkflowProgress(ctx, user, orphan.ID, "epic-host", &tickets.WorkflowProgress{DeliveredMessageID: 1})
	require.ErrorIs(t, err, tickets.ErrClaimed)
	_, err = s.RecordWorkflowProgress(ctx, user, child.ID, "other-host", &tickets.WorkflowProgress{DeliveredMessageID: 2})
	require.ErrorIs(t, err, tickets.ErrClaimed)
}
