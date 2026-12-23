package github

import (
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

// The issue is gone, so the PATCH can never work; the ticket is finished all
// the same, and its agent must be stopped.
func TestReview281bARefusedPatchStillStopsTheAgent(t *testing.T) {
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
