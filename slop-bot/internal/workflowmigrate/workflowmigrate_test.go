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
	status   tickets.Status
	sessions map[ident.AgentID]string
	reviews  []state.Review
}

func seedState(t *testing.T, path string, rows []oldRow) {
	t.Helper()
	statetest.SeedState(t, path)
	st, err := state.Open(context.Background(), &state.Options{Path: path, Logger: slog.New(slog.DiscardHandler), Clock: clock.NewFake(t0)})
	require.NoError(t, err)
	defer func() { _ = st.Close() }()
	for _, r := range rows {
		require.NoError(t, st.Workflow.Upsert(context.Background(), &state.Workflow{
			TicketID: r.ticket, Kind: r.kind, Stage: r.stage, Parent: r.parent, EpicID: r.epic,
			PR: r.pr, DevAgent: r.dev, ReviewAgent: r.review, ResumeAgent: r.resume,
			CreatedAt: t0, UpdatedAt: t0,
		}))
		for agent, role := range r.sessions {
			require.NoError(t, st.WorkflowSessions.Add(context.Background(), agent, r.ticket, role))
		}
		for i, rev := range r.reviews {
			rev.Ticket = r.ticket
			if rev.Repo == "" {
				rev.Repo = fmt.Sprintf("repo%d", i+1)
			}
			if rev.Number == 0 {
				rev.Number = 1
			}
			require.NoError(t, st.Reviews.Put(context.Background(), &rev))
		}
	}
}

func seedTickets(t *testing.T, path string, rows []oldRow) {
	t.Helper()
	if _, err := os.Stat(path); err != nil {
		statetest.SeedTickets(t, path)
	}
	s, err := local.Open(context.Background(), &local.Options{Path: path, Logger: slog.New(slog.DiscardHandler), Clock: clock.NewFake(t0)})
	require.NoError(t, err)
	ctx := context.Background()
	for i, r := range rows {
		status := r.status
		if status == "" {
			switch tickets.Stage(r.stage) {
			case tickets.StageDone:
				status = tickets.StatusDone
			case tickets.StageCancelled:
				status = tickets.StatusCancelled
			}
		}
		if status == "" {
			status = tickets.StatusOpen
		}
		tk, err := s.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: fmt.Sprintf("ticket %d", i+1), Status: tickets.StatusOpen})
		require.NoError(t, err)
		switch status {
		case tickets.StatusDone:
			inProgress := tickets.StatusInProgress
			_, err = s.Update(ctx, ident.UserPrincipal(), tk.ID, &tickets.TicketChange{Status: &inProgress})
			require.NoError(t, err)
			_, err = s.Update(ctx, ident.UserPrincipal(), tk.ID, &tickets.TicketChange{Status: &status})
			require.NoError(t, err)
		case tickets.StatusCancelled:
			_, err = s.Update(ctx, ident.UserPrincipal(), tk.ID, &tickets.TicketChange{Status: &status})
			require.NoError(t, err)
		}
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
		case tickets.StageInReview, tickets.StageReviewing, tickets.StageChangesRequested,
			tickets.StageApproved, tickets.StageMerging, tickets.StageDone:
			r.pr = "https://github.com/lowaa/slop-factory/pull/" + string(id)
		}
		out = append(out, r)
	}
	id := ident.TicketID(fmt.Sprint(len(epicStages) + len(taskStages) + 1))
	out = append(out, oldRow{
		ticket: id, kind: "task", stage: string(tickets.StageDone),
		parent: ident.TicketID("1"), epic: ident.TicketID("1"),
		dev: ident.AgentID("old-dev-" + string(id)), resume: ident.AgentID("resume-" + string(id)),
		review: ident.AgentID("review-" + string(id)),
		sessions: map[ident.AgentID]string{
			ident.AgentID("dev-" + string(id)):      "dev",
			ident.AgentID("takeover-" + string(id)): "lead",
		},
	})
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

