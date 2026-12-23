package workflowmigrate_test

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/state/statetest"
	"github.com/lowaa/slop-factory/slop-bot/internal/workflowmigrate"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/local"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

var t0 = time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)

type oldRow struct {
	ticket   ident.TicketID
	kind     string
	stage    string
	parent   ident.TicketID
	epic     ident.TicketID
	pr       string
	dev      ident.AgentID
	review   ident.AgentID
	resume   ident.AgentID
	sessions map[ident.AgentID]string
}

func seedState(t *testing.T, path string, rows []oldRow) {
	t.Helper()
	statetest.SeedState(t, path)
	st, err := state.Open(context.Background(), &state.Options{Path: path, Logger: slog.New(slog.DiscardHandler), Clock: clock.NewFake(t0)})
	require.NoError(t, err)
	for _, r := range rows {
		err := st.Workflow.Upsert(context.Background(), &state.Workflow{
			TicketID: r.ticket, Kind: r.kind, Stage: r.stage, Parent: r.parent, EpicID: r.epic,
			PR: r.pr, DevAgent: r.dev, ReviewAgent: r.review, ResumeAgent: r.resume,
			CreatedAt: t0, UpdatedAt: t0,
		})
		require.NoError(t, err)
		for agent, role := range r.sessions {
			require.NoError(t, st.WorkflowSessions.Add(context.Background(), agent, r.ticket, role))
		}
	}
	require.NoError(t, st.Close())
}

func seedTickets(t *testing.T, path string, n int) {
	t.Helper()
	if _, err := os.Stat(path); err != nil {
		statetest.SeedTickets(t, path)
	}
	s, err := local.Open(context.Background(), &local.Options{Path: path, Logger: slog.New(slog.DiscardHandler), Clock: clock.NewFake(t0)})
	require.NoError(t, err)
	for i := 0; i < n; i++ {
		_, err := s.Create(context.Background(), ident.UserPrincipal(), &tickets.NewTicket{Title: fmt.Sprintf("ticket %d", i+1), Status: tickets.StatusOpen})
		require.NoError(t, err)
	}
	require.NoError(t, s.Close())
}

func workflowRows() []oldRow {
	var out []oldRow
	epicStages := []tickets.Stage{
		tickets.StageLeadIntake, tickets.StageLeadWorking, tickets.StageInReview,
		tickets.StageChangesRequested, tickets.StageApproved, tickets.StageDone, tickets.StageCancelled,
	}
	for i, stage := range epicStages {
		id := ident.TicketID(fmt.Sprint(i + 1))
		sessions := map[ident.AgentID]string{}
		if stage != tickets.StageCancelled {
			sessions[ident.AgentID("epic-lead-"+string(id))] = "lead"
		}
		out = append(out, oldRow{ticket: id, kind: "epic", stage: string(stage), sessions: sessions})
	}
	taskStages := []tickets.Stage{
		tickets.StageDevReady, tickets.StageDevWorking, tickets.StageInReview, tickets.StageReviewing,
		tickets.StageChangesRequested, tickets.StageApproved, tickets.StageMerging, tickets.StageDone,
		tickets.StageCancelled,
	}
	for i, stage := range taskStages {
		id := ident.TicketID(fmt.Sprint(len(epicStages) + i + 1))
		r := oldRow{
			ticket: id, kind: "task", stage: string(stage),
			parent: ident.TicketID("1"), epic: ident.TicketID("1"),
		}
		started := stage != tickets.StageDevReady && stage != tickets.StageCancelled
		if started {
			r.dev = ident.AgentID("old-dev-" + string(id))
			r.resume = ident.AgentID("resume-" + string(id))
			r.review = ident.AgentID("review-" + string(id))
			r.sessions = map[ident.AgentID]string{
				ident.AgentID("dev-" + string(id)):      "dev",
				ident.AgentID("takeover-" + string(id)): "lead",
			}
		} else {
			r.sessions = map[ident.AgentID]string{}
		}
		switch stage {
		case tickets.StageApproved, tickets.StageMerging, tickets.StageDone:
			r.pr = "https://github.com/lowaa/slop-factory/pull/" + string(id)
		}
		out = append(out, r)
	}
	return out
}

func copyFile(t *testing.T, src, dst string) {
	t.Helper()
	in, err := os.Open(src) // #nosec G304 -- test fixture
	require.NoError(t, err)
	defer func() { _ = in.Close() }()
	out, err := os.Create(dst) // #nosec G304 -- test fixture
	require.NoError(t, err)
	_, err = io.Copy(out, in)
	require.NoError(t, err)
	require.NoError(t, out.Close())
}

