package daemon

import (
	"errors"
	"fmt"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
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

// A failed lease renewal ends the attach, killing the person's TUI, only
// when the attach really is over; a passing failure is retried.
func TestOnlyAnEndedAttachStopsTheHeartbeat(t *testing.T) {
	t.Parallel()
	assert.True(t, agents.AttachOver(fmt.Errorf("%w: %w", agents.ErrNotAttached, state.ErrConflict)))
	assert.True(t, agents.AttachOver(state.ErrEnded))
	assert.True(t, agents.AttachOver(state.ErrNotFound))
	assert.False(t, agents.AttachOver(errors.New("database is locked")))
}