func expectedStage(r oldRow) tickets.Stage {
	stage := tickets.Stage(r.stage)
	if r.kind == "task" && stage == tickets.StageApproved {
		return tickets.StageInReview
	}
	return stage
}

func TestRunImportsEveryStageFromACopyAndRerunsSafely(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.db")
	ticketsPath := filepath.Join(dir, "tickets.db")
	rows := workflowRows()
	seedState(t, statePath, rows)
	seedTickets(t, ticketsPath, rows)
	stateCopy := filepath.Join(dir, "state-copy.db")
	ticketsCopy := filepath.Join(dir, "tickets-copy.db")
	copyFile(t, statePath, stateCopy)
	copyFile(t, ticketsPath, ticketsCopy)
	before, err := os.ReadFile(stateCopy)
	require.NoError(t, err)

	ctx := context.Background()
	sys, err := local.Open(ctx, &local.Options{Path: ticketsCopy, Logger: slog.New(slog.DiscardHandler), Clock: clock.NewFake(t0)})
	require.NoError(t, err)
	defer func() { _ = sys.Close() }()
	report, err := workflowmigrate.Run(ctx, workflowmigrate.Options{StatePath: stateCopy, Tickets: sys})
	require.NoError(t, err)
	assert.Equal(t, len(rows), report.Total)
	assert.Equal(t, len(rows), report.Imported)
	assert.Equal(t, 0, report.Existing)
	assert.Empty(t, report.Missing)
	require.Len(t, report.Corrections, 1)
	assert.Equal(t, workflowmigrate.Correction{
		Ticket: "13", OldStage: tickets.StageApproved, NewStage: tickets.StageInReview,
		TicketStatus: tickets.StatusOpen, Reason: "approved task returns to in_review",
	}, report.Corrections[0])
	after, err := os.ReadFile(stateCopy)
	require.NoError(t, err)
	assert.Equal(t, before, after, "the source state.db is only read")

	for _, r := range rows {
		w, err := sys.GetWorkflow(ctx, r.ticket)
		require.NoError(t, err, "ticket %s (%s)", r.ticket, r.stage)
		assert.Equal(t, expectedStage(r), w.Stage, "ticket %s", r.ticket)
		assert.Equal(t, tickets.WorkflowKind(r.kind), w.Ctx.Kind)
		assert.Equal(t, r.parent, w.Parent)
		assert.Equal(t, r.epic, w.Epic)
		assert.Equal(t, t0, w.CreatedAt)
		assert.Equal(t, t0, w.UpdatedAt)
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
		assert.Nil(t, w.Ctx.Approved, "migration never invents an approved commit")
		if r.kind == "task" && r.pr != "" {
			require.Len(t, w.Ctx.PRs, 1)
			assert.Empty(t, w.Ctx.PRs[0].Head, "old state has no commit head")
		}
		switch tickets.Stage(r.stage) {
		case tickets.StageMerging, tickets.StageDone:
			if r.pr != "" {
				assert.True(t, w.Ctx.PRs[0].Merged, "ticket %s", r.ticket)
			}
			assert.False(t, w.Ctx.MergedWithoutReview)
		case tickets.StageCancelled:
			assert.False(t, w.Ctx.MergedWithoutReview)
		}
		if r.kind == "task" && r.pr == "" {
			assert.False(t, w.Ctx.NoPR, "a missing PR is unknown, not a no-PR ticket")
		}
	}

	again, err := workflowmigrate.Run(ctx, workflowmigrate.Options{StatePath: stateCopy, Tickets: sys})
	require.NoError(t, err)
	assert.Equal(t, len(rows), again.Total)
	assert.Equal(t, 0, again.Imported)
	assert.Equal(t, len(rows), again.Existing)
	assert.Empty(t, again.Corrections)
}

