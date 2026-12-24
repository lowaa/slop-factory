package local_test

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/local"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/sqlitex/sqlitextest"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func TestDeletingATicketCascadesItsWorkflowAndMessages(t *testing.T) {
	t.Parallel()
	b := newBackend(t, &tickets.Config{})
	s := b.open(t)
	user := ident.UserPrincipal()
	tk, err := s.Create(t.Context(), user, &tickets.NewTicket{Title: "workflow", Status: tickets.StatusOpen})
	require.NoError(t, err)
	_, err = s.EnsureWorkflow(t.Context(), user, &tickets.Workflow{
		Ticket: tk.ID, Stage: tickets.StageLeadIntake,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic, Lead: "lead"},
	})
	require.NoError(t, err)
	lead := ident.AgentPrincipal("lead", tk.ID)
	_, err = s.ChangeWorkflow(t.Context(), lead, tk.ID, &tickets.WorkflowChange{
		Event: tickets.WorkflowStartWork{WorkflowEventBase: tickets.WorkflowEventBase{
			Who: tickets.Actor{Kind: tickets.ActorAgent, Agent: "lead"},
		}},
		Message: &tickets.NewWorkflowMessage{Kind: "handover", Body: "go"},
	})
	require.NoError(t, err)
	require.NoError(t, s.Delete(t.Context(), user, tk.ID, nil))
	_, err = s.GetWorkflow(t.Context(), tk.ID)
	require.ErrorIs(t, err, tickets.ErrNotFound)
	var rows int
	require.NoError(t, s.DB().Reader().NewRaw("SELECT count(*) FROM workflows").Scan(t.Context(), &rows))
	require.Zero(t, rows)
	require.NoError(t, s.DB().Reader().NewRaw("SELECT count(*) FROM workflow_messages").Scan(t.Context(), &rows))
	require.Zero(t, rows)
}

func TestWorkflowErrors(t *testing.T) {
	t.Parallel()
	b := newBackend(t, &tickets.Config{})
	s := b.open(t)
	user := ident.UserPrincipal()
	tk, err := s.Create(t.Context(), user, &tickets.NewTicket{Title: "errors", Status: tickets.StatusOpen})
	require.NoError(t, err)
	change := &tickets.WorkflowChange{Event: tickets.WorkflowStartWork{
		WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorAgent, Agent: "lead"}},
	}}

	_, err = s.GetWorkflow(t.Context(), "not-an-id")
	require.Error(t, err)
	_, err = s.ChangeWorkflow(t.Context(), user, "not-an-id", change)
	require.Error(t, err)
	_, err = s.RecordWorkflowProgress(t.Context(), user, "not-an-id", "m1", &tickets.WorkflowProgress{})
	require.Error(t, err)
	_, err = s.EnsureWorkflow(t.Context(), user, &tickets.Workflow{
		Ticket: tk.ID, Stage: tickets.StageLeadIntake,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic, Lead: "lead"},
	})
	require.NoError(t, err)

	// A corrupt row is reported rather than silently trusted.
	require.NoError(t, sqlitextest.Exec(t, s.DB(), `UPDATE workflows SET ctx = '{"Kind":123}' WHERE ticket_id = 1`))
	_, err = s.GetWorkflow(t.Context(), tk.ID)
	require.ErrorContains(t, err, "decoding workflow context")
	require.NoError(t, sqlitextest.Exec(t, s.DB(), `UPDATE workflows SET ctx = '{"Kind":"epic"}' WHERE ticket_id = 1`))
	require.NoError(t, sqlitextest.Exec(t, s.DB(),
		`INSERT INTO workflow_messages (ticket_id, kind, body, stage, event, created_at) VALUES (1, 'handover', 'x', 'lead_intake', 'bogus', 0)`))
	_, err = s.GetWorkflow(t.Context(), tk.ID)
	require.ErrorContains(t, err, "unknown event")
}

