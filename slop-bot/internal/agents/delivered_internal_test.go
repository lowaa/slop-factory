package agents

import (
	"context"
	"errors"
	"testing"

	"github.com/lowaa/go-statechart"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
)

// A kick-off runs on the spawn's goroutine while the actor is already
// delivering: it reports its outcome without touching what is the actor's
// alone. The actor says it has begun before its own delivery's outcome, and
// waits after it, so nothing orders the two: under -race, a write the
// kick-off made to the actor's state is reported on every run.
func TestAKickOffLeavesTheActorsDeliveryStateAlone(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a, _ := runningAgent(t)
	conv := &sendConv{}
	s := &session{conv: conv, gen: 1, exited: make(chan struct{})}
	a.setSession(s)

	begun, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	require.NoError(t, a.actor.Inspect(ctx, func(statechart.View[agentfsm.State], *agentfsm.Ctx) {
		a.onPostStep = func(context.Context, *agentWork) {
			defer close(done)
			close(begun)
			a.delivered(s, &delivery{kind: deliveryNone, err: errors.New("the harness is away")})
			<-release
		}
	}))
	a.post(agentfsm.Tell{When: a.now()})

	<-begun
	err := a.mgr().kickOff(ctx, a, "your ticket")
	close(release)
	<-done

	require.NoError(t, err)
	require.Len(t, conv.sent, 1, "the kick-off went")
}