func TestRunResumesAfterAPartialImport(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.db")
	ticketsPath := filepath.Join(dir, "tickets.db")
	rows := workflowRows()
	seedState(t, statePath, rows)
	seedTickets(t, ticketsPath, rows)
	ctx := context.Background()
	sys, err := local.Open(ctx, &local.Options{Path: ticketsPath, Logger: slog.New(slog.DiscardHandler), Clock: clock.NewFake(t0)})
	require.NoError(t, err)
	defer func() { _ = sys.Close() }()
	for _, r := range rows[:2] {
		_, err := sys.ImportWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{
			Ticket: r.ticket, Stage: expectedStage(r), Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowKind(r.kind)},
		})
		require.NoError(t, err)
	}
	report, err := workflowmigrate.Run(ctx, workflowmigrate.Options{StatePath: statePath, Tickets: sys})
	require.NoError(t, err)
	assert.Equal(t, len(rows), report.Total)
	assert.Equal(t, len(rows)-2, report.Imported)
	assert.Equal(t, 2, report.Existing)
}

func TestRunSkipsRowsWhoseTicketIsGone(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.db")
	ticketsPath := filepath.Join(dir, "tickets.db")
	rows := []oldRow{{ticket: "999", kind: "task", stage: string(tickets.StageDevReady)}}
	seedState(t, statePath, rows)
	statetest.SeedTickets(t, ticketsPath)
	ctx := context.Background()
	sys, err := local.Open(ctx, &local.Options{Path: ticketsPath, Logger: slog.New(slog.DiscardHandler), Clock: clock.NewFake(t0)})
	require.NoError(t, err)
	defer func() { _ = sys.Close() }()
	report, err := workflowmigrate.Run(ctx, workflowmigrate.Options{StatePath: statePath, Tickets: sys})
	require.NoError(t, err)
	assert.Equal(t, 1, report.Total)
	assert.Equal(t, 0, report.Imported)
	assert.Equal(t, []ident.TicketID{"999"}, report.Missing)
}

func TestRunRefusesMissingStateFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	ticketsPath := filepath.Join(dir, "tickets.db")
	statetest.SeedTickets(t, ticketsPath)
	sys, err := local.Open(context.Background(), &local.Options{Path: ticketsPath, Logger: slog.New(slog.DiscardHandler), Clock: clock.NewFake(t0)})
	require.NoError(t, err)
	defer func() { _ = sys.Close() }()
	_, err = workflowmigrate.Run(context.Background(), workflowmigrate.Options{
		StatePath: filepath.Join(dir, "missing.db"), Tickets: sys,
	})
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestRunTicketStatusWinsAndReportsCorrections(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.db")
	ticketsPath := filepath.Join(dir, "tickets.db")
	rows := []oldRow{
		// Finished ticket whose workflow row still said it was working.
		{ticket: "1", kind: "task", stage: string(tickets.StageDevWorking), status: tickets.StatusDone,
			dev: "dev1", review: "rev1", pr: "https://github.com/lowaa/slop-factory/pull/1",
			sessions: map[ident.AgentID]string{"dev1": "dev"}},
		// Reopened ticket whose workflow row was left at done.
		{ticket: "2", kind: "task", stage: string(tickets.StageDone), status: tickets.StatusOpen,
			dev: "dev2", review: "rev2", pr: "https://github.com/lowaa/slop-factory/pull/2",
			sessions: map[ident.AgentID]string{"dev2": "dev"}},
		// Cancelled ticket whose workflow row was reviewing.
		{ticket: "3", kind: "task", stage: string(tickets.StageReviewing), status: tickets.StatusCancelled,
			dev: "dev3", review: "rev3", pr: "https://github.com/lowaa/slop-factory/pull/3",
			sessions: map[ident.AgentID]string{"dev3": "dev"}},
		// Old done row that was actually cancelled.
		{ticket: "4", kind: "task", stage: string(tickets.StageDone), status: tickets.StatusCancelled,
			sessions: map[ident.AgentID]string{"dev4": "dev"}},
	}
	seedState(t, statePath, rows)
	seedTickets(t, ticketsPath, rows)
	ctx := context.Background()
	sys, err := local.Open(ctx, &local.Options{Path: ticketsPath, Logger: slog.New(slog.DiscardHandler), Clock: clock.NewFake(t0)})
	require.NoError(t, err)
	defer func() { _ = sys.Close() }()
	report, err := workflowmigrate.Run(ctx, workflowmigrate.Options{StatePath: statePath, Tickets: sys})
	require.NoError(t, err)
	require.Len(t, report.Corrections, 4)
	got := map[ident.TicketID]workflowmigrate.Correction{}
	for _, c := range report.Corrections {
		got[c.Ticket] = c
	}
	assert.Equal(t, workflowmigrate.Correction{Ticket: "1", OldStage: tickets.StageDevWorking,
		NewStage: tickets.StageDone, TicketStatus: tickets.StatusDone, Reason: "ticket status done"}, got["1"])
	assert.Equal(t, workflowmigrate.Correction{Ticket: "2", OldStage: tickets.StageDone,
		NewStage: tickets.StageDevReady, TicketStatus: tickets.StatusOpen, Reason: "ticket reopened after workflow finished"}, got["2"])
	assert.Equal(t, workflowmigrate.Correction{Ticket: "3", OldStage: tickets.StageReviewing,
		NewStage: tickets.StageCancelled, TicketStatus: tickets.StatusCancelled, Reason: "ticket status cancelled"}, got["3"])
	assert.Equal(t, workflowmigrate.Correction{Ticket: "4", OldStage: tickets.StageDone,
		NewStage: tickets.StageCancelled, TicketStatus: tickets.StatusCancelled, Reason: "ticket status cancelled"}, got["4"])

	w, err := sys.GetWorkflow(ctx, "1")
	require.NoError(t, err)
	assert.Equal(t, tickets.StageDone, w.Stage)
	assert.False(t, w.Ctx.PRs[0].Merged, "nothing says this PR merged; done came from ticket status")
	assert.Nil(t, w.Ctx.Approved)

	w, err = sys.GetWorkflow(ctx, "2")
	require.NoError(t, err)
	assert.Equal(t, tickets.StageDevReady, w.Stage)
	assert.Empty(t, w.Ctx.Reviewer, "reopened round clears the reviewer")
	assert.Nil(t, w.Ctx.PRs, "reopened round clears the PRs")
	assert.True(t, w.Ctx.EverStarted, "history stays")
	assert.Contains(t, w.Ctx.Workers, ident.AgentID("dev2"))

	w, err = sys.GetWorkflow(ctx, "3")
	require.NoError(t, err)
	assert.Equal(t, tickets.StageCancelled, w.Stage)
	assert.False(t, w.Ctx.PRs[0].Merged)
	assert.Nil(t, w.Ctx.Approved)

	w, err = sys.GetWorkflow(ctx, "4")
	require.NoError(t, err)
	assert.Equal(t, tickets.StageCancelled, w.Stage)
	assert.False(t, w.Ctx.MergedWithoutReview)
}