func TestWorkflowRequestReplayRefusesCorruptEffects(t *testing.T) {
	t.Parallel()
	b := newBackend(t, &tickets.Config{})
	s := b.open(t)
	user := ident.UserPrincipal()
	tk, err := s.Create(t.Context(), user, &tickets.NewTicket{Title: "replay", Status: tickets.StatusOpen})
	require.NoError(t, err)
	_, err = s.Update(t.Context(), user, tk.ID, &tickets.TicketChange{Status: ptr(tickets.StatusInProgress)})
	require.NoError(t, err)
	_, err = s.Claim(t.Context(), user, tk.ID, &tickets.Machine{ID: "m1"})
	require.NoError(t, err)
	_, err = s.EnsureWorkflow(t.Context(), user, &tickets.Workflow{
		Ticket: tk.ID, Stage: tickets.StageLeadIntake,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic, Lead: "lead"},
	})
	require.NoError(t, err)
	lead := ident.AgentPrincipal("lead", tk.ID)
	change := &tickets.WorkflowChange{Event: tickets.WorkflowStartWork{
		WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorAgent, Agent: "lead"}},
	}}
	m := s.ForMachine("m1", &local.Request{ID: "wf", Digest: "d"})
	_, err = m.ChangeWorkflow(t.Context(), lead, tk.ID, change)
	require.NoError(t, err)
	// A repeated request id answers from the stored result; a corrupt stored
	// effects blob is reported instead of silently answered.
	_, err = m.ChangeWorkflow(t.Context(), lead, tk.ID, change)
	require.NoError(t, err)
	require.NoError(t, sqlitextest.Exec(t, s.DB(), `UPDATE machine_writes SET effects = '{' WHERE request_id = 'wf'`))
	_, err = m.ChangeWorkflow(t.Context(), lead, tk.ID, change)
	require.ErrorContains(t, err, "decoding workflow effects")
}

func TestEnsureWorkflowReplayTimestampsAndEvent(t *testing.T) {
	t.Parallel()
	b := newBackend(t, &tickets.Config{})
	s := b.open(t)
	user := ident.UserPrincipal()
	created := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	tk, err := s.Create(t.Context(), user, &tickets.NewTicket{Title: "timestamps", Status: tickets.StatusOpen})
	require.NoError(t, err)
	w, err := s.EnsureWorkflow(t.Context(), user, &tickets.Workflow{
		Ticket: tk.ID, Stage: tickets.StageLeadIntake,
		Ctx:       tickets.WorkflowCtx{Kind: tickets.WorkflowEpic, Lead: "lead"},
		CreatedAt: created, UpdatedAt: created.Add(time.Minute),
	})
	require.NoError(t, err)
	require.Equal(t, created, w.CreatedAt)
	require.Equal(t, created.Add(time.Minute), w.UpdatedAt)

	other, err := s.Create(t.Context(), user, &tickets.NewTicket{Title: "ensure replay", Status: tickets.StatusOpen})
	require.NoError(t, err)
	_, err = s.Claim(t.Context(), user, tk.ID, &tickets.Machine{ID: "m1"})
	require.NoError(t, err)
	m := s.ForMachine("m1", &local.Request{ID: "ensure-once"})
	for range 2 {
		_, err = m.EnsureWorkflow(t.Context(), user, &tickets.Workflow{
			Ticket: other.ID, Stage: tickets.StageDevReady,
			Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Dev: "dev"},
		})
		require.NoError(t, err)
	}
	var events int
	require.NoError(t, s.DB().Reader().NewRaw("SELECT count(*) FROM events WHERE ticket_id = ? AND kind = ?",
		other.ID, string(tickets.EventWorkflow)).Scan(t.Context(), &events))
	require.Equal(t, 1, events)
}

