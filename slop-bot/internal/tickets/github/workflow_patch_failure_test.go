package github

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/githubapi"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/workflow"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

type patchEffects struct{ got []tickets.Effect }

func (z *patchEffects) WorkflowEffect(_ context.Context, _ ident.TicketID, _ tickets.WorkflowEvent, _ *tickets.Workflow, e tickets.Effect, _ []ident.TicketID) error {
	z.got = append(z.got, e)
	return nil
}
func (z *patchEffects) DeliverWorkflowMessage(context.Context, *tickets.Workflow, tickets.WorkflowMessage) error {
	return nil
}

func patchUser() tickets.WorkflowEventBase {
	return tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}}
}

// One HTTP 502 from GitHub on the closing PATCH.
func TestPatchFailureLosesTheEffects(t *testing.T) {
	ctx := t.Context()
	s, f, a := setupWorkflowIssue(t)
	st, err := state.Open(ctx, &state.Options{Path: filepath.Join(t.TempDir(), "state.db"), Logger: slog.New(slog.DiscardHandler), Clock: clock.NewFake(time.Unix(100, 0))})
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	eff := &patchEffects{}
	e := workflow.New(workflow.Options{Tickets: s, Journal: st.WorkflowJournal, Deliveries: st.WorkflowDeliveries, Sessions: st.WorkflowSessions, Effects: eff, Logger: slog.New(slog.DiscardHandler)})
	f.reply("PATCH "+left+"/42", errors.New("gh: Bad Gateway (HTTP 502)"))
	_, err = e.Change(ctx, ident.UserPrincipal(), "alpha:42", &tickets.WorkflowChange{Event: tickets.WorkflowMarkDone{WorkflowEventBase: patchUser()}})
	require.Error(t, err)
	wf, err := s.GetWorkflow(ctx, "alpha:42")
	require.NoError(t, err)
	t.Log("stage after the failed call:", wf.Stage)
	entries, err := st.WorkflowJournal.List(ctx)
	require.NoError(t, err)
	assert.Len(t, entries, 1, "the journal should still owe the PATCH and stop_live_agents")
	// GitHub is healthy again.
	done := a
	done.State, done.Reason = "closed", "completed"
	f.reply("PATCH "+left+"/42", done)
	require.NoError(t, e.Resume(ctx))
	assert.Equal(t, []tickets.Effect{tickets.EffectStopLiveAgents}, eff.got)
	// The next poll sees the issue still open.
	f.reply("GET "+left+"/42", a)
	tk, err := s.Get(ctx, "alpha:42")
	require.NoError(t, err)
	assert.Equal(t, tickets.StatusDone, tk.Status, "ticket status vs stage %s", wf.Stage)
	_, err = e.Change(ctx, ident.UserPrincipal(), "alpha:42", &tickets.WorkflowChange{Event: tickets.WorkflowMarkDone{WorkflowEventBase: patchUser()}})
	assert.NoError(t, err, "the user tries again")
}

// The issue is gone, so the PATCH can never work; the ticket is finished all
// the same, and its agent must be stopped.
func TestRefusedPatchStillStopsTheAgent(t *testing.T) {
	ctx := t.Context()
	s, f, _ := setupWorkflowIssue(t)
	st, err := state.Open(ctx, &state.Options{Path: filepath.Join(t.TempDir(), "state.db"), Logger: slog.New(slog.DiscardHandler), Clock: clock.NewFake(time.Unix(100, 0))})
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	eff := &patchEffects{}
	e := workflow.New(workflow.Options{Tickets: s, Journal: st.WorkflowJournal, Deliveries: st.WorkflowDeliveries, Sessions: st.WorkflowSessions, Effects: eff, Logger: slog.New(slog.DiscardHandler)})
	f.reply("PATCH "+left+"/42", fmt.Errorf("%w: HTTP 410", githubapi.ErrRefused))
	_, _ = e.Change(ctx, ident.UserPrincipal(), "alpha:42", &tickets.WorkflowChange{Event: tickets.WorkflowMarkDone{WorkflowEventBase: patchUser()}})
	wf, err := s.GetWorkflow(ctx, "alpha:42")
	require.NoError(t, err)
	require.Equal(t, tickets.StageDone, wf.Stage)
	require.NoError(t, e.Resume(ctx))
	assert.Equal(t, []tickets.Effect{tickets.EffectStopLiveAgents}, eff.got)
}
