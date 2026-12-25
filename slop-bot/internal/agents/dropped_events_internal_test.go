package agents

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"sync"
	"testing"

	"github.com/lowaa/go-statechart"
	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
)

// lockedBuffer is a log the actor writes and the test reads.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// A raised event that fails takes those raised behind it with it: the
// agent's log names each by kind, so the loss isn't silent, and never with
// what they carry.
func TestAFailedRaisedEventLogsTheEventsItDropped(t *testing.T) {
	t.Parallel()
	logs := &lockedBuffer{}
	a, _ := runningAgentLogging(t, slog.New(slog.NewTextHandler(logs, nil)))
	resumed := agentfsm.Resumed{When: a.now(), Gen: 1, InTurn: true}
	raised := []agentfsm.Event{
		agentfsm.TurnStarted{Conv: agentfsm.Conv{When: a.now(), Gen: 1}},
		agentfsm.Tell{When: a.now()},
		agentfsm.FinishFailed{When: a.now(), Err: "secret detail"},
	}

	done := make(chan struct{})
	a.onActor(t, func(_ context.Context, w *agentWork) {
		// On the actor, with its view, as the actor hands AfterEvent a
		// Fire's failure.
		w.Later(0, func(ctx context.Context, v statechart.View[agentfsm.State], c *agentfsm.Ctx, w *agentWork) {
			defer close(done)
			a.afterEvent(ctx, &agentHandled{
				Step:        agentStep{Event: resumed, View: v, Ctx: c, Work: w},
				Err:         fmt.Errorf("%w: event kind TurnStarted", statechart.ErrUnhandled),
				Unprocessed: raised,
			})
		})
	})
	<-done

	out := logs.String()
	assert.Contains(t, out, "agent=a1")
	assert.Contains(t, out, "event=Resumed")
	assert.Contains(t, out, "failed=TurnStarted")
	assert.Contains(t, out, "dropped=\"[Tell FinishFailed]\"")
	assert.NotContains(t, out, "secret detail")
}

// An event that fails with nothing raised behind it names no drops.
func TestAFailedEventWithNothingBehindItDropsNone(t *testing.T) {
	t.Parallel()
	logs := &lockedBuffer{}
	a, _ := runningAgentLogging(t, slog.New(slog.NewTextHandler(logs, nil)))
	tell := agentfsm.Tell{When: a.now()}

	done := make(chan struct{})
	a.onActor(t, func(_ context.Context, w *agentWork) {
		w.Later(0, func(ctx context.Context, v statechart.View[agentfsm.State], c *agentfsm.Ctx, w *agentWork) {
			defer close(done)
			a.afterEvent(ctx, &agentHandled{
				Step:        agentStep{Event: tell, View: v, Ctx: c, Work: w},
				Err:         statechart.ErrUnhandled,
				Unprocessed: []agentfsm.Event{tell},
			})
		})
	})
	<-done

	out := logs.String()
	assert.Contains(t, out, "failed=Tell")
	assert.NotContains(t, out, "dropped=")
}