func TestWorkflowContextJSONUsesLowerSnakeKeys(t *testing.T) {
	t.Parallel()
	b := newBackend(t, &tickets.Config{})
	s := b.open(t)
	user := ident.UserPrincipal()
	tk, err := s.Create(t.Context(), user, &tickets.NewTicket{Title: "json tags", Status: tickets.StatusOpen})
	require.NoError(t, err)
	_, err = s.ImportWorkflow(t.Context(), user, &tickets.Workflow{
		Ticket: tk.ID, Stage: tickets.StageReviewing,
		Ctx: tickets.WorkflowCtx{
			Kind: tickets.WorkflowTask, Lead: "lead", Dev: "dev", Reviewer: "rev",
			Workers: []ident.AgentID{"dev"}, PRs: []tickets.PullRequest{{ID: "pr1", Head: "h1"}},
			Approved: map[string]string{"pr1": "h1"}, NoPRReason: "why",
		},
	})
	require.NoError(t, err)
	var raw string
	require.NoError(t, s.DB().Reader().NewRaw("SELECT ctx FROM workflows WHERE ticket_id = ?", tk.ID).Scan(t.Context(), &raw))
	for _, key := range []string{`"kind"`, `"lead"`, `"dev"`, `"reviewer"`, `"workers"`, `"prs"`, `"approved"`, `"no_pr_reason"`} {
		require.Contains(t, raw, key)
	}
	for _, key := range []string{`"Kind"`, `"Lead"`, `"Dev"`, `"Workers"`, `"PRs"`, `"Approved"`} {
		require.NotContains(t, raw, key)
	}
	require.True(t, strings.HasPrefix(raw, "{"))
}

func TestChangeWorkflowReplaysAfterLeadReplaced(t *testing.T) {
	t.Parallel()
	b := newBackend(t, &tickets.Config{})
	s := b.open(t)
	user := ident.UserPrincipal()
	parent, err := s.Create(t.Context(), user, &tickets.NewTicket{Title: "parent", Status: tickets.StatusOpen})
	require.NoError(t, err)
	child, err := s.Create(t.Context(), user, &tickets.NewTicket{Title: "child", Status: tickets.StatusOpen})
	require.NoError(t, err)
	inProgress := tickets.StatusInProgress
	_, err = s.Update(t.Context(), user, child.ID, &tickets.TicketChange{Status: &inProgress})
	require.NoError(t, err)
	_, err = s.Claim(t.Context(), user, parent.ID, &tickets.Machine{ID: "m1"})
	require.NoError(t, err)
	_, err = s.ImportWorkflow(t.Context(), user, &tickets.Workflow{
		Ticket: child.ID, Stage: tickets.StageApproved, Parent: parent.ID, Epic: parent.ID,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: "lead", Dev: "dev", Workers: []ident.AgentID{"dev"}},
	})
	require.NoError(t, err)
	lead := ident.AgentPrincipal("lead", parent.ID)
	change := &tickets.WorkflowChange{Event: tickets.WorkflowRequestChanges{
		WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorAgent, Agent: "lead"}},
		Reason:            "fix",
	}}
	m := s.ForMachine("m1", &local.Request{ID: "r-lead", Digest: "d"})
	_, err = m.ChangeWorkflow(t.Context(), lead, child.ID, change)
	require.NoError(t, err)
	_, err = s.ChangeWorkflow(t.Context(), user, child.ID, &tickets.WorkflowChange{
		Event: tickets.WorkflowAppoint{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorSystem}},
			Role: tickets.RoleLead, Agent: "lead2"},
	})
	require.NoError(t, err)
	// The old lead repeating the same request gets the stored answer even
	// though the caller check would now refuse a fresh call.
	_, err = m.ChangeWorkflow(t.Context(), lead, child.ID, change)
	require.NoError(t, err)
}

func TestChangeWorkflowHonoursContextRequestID(t *testing.T) {
	t.Parallel()
	b := newBackend(t, &tickets.Config{})
	s := b.open(t)
	user := ident.UserPrincipal()
	tk, err := s.Create(t.Context(), user, &tickets.NewTicket{Title: "ctx replay", Status: tickets.StatusOpen})
	require.NoError(t, err)
	_, err = s.EnsureWorkflow(t.Context(), user, &tickets.Workflow{
		Ticket: tk.ID, Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: "lead"},
	})
	require.NoError(t, err)
	ctx := tickets.WithRequestID(t.Context(), "ctx-request-1")
	change := &tickets.WorkflowChange{
		Event: tickets.WorkflowMarkDone{WorkflowEventBase: tickets.WorkflowEventBase{
			Who: tickets.Actor{Kind: tickets.ActorUser},
		}},
		Message: &tickets.NewWorkflowMessage{Kind: "handover", Body: "closed"},
	}
	first, err := s.ChangeWorkflow(ctx, user, tk.ID, change)
	require.NoError(t, err)
	require.Equal(t, tickets.StageDone, first.Workflow.Stage)
	require.Len(t, first.Workflow.Messages, 1)
	again, err := s.ChangeWorkflow(ctx, user, tk.ID, change)
	require.NoError(t, err)
	require.Equal(t, tickets.StageDone, again.Workflow.Stage)
	require.Len(t, again.Workflow.Messages, 1, "replaying the request does not write again")
	_, err = s.ChangeWorkflow(ctx, user, tk.ID, &tickets.WorkflowChange{
		Event: tickets.WorkflowCancel{WorkflowEventBase: tickets.WorkflowEventBase{
			Who: tickets.Actor{Kind: tickets.ActorUser},
		}},
	})
	require.ErrorIs(t, err, tickets.ErrRequestReused)
}

