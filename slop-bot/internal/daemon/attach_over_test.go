package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

type recordedTUI struct{ closed bool }

func (r *recordedTUI) signal(syscall.Signal) error { return nil }
func (r *recordedTUI) alive() bool                 { return true }
func (r *recordedTUI) close() error                { r.closed = true; return nil }

// An attach that ends lets go of its TUI's pin: a pidfd held past it would
// leak one descriptor per attach until the daemon stops.
func TestAnEndedAttachLetsGoOfItsTUI(t *testing.T) {
	t.Parallel()
	ar := &attachRoutes{}
	s := ar.open("t1-aaaaaa", "h")
	tui := &recordedTUI{}
	s.tui = tui
	ar.close("t1-aaaaaa", s)
	assert.True(t, tui.closed)
	assert.Nil(t, ar.session("t1-aaaaaa", ""))
}

type renewal struct {
	attacher
	err error
}

func (r *renewal) Heartbeat(context.Context, ident.AgentID, string) error { return r.err }

func TestOnlyAnEndedAttachStopsTheHeartbeat(t *testing.T) {
	t.Parallel()
	for _, lost := range []error{fmt.Errorf("%w: %w", agents.ErrNotAttached, state.ErrConflict), state.ErrEnded, state.ErrNotFound} {
		r := &renewal{err: errors.New("database is locked")}
		ar := &attachRoutes{agents: r, logger: slog.New(slog.DiscardHandler)}
		s := ar.open("worker", "cli")
		var frames []string
		send := func(f *api.AttachFrame) { frames = append(frames, f.Type) }
		assert.True(t, ar.heartbeat(t.Context(), s, "worker", send))
		assert.Empty(t, frames)
		r.err = nil
		assert.True(t, ar.heartbeat(t.Context(), s, "worker", send))
		r.err = lost
		assert.False(t, ar.heartbeat(t.Context(), s, "worker", send))
		assert.Equal(t, agents.Ended, s.outcome)
		assert.Equal(t, []string{api.FrameHeartbeat, api.FrameEnded}, frames)
	}
}
