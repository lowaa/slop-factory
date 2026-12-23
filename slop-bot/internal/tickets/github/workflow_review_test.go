package github

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/workflow"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

type workflowEffects struct{ got []tickets.Effect }

func (z *workflowEffects) WorkflowEffect(_ context.Context, _ ident.TicketID, _ tickets.WorkflowEvent, _ *tickets.Workflow, e tickets.Effect, _ []ident.TicketID) error {
	z.got = append(z.got, e)
	return nil
}
func (z *workflowEffects) DeliverWorkflowMessage(context.Context, *tickets.Workflow, tickets.WorkflowMessage) error {
	return nil
}

func userEvent() tickets.WorkflowEventBase {
	return tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}}
}

// One HTTP 502 from GitHub on the closing PATCH keeps the journal entry so
// Resume retries the PATCH and then applies the owed effects.
func TestWorkflowPatchFailureKeepsOwedEffects(t *testing.T) {
	ctx := t.Context()
	s, f, a := setupWorkflowIssue(t)
	st, err := state.Open(ctx, &state.Options{Path: filepath.Join(t.TempDir(), "state.db"), Logger: slog.New(slog.DiscardHandler), Clock: clock.NewFake(time.Unix(100, 0))})
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	eff := &workflowEffects{}
	e := workflow.New(workflow.Options{Tickets: s, Journal: st.WorkflowJournal, Deliveries: st.WorkflowDeliveries, Sessions: st.WorkflowSessions, Effects: eff, Logger: slog.New(slog.DiscardHandler)})
	f.reply("PATCH "+left+"/42", errors.New("gh: Bad Gateway (HTTP 502)"))
	_, err = e.Change(ctx, ident.UserPrincipal(), "alpha:42", &tickets.WorkflowChange{Event: tickets.WorkflowMarkDone{WorkflowEventBase: userEvent()}})
	require.Error(t, err)
	assert.ErrorIs(t, err, tickets.ErrOutcomeUnknown)
	wf, err := s.GetWorkflow(ctx, "alpha:42")
	require.NoError(t, err)
	assert.Equal(t, tickets.StageDone, wf.Stage)
	entries, err := st.WorkflowJournal.List(ctx)
	require.NoError(t, err)
	assert.Len(t, entries, 1, "the journal should still owe the PATCH and stop_live_agents")

	// GitHub is healthy again.
	done := a
	done.State, done.Reason = "closed", "completed"
	f.reply("PATCH "+left+"/42", done)
	require.NoError(t, e.Resume(ctx))
	assert.Equal(t, []tickets.Effect{tickets.EffectStopLiveAgents}, eff.got)
	entries, err = st.WorkflowJournal.List(ctx)
	require.NoError(t, err)
	assert.Empty(t, entries)
	f.reply("GET "+left+"/42", done)
	tk, err := s.Get(ctx, "alpha:42")
	require.NoError(t, err)
	assert.Equal(t, tickets.StatusDone, tk.Status)
}