func TestListWorkflowsReturnsUnfinishedRows(t *testing.T) {
	t.Parallel()
	b := newBackend(t, &tickets.Config{})
	s := b.open(t)
	user := ident.UserPrincipal()
	open, err := s.Create(t.Context(), user, &tickets.NewTicket{Title: "open", Status: tickets.StatusOpen})
	require.NoError(t, err)
	done, err := s.Create(t.Context(), user, &tickets.NewTicket{Title: "done", Status: tickets.StatusOpen})
	require.NoError(t, err)
	_, err = s.ImportWorkflow(t.Context(), user, &tickets.Workflow{
		Ticket: open.ID, Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask},
	})
	require.NoError(t, err)
	_, err = s.ImportWorkflow(t.Context(), user, &tickets.Workflow{
		Ticket: done.ID, Stage: tickets.StageDone, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask},
	})
	require.NoError(t, err)
	cancelled, err := s.Create(t.Context(), user, &tickets.NewTicket{Title: "cancelled", Status: tickets.StatusOpen})
	require.NoError(t, err)
	_, err = s.ImportWorkflow(t.Context(), user, &tickets.Workflow{
		Ticket: cancelled.ID, Stage: tickets.StageCancelled, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask},
	})
	require.NoError(t, err)
	rows, err := s.ListWorkflows(t.Context(), false)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, open.ID, rows[0].Ticket)
	assert.Equal(t, tickets.StageDevReady, rows[0].Stage)
	all, err := s.ListWorkflows(t.Context(), true)
	require.NoError(t, err)
	require.Len(t, all, 3, "the list view needs finished rows too")
	// A corrupt row fails the listing, as does a missing table.
	raw, err := sqlitex.Open(t.Context(), &sqlitex.Options{Path: b.path, Migrations: local.Migrations(), Logger: slog.New(slog.DiscardHandler)})
	require.NoError(t, err)
	require.NoError(t, raw.Write(t.Context(), func(ctx context.Context, tx *sqlitex.Tx) error {
		_, err := tx.NewRaw(`UPDATE workflows SET ctx = '[]'`).Exec(ctx)
		return err
	}))
	_, err = s.ListWorkflows(t.Context(), false)
	require.Error(t, err)
	require.NoError(t, raw.Write(t.Context(), func(ctx context.Context, tx *sqlitex.Tx) error {
		_, err := tx.NewRaw(`DROP TABLE workflows`).Exec(ctx)
		return err
	}))
	require.NoError(t, raw.Close())
	_, err = s.ListWorkflows(t.Context(), false)
	require.Error(t, err)
}

func TestRecordWorkflowProgressAcceptsParentHostDelivery(t *testing.T) {
	t.Parallel()
	b := newBackend(t, &tickets.Config{})
	s := b.open(t)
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
	_, err = s.RecordWorkflowProgress(ctx, user, child.ID, "task-host", nil)
	require.ErrorIs(t, err, tickets.ErrInvalid)

	noRow, err := s.Create(ctx, user, &tickets.NewTicket{Title: "no row", Status: tickets.StatusOpen})
	require.NoError(t, err)
	_, err = s.Claim(ctx, user, noRow.ID, &tickets.Machine{ID: "task-host"})
	require.NoError(t, err)
	_, err = s.RecordWorkflowProgress(ctx, user, noRow.ID, "epic-host", &tickets.WorkflowProgress{DeliveredMessageID: 1})
	require.ErrorIs(t, err, tickets.ErrClaimed)
}