func TestRunLooksInStoredReviewsForMissingPRAndLeavesUnknown(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.db")
	ticketsPath := filepath.Join(dir, "tickets.db")
	rows := []oldRow{
		// Missing PR URL recovered from the reviews table.
		{ticket: "1", kind: "task", stage: string(tickets.StageReviewing),
			dev: "dev1", review: "rev1", sessions: map[ident.AgentID]string{"dev1": "dev", "lead1": "lead"},
			reviews: []state.Review{{URL: "https://github.com/lowaa/slop-factory/pull/77", State: "open", Branch: "b"}}},
		// No PR and no reviews: unknown, not a no-PR ticket, so an agent cannot close it.
		{ticket: "2", kind: "task", stage: string(tickets.StageMerging),
			dev: "dev2", sessions: map[ident.AgentID]string{"dev2": "dev", "lead2": "lead"}},
		// Old approved row is rewound and its stored review keeps the PR URL/merge fact.
		{ticket: "3", kind: "task", stage: string(tickets.StageApproved),
			dev: "dev3", review: "rev3", sessions: map[ident.AgentID]string{"dev3": "dev", "lead3": "lead"},
			reviews: []state.Review{{URL: "https://github.com/lowaa/slop-factory/pull/88", State: "merged", Branch: "b"}}},
	}
	seedState(t, statePath, rows)
	seedTickets(t, ticketsPath, rows)
	ctx := context.Background()
	sys, err := local.Open(ctx, &local.Options{Path: ticketsPath, Logger: slog.New(slog.DiscardHandler), Clock: clock.NewFake(t0)})
	require.NoError(t, err)
	defer func() { _ = sys.Close() }()
	report, err := workflowmigrate.Run(ctx, workflowmigrate.Options{StatePath: statePath, Tickets: sys})
	require.NoError(t, err)
	assert.Equal(t, 3, report.Imported)

	w, err := sys.GetWorkflow(ctx, "1")
	require.NoError(t, err)
	require.Len(t, w.Ctx.PRs, 1)
	assert.Equal(t, "https://github.com/lowaa/slop-factory/pull/77", w.Ctx.PRs[0].ID)
	assert.Empty(t, w.Ctx.PRs[0].Head)
	assert.False(t, w.Ctx.PRs[0].Merged)

	w, err = sys.GetWorkflow(ctx, "2")
	require.NoError(t, err)
	assert.Empty(t, w.Ctx.PRs)
	assert.False(t, w.Ctx.NoPR)
	// The chart refuses an agent close without a known merged PR.
	_, err = tickets.StepWorkflow(tickets.WorkflowTask, w.Stage, &w.Ctx, tickets.WorkflowMarkDone{
		WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorAgent, Agent: "lead2"}},
	})
	require.ErrorIs(t, err, tickets.ErrWorkflowRefused)

	w, err = sys.GetWorkflow(ctx, "3")
	require.NoError(t, err)
	assert.Equal(t, tickets.StageInReview, w.Stage)
	require.Len(t, w.Ctx.PRs, 1)
	assert.Equal(t, "https://github.com/lowaa/slop-factory/pull/88", w.Ctx.PRs[0].ID)
	assert.True(t, w.Ctx.PRs[0].Merged)
	assert.Nil(t, w.Ctx.Approved)
}

func TestRunFallsBackToEpicLeadWhenParentHasNoLead(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.db")
	ticketsPath := filepath.Join(dir, "tickets.db")
	rows := []oldRow{
		{ticket: "1", kind: "task", stage: string(tickets.StageDevWorking), parent: "9", epic: "2",
			sessions: map[ident.AgentID]string{"dev1": "dev"}},
		{ticket: "2", kind: "epic", stage: string(tickets.StageLeadWorking),
			sessions: map[ident.AgentID]string{"lead2": "lead"}},
	}
	seedState(t, statePath, rows)
	seedTickets(t, ticketsPath, rows)
	ctx := context.Background()
	sys, err := local.Open(ctx, &local.Options{Path: ticketsPath, Logger: slog.New(slog.DiscardHandler), Clock: clock.NewFake(t0)})
	require.NoError(t, err)
	defer func() { _ = sys.Close() }()
	_, err = workflowmigrate.Run(ctx, workflowmigrate.Options{StatePath: statePath, Tickets: sys})
	require.NoError(t, err)
	w, err := sys.GetWorkflow(ctx, "1")
	require.NoError(t, err)
	require.Equal(t, ident.AgentID("lead2"), w.Ctx.Lead)
}

