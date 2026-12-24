package local

import (
	"context"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex/sqlitextest"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func TestWorkflowCodecErrors(t *testing.T) {
	t.Parallel()
	_, err := decodeWorkflowCtx("{")
	require.Error(t, err)
	effects, err := decodeEffects("")
	require.NoError(t, err)
	require.Nil(t, effects)
	_, err = decodeEffects("{")
	require.Error(t, err)
}

func TestAppliedEffectsCodec(t *testing.T) {
	t.Parallel()
	for _, effects := range [][]string{nil, {}, {"stop", "merged\"quote"}} {
		encoded := encodeAppliedEffects(effects)
		got, err := decodeAppliedEffects(encoded)
		require.NoError(t, err, encoded)
		if effects == nil {
			effects = []string{}
		}
		require.Equal(t, effects, got)
	}
	_, err := decodeAppliedEffects("{")
	require.Error(t, err)
	_, err = decodeAppliedEffects("null")
	require.NoError(t, err)
}

func TestCreateWithWorkflowRollsBackOnWriteFailures(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, table := range []string{"workflows", "events"} {
		s, err := Open(ctx, &Options{
			Path: filepath.Join(t.TempDir(), "tickets.db"), Config: tickets.Config{AgentsMaySetUrgent: true},
			Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{},
		})
		require.NoError(t, err)
		require.NoError(t, sqlitextest.Exec(t, s.DB(), "DROP TABLE "+table))
		_, err = s.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{
			Title: "rollback", Status: tickets.StatusOpen,
			Workflow: &tickets.Workflow{Stage: tickets.StageLeadIntake,
				Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic, Lead: "lead"}},
		})
		require.Error(t, err, table)
		require.NoError(t, s.Close())
	}
}
