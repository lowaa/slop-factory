package rpcdriver

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness"
)

// Emit is ignored when there is nothing to apply or the conversation has been
// let go of, and it needs no turn state to do so.
func TestEmitIgnoresEmptyEventsAndALetGoConversation(t *testing.T) {
	t.Parallel()
	c := &Conversation{}
	c.emit(nil)

	detached := &Conversation{detached: true}
	detached.emit([]harness.Event{{Kind: harness.Text, Text: "late"}})

	ending := &Conversation{ending: true}
	ending.emit([]harness.Event{{Kind: harness.Text, Text: "late"}})
}

// EmitStep's action changes codec state together with the events; once the
// session is let go of, ending or failed, it doesn't run at all.
func TestEmitStepRunsItsActionOnlyOnALiveConversation(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]*Conversation{
		"detached": {detached: true},
		"ending":   {ending: true},
		"fatal":    {fatal: errors.New("broken")},
	} {
		ran := false
		c.emitStep(func() []harness.Event {
			ran = true
			return []harness.Event{{Kind: harness.Text, Text: "late"}}
		})
		assert.False(t, ran, name)
	}
}

// A live conversation runs an action that produces no events, and a Wire
// with no observer or nothing for it to do ignores the step.
func TestEmitStepWithNoEventsAndNoObserver(t *testing.T) {
	t.Parallel()
	c := &Conversation{}
	ran := false
	c.emitStep(func() []harness.Event {
		ran = true
		return nil
	})
	assert.True(t, ran)

	var w *Wire
	w.EmitStep(func() []harness.Event { t.Fatal("nil wire must ignore its step"); return nil })
	(&Wire{}).EmitStep(func() []harness.Event { t.Fatal("no observer must ignore its step"); return nil })
	(&Wire{notes: &Observer{}}).EmitStep(nil)
	(&Wire{notes: &Observer{}}).EmitStep(func() []harness.Event { t.Fatal("no observer hook must ignore its step"); return nil })
}

// Observer.emitStep hands the action over, runs it for a plain Emit hook
// only when there is one, and passes on its events.
func TestObserverEmitStepFallsBackToEmit(t *testing.T) {
	t.Parallel()
	var got [][]harness.Event
	o := &Observer{Emit: func(evs []harness.Event) { got = append(got, evs) }}
	o.emitStep(func() []harness.Event { return nil })
	o.emitStep(func() []harness.Event { return []harness.Event{{Kind: harness.Text, Text: "one"}} })
	assert.Len(t, got, 1)
	assert.Equal(t, "one", got[0][0].Text)

	(&Observer{}).emitStep(func() []harness.Event { return []harness.Event{{Kind: harness.Text, Text: "dropped"}} })

	direct := false
	(&Observer{EmitStep: func(f func() []harness.Event) {
		direct = true
		f()
	}}).emitStep(func() []harness.Event { return nil })
	assert.True(t, direct)
}

// Wire.Emit hands its events to the observer and tolerates nothing to do.
func TestWireEmitHandsEventsToTheObserver(t *testing.T) {
	t.Parallel()
	got := make([][]harness.Event, 1)
	(&Wire{}).Observe(&Observer{Emit: func(evs []harness.Event) { got = append(got, evs) }}).
		Emit(harness.Event{Kind: harness.Text, Text: "one"})
	require.Len(t, got, 2)
	assert.Equal(t, "one", got[1][0].Text)

	var w *Wire
	w.Emit(harness.Event{Kind: harness.Text, Text: "ignored"})
	(&Wire{}).Emit(harness.Event{Kind: harness.Text, Text: "ignored"})
}