func TestRunKeepsEveryPRAndUsesReviewState(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.db")
	ticketsPath := filepath.Join(dir, "tickets.db")
	rows := []oldRow{
		{ticket: "1", kind: "task", stage: string(tickets.StageMerging),
			pr:       "https://github.com/lowaa/slop-factory/pull/1",
			sessions: map[ident.AgentID]string{"dev1": "dev", "lead1": "lead"},
			reviews: []state.Review{
				{URL: "https://github.com/lowaa/slop-factory/pull/1", Repo: "slop-factory", State: "merged"},
				{URL: "https://github.com/lowaa/other/pull/2", Repo: "other", State: "open"},
			}},
		{ticket: "2", kind: "task", stage: string(tickets.StageMerging),
			sessions: map[ident.AgentID]string{"dev2": "dev", "lead2": "lead"},
			reviews: []state.Review{
				{URL: "https://github.com/lowaa/slop-factory/pull/3", Repo: "slop-factory", State: "merged"},
				{URL: "https://github.com/lowaa/other/pull/4", Repo: "other", State: "open"},
			}},
	}
	seedState(t, statePath, rows)
	seedTickets(t, ticketsPath, rows)
	ctx := context.Background()
	sys, err := local.Open(ctx, &local.Options{Path: ticketsPath, Logger: slog.New(slog.DiscardHandler), Clock: clock.NewFake(t0)})
	require.NoError(t, err)
	defer func() { _ = sys.Close() }()
	_, err = workflowmigrate.Run(ctx, workflowmigrate.Options{StatePath: statePath, Tickets: sys})
	require.NoError(t, err)

	w, err := sys.GetWorkflow(ctx, "1")
	require.NoError(t, err)
	require.Len(t, w.Ctx.PRs, 2, "the row PR plus every stored review without duplicates")
	byID := map[string]tickets.PullRequest{}
	for _, p := range w.Ctx.PRs {
		byID[p.ID] = p
	}
	assert.True(t, byID["https://github.com/lowaa/slop-factory/pull/1"].Merged)
	assert.False(t, byID["https://github.com/lowaa/other/pull/2"].Merged)
	_, err = tickets.StepWorkflow(tickets.WorkflowTask, w.Stage, &w.Ctx, tickets.WorkflowMarkDone{
		WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorAgent, Agent: "lead1"}},
	})
	require.ErrorIs(t, err, tickets.ErrWorkflowRefused, "an open PR keeps the task from closing")

	w, err = sys.GetWorkflow(ctx, "2")
	require.NoError(t, err)
	require.Len(t, w.Ctx.PRs, 2)
	byID = map[string]tickets.PullRequest{}
	for _, p := range w.Ctx.PRs {
		byID[p.ID] = p
	}
	assert.True(t, byID["https://github.com/lowaa/slop-factory/pull/3"].Merged)
	assert.False(t, byID["https://github.com/lowaa/other/pull/4"].Merged, "an open review is not merged by stage")
	_, err = tickets.StepWorkflow(tickets.WorkflowTask, w.Stage, &w.Ctx, tickets.WorkflowMarkDone{
		WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorAgent, Agent: "lead2"}},
	})
	require.ErrorIs(t, err, tickets.ErrWorkflowRefused)
}

func TestRunMatchesPullSpellingsAndStoresReviewURL(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.db")
	ticketsPath := filepath.Join(dir, "tickets.db")
	rows := []oldRow{
		{ticket: "1", kind: "task", stage: string(tickets.StageMerging),
			pr:       "https://GitHub.com/Lowaa/Slop-Factory/pull/1/files?tab=files#diff",
			sessions: map[ident.AgentID]string{"dev1": "dev", "lead1": "lead"},
			reviews: []state.Review{
				{URL: "https://github.com/lowaa/slop-factory/pull/1", Repo: "slop-factory", State: "merged"},
			}},
	}
	seedState(t, statePath, rows)
	seedTickets(t, ticketsPath, rows)
	ctx := context.Background()
	sys, err := local.Open(ctx, &local.Options{Path: ticketsPath, Logger: slog.New(slog.DiscardHandler), Clock: clock.NewFake(t0)})
	require.NoError(t, err)
	defer func() { _ = sys.Close() }()
	_, err = workflowmigrate.Run(ctx, workflowmigrate.Options{StatePath: statePath, Tickets: sys})
	require.NoError(t, err)
	w, err := sys.GetWorkflow(ctx, "1")
	require.NoError(t, err)
	require.Len(t, w.Ctx.PRs, 1, "the same PR spelled differently is one PR")
	assert.Equal(t, "https://github.com/lowaa/slop-factory/pull/1", w.Ctx.PRs[0].ID)
	assert.True(t, w.Ctx.PRs[0].Merged)
	_, err = tickets.StepWorkflow(tickets.WorkflowTask, w.Stage, &w.Ctx, tickets.WorkflowMarkDone{
		WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorAgent, Agent: "lead1"}},
	})
	require.NoError(t, err, "the merged PR is matched and the lead can close it")
}