func TestRunImportsEveryStageFromACopyAndRerunsSafely(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.db")
	ticketsPath := filepath.Join(dir, "tickets.db")
	rows := workflowRows()
	seedState(t, statePath, rows)
	seedTickets(t, ticketsPath, len(rows))

	// Run against copies of a database holding work in every stage.
	stateCopy := filepath.Join(dir, "state-copy.db")
	ticketsCopy := filepath.Join(dir, "tickets-copy.db")
	copyFile(t, statePath, stateCopy)
	copyFile(t, ticketsPath, ticketsCopy)
	ctx := context.Background()
	sys, err := local.Open(ctx, &local.Options{Path: ticketsCopy, Logger: slog.New(slog.DiscardHandler), Clock: clock.NewFake(t0)})
	require.NoError(t, err)
	defer func() { _ = sys.Close() }()
	report, err := workflowmigrate.Run(ctx, workflowmigrate.Options{StatePath: stateCopy, Tickets: sys})
	require.NoError(t, err)
	assert.Equal(t, workflowmigrate.Report{Total: len(rows), Imported: len(rows)}, report)
	for _, r := range rows {
		w, err := sys.GetWorkflow(ctx, r.ticket)
		require.NoError(t, err, "ticket %s (%s)", r.ticket, r.stage)
		assert.Equal(t, tickets.Stage(r.stage), w.Stage)
		assert.Equal(t, tickets.WorkflowKind(r.kind), w.Ctx.Kind)
		assert.Equal(t, r.parent, w.Parent)
		assert.Equal(t, r.epic, w.Epic)
		started := r.stage != string(tickets.StageDevReady) && r.stage != string(tickets.StageCancelled)
		if r.kind == "task" {
			assert.Equal(t, started, w.Ctx.EverStarted, "ticket %s stage %s", r.ticket, r.stage)
		}
		if r.stage == string(tickets.StageDevReady) || (r.kind == "epic" && r.stage == string(tickets.StageCancelled)) {
			assert.Empty(t, w.Ctx.Workers)
		}
		if r.kind == "task" && started {
			assert.Equal(t, ident.AgentID("dev-"+string(r.ticket)), w.Ctx.Dev)
			assert.Contains(t, w.Ctx.Workers, ident.AgentID("dev-"+string(r.ticket)))
			assert.Contains(t, w.Ctx.Workers, ident.AgentID("old-dev-"+string(r.ticket)))
			assert.Contains(t, w.Ctx.Workers, ident.AgentID("resume-"+string(r.ticket)))
			assert.Contains(t, w.Ctx.Workers, ident.AgentID("takeover-"+string(r.ticket)))
			assert.Equal(t, r.review, w.Ctx.Reviewer)
		}
		if r.kind == "task" && r.stage == string(tickets.StageDevReady) {
			assert.Equal(t, ident.AgentID("epic-lead-1"), w.Ctx.Lead)
		}
		switch tickets.Stage(r.stage) {
		case tickets.StageApproved, tickets.StageMerging, tickets.StageDone:
			if r.pr == "" {
				break
			}
			require.Len(t, w.Ctx.PRs, 1, "ticket %s", r.ticket)
			assert.Equal(t, r.pr, w.Ctx.PRs[0].ID)
			if r.kind == "task" {
				assert.NotNil(t, w.Ctx.Approved)
				assert.Contains(t, w.Ctx.Approved, r.pr)
			}
			if r.stage == string(tickets.StageMerging) || r.stage == string(tickets.StageDone) {
				assert.True(t, w.Ctx.PRs[0].Merged)
			}
		}
	}
	// Running it again imports nothing and changes nothing.
	second, err := workflowmigrate.Run(ctx, workflowmigrate.Options{StatePath: stateCopy, Tickets: sys})
	require.NoError(t, err)
	assert.Equal(t, workflowmigrate.Report{Total: len(rows), Existing: len(rows)}, second)
	for _, r := range rows {
		w, err := sys.GetWorkflow(ctx, r.ticket)
		require.NoError(t, err)
		assert.Equal(t, tickets.Stage(r.stage), w.Stage)
		assert.Empty(t, w.Messages)
	}
}

func TestRunResumesAfterAPartialImport(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.db")
	ticketsPath := filepath.Join(dir, "tickets.db")
	rows := workflowRows()
	seedState(t, statePath, rows)
	seedTickets(t, ticketsPath, len(rows))

	ctx := context.Background()
	sys, err := local.Open(ctx, &local.Options{Path: ticketsPath, Logger: slog.New(slog.DiscardHandler), Clock: clock.NewFake(t0)})
	require.NoError(t, err)
	defer func() { _ = sys.Close() }()
	// Pretend a crash imported the first two rows.
	for _, r := range rows[:2] {
		_, err := sys.EnsureWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{
			Ticket: r.ticket, Stage: tickets.Stage(r.stage),
			Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowKind(r.kind)},
		})
		require.NoError(t, err)
	}
	report, err := workflowmigrate.Run(ctx, workflowmigrate.Options{StatePath: statePath, Tickets: sys})
	require.NoError(t, err)
	assert.Equal(t, workflowmigrate.Report{Total: len(rows), Imported: len(rows) - 2, Existing: 2}, report)
}

func TestRunSkipsRowsWhoseTicketIsGone(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.db")
	ticketsPath := filepath.Join(dir, "tickets.db")
	rows := []oldRow{{ticket: "999", kind: "task", stage: string(tickets.StageDevWorking), sessions: map[ident.AgentID]string{}}}
	seedState(t, statePath, rows)
	seedTickets(t, ticketsPath, 1)
	ctx := context.Background()
	sys, err := local.Open(ctx, &local.Options{Path: ticketsPath, Logger: slog.New(slog.DiscardHandler), Clock: clock.NewFake(t0)})
	require.NoError(t, err)
	defer func() { _ = sys.Close() }()
	report, err := workflowmigrate.Run(ctx, workflowmigrate.Options{StatePath: statePath, Tickets: sys})
	require.NoError(t, err)
	assert.Equal(t, []ident.TicketID{"999"}, report.Missing)
	assert.Equal(t, 0, report.Imported)
}
