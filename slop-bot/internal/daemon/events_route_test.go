package daemon

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/go-clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/ident"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

// `events --after` from a cursor that pruning has passed is told so, with
// 410, rather than handed a stream that just ends: its events are gone.
func TestEventsFromAPrunedCursorIsGone(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC))
	st, err := state.Open(ctx, &state.Options{Path: filepath.Join(t.TempDir(), "state.db"), Logger: slog.New(slog.DiscardHandler), Clock: clk})
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	for range 2 {
		_, err = st.Events.Append(ctx, &state.NewEvent{Type: "x"})
		require.NoError(t, err)
	}
	clk.Advance(time.Hour)
	_, err = st.Pruner.Prune(ctx, &state.PruneCutoffs{Events: clk.Now()})
	require.NoError(t, err)
	ar := &agentRoutes{d: &Daemon{state: st}}

	get := func(after string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(control.WithPrincipal(ctx, ident.UserPrincipal()),
			http.MethodGet, api.PathEvents+"?after="+after, nil)
		rec := httptest.NewRecorder()
		ar.events(rec, req)
		return rec
	}
	rec := get("1")
	assert.Equal(t, http.StatusGone, rec.Code)
	assert.Contains(t, rec.Body.String(), "pruned")
	assert.Equal(t, http.StatusOK, get("2").Code, "nothing after the last one pruned is missing")
}