func TestRunMapsEpicMergingAndWritesNothingOnBadRows(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.db")
	ticketsPath := filepath.Join(dir, "tickets.db")
	rows := []oldRow{
		{ticket: "1", kind: "epic", stage: string(tickets.StageMerging),
			sessions: map[ident.AgentID]string{"lead1": "lead"}},
		{ticket: "2", kind: "task", stage: string(tickets.StageApproved),
			parent: "1", epic: "1", sessions: map[ident.AgentID]string{"dev2": "dev", "lead1": "lead"}},
	}
	seedState(t, statePath, rows)
	seedTickets(t, ticketsPath, rows)
	ctx := context.Background()
	sys, err := local.Open(ctx, &local.Options{Path: ticketsPath, Logger: slog.New(slog.DiscardHandler), Clock: clock.NewFake(t0)})
	require.NoError(t, err)
	defer func() { _ = sys.Close() }()
	report, err := workflowmigrate.Run(ctx, workflowmigrate.Options{StatePath: statePath, Tickets: sys})
	require.NoError(t, err)
	assert.Equal(t, 2, report.Imported)
	require.Len(t, report.Corrections, 2)
	w, err := sys.GetWorkflow(ctx, "1")
	require.NoError(t, err)
	assert.Equal(t, tickets.StageInReview, w.Stage, "an epic has no merging stage")
	assert.Equal(t, "epic merging returns to in_review", findCorrection(report.Corrections, "1").Reason)

	// Bad rows are converted and checked before anything is written.
	badState := filepath.Join(dir, "bad-state.db")
	badTickets := filepath.Join(dir, "bad-tickets.db")
	badRows := []oldRow{
		{ticket: "1", kind: "task", stage: string(tickets.StageDevReady)},
		{ticket: "2", kind: "nonsense", stage: string(tickets.StageDevReady)},
		{ticket: "3", kind: "task", stage: "not-a-stage"},
	}
	seedState(t, badState, badRows)
	seedTickets(t, badTickets, badRows)
	sys2, err := local.Open(ctx, &local.Options{Path: badTickets, Logger: slog.New(slog.DiscardHandler), Clock: clock.NewFake(t0)})
	require.NoError(t, err)
	defer func() { _ = sys2.Close() }()
	badReport, err := workflowmigrate.Run(ctx, workflowmigrate.Options{StatePath: badState, Tickets: sys2})
	require.Error(t, err)
	require.ErrorIs(t, err, tickets.ErrInvalid)
	assert.Contains(t, err.Error(), "ticket 2")
	assert.Contains(t, err.Error(), "ticket 3")
	assert.Equal(t, 0, badReport.Imported, "no row is written while another row is bad")
	for _, id := range []ident.TicketID{"1", "2", "3"} {
		_, err := sys2.GetWorkflow(ctx, id)
		require.ErrorIs(t, err, tickets.ErrNotFound, "ticket %s stayed unwritten", id)
	}
}

func findCorrection(corrections []workflowmigrate.Correction, ticket ident.TicketID) workflowmigrate.Correction {
	for _, c := range corrections {
		if c.Ticket == ticket {
			return c
		}
	}
	return workflowmigrate.Correction{}
}
