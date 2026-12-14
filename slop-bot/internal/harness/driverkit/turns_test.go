package driverkit

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
)

func isClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func TestANewTurnsIsSettledAndTakesEverything(t *testing.T) {
	t.Parallel()
	tr := NewTurns()
	assert.False(t, tr.Running())
	assert.True(t, isClosed(tr.Settled()))
	assert.NoError(t, tr.Refusal())
	ended, _ := tr.End()
	assert.False(t, ended, "no turn to end")
}

func TestAnAnnouncedTurnIsAnnouncedOnceAndEndsAnnounced(t *testing.T) {
	t.Parallel()
	tr := NewTurns()
	assert.True(t, tr.Announce())
	settled := tr.Settled()
	assert.False(t, isClosed(settled))
	assert.False(t, tr.Announce(), "a second start in the same turn is dropped")
	assert.Equal(t, uint64(1), tr.Started())

	ended, announced := tr.End()
	assert.True(t, ended)
	assert.True(t, announced)
	assert.True(t, isClosed(settled), "the waiter on the turn is woken")
	assert.False(t, tr.Running())
	ended, _ = tr.End()
	assert.False(t, ended, "a second end is dropped")
}

func TestAnOpenedTurnRunsUnannouncedUntilTheHarnessStartsIt(t *testing.T) {
	t.Parallel()
	tr := NewTurns()
	tr.Open()
	settled := tr.Settled()
	assert.True(t, tr.Running())
	assert.False(t, tr.Announced())
	assert.False(t, isClosed(settled), "a Stop waits for an opened turn")

	tr.Open()
	assert.Equal(t, settled, tr.Settled(), "opening a running turn is no new turn")
	assert.True(t, tr.Announce(), "the harness's start announces the opened turn")
	assert.Equal(t, settled, tr.Settled())
	assert.Equal(t, uint64(1), tr.Started())
}

func TestAnOpenedTurnCanEndUnannounced(t *testing.T) {
	t.Parallel()
	tr := NewTurns()
	tr.Open()
	ended, announced := tr.End()
	assert.True(t, ended)
	assert.False(t, announced, "the caller decides what an unannounced end reports")
	assert.Equal(t, uint64(0), tr.Started())
	assert.True(t, isClosed(tr.Settled()))
}

func TestEachTurnHasItsOwnSettled(t *testing.T) {
	t.Parallel()
	tr := NewTurns()
	tr.Announce()
	first := tr.Settled()
	tr.End()
	tr.Announce()
	second := tr.Settled()
	assert.True(t, isClosed(first))
	assert.False(t, isClosed(second), "a waiter rereads Settled for the next turn")
	assert.Equal(t, uint64(2), tr.Started())
}

func TestAStopRefusesUntilCancelled(t *testing.T) {
	t.Parallel()
	tr := NewTurns()
	tr.BeginStop()
	assert.ErrorIs(t, tr.Refusal(), harness.ErrStopping)
	tr.CancelStop()
	assert.NoError(t, tr.Refusal())
}

func TestExitEndsTheTurnAndRefusesForGood(t *testing.T) {
	t.Parallel()
	tr := NewTurns()
	tr.Announce()
	settled := tr.Settled()
	tr.BeginStop()
	tr.Exit()
	assert.True(t, isClosed(settled), "a Stop waiting on the turn is woken by the exit")
	assert.False(t, tr.Running())
	assert.True(t, tr.Gone())
	assert.ErrorIs(t, tr.Refusal(), harness.ErrExited, "the exit outranks the Stop")
	tr.CancelStop()
	assert.ErrorIs(t, tr.Refusal(), harness.ErrExited)
}
