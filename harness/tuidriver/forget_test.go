package tuidriver_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/conformance"
	"github.com/lowaa/slop-factory/harness/fake"
)

// A turn the harness announced with nothing sent is forgotten: its bracket
// closes, and the next one is announced and ends as any.
func TestATurnNothingWentIntoIsForgotten(t *testing.T) {
	t.Parallel()
	r := start(t)
	assert.False(t, r.conv.ForgetTurn(), "idle")
	r.inTurn(t)

	require.True(t, r.conv.ForgetTurn())
	assert.Equal(t, harness.TurnForgotten, next(r.ctx, t, r.conv, harness.TurnEnded).Outcome)
	assert.False(t, r.conv.InTurn())
	assert.False(t, r.conv.ForgetTurn(), "no turn runs to forget")

	r.inTurn(t)
	r.do(t, fake.Command{Cmd: fake.CmdTurnEnd})
	assert.Equal(t, harness.TurnCompleted, next(r.ctx, t, r.conv, harness.TurnEnded).Outcome)
}

// A turn a message opened is the agent's: it isn't forgotten.
func TestATurnAMessageOpenedIsNotForgotten(t *testing.T) {
	t.Parallel()
	r := start(t)
	require.NoError(t, r.conv.Send(r.ctx, msg("work")))
	r.inTurn(t)

	assert.False(t, r.conv.ForgetTurn())
	assert.True(t, r.conv.InTurn())
}

// Nor is one the harness opened that a hook then carried a message into.
func TestATurnAHookCarriedAMessageIntoIsNotForgotten(t *testing.T) {
	t.Parallel()
	r := start(t)
	r.inTurn(t)
	require.NoError(t, r.conv.Send(r.ctx, msg("steer")))
	r.do(t, fake.Command{Cmd: fake.CmdStep})
	require.Equal(t, "steer", r.await(t, fake.RepUser).Text)

	assert.False(t, r.conv.ForgetTurn())
}

// What was held for the turn's end is typed once the turn is forgotten:
// no end is coming to send it.
func TestForgettingATurnSendsWhatItHeld(t *testing.T) {
	t.Parallel()
	r := start(t)
	r.inTurn(t)
	require.NoError(t, r.conv.Send(r.ctx, msg("held")))

	require.True(t, r.conv.ForgetTurn())
	assert.Equal(t, pointer("held"), r.await(t, fake.RepPaste).Text)
}

// A graceful Stop waiting on a turn that isn't one goes on to quit.
func TestForgettingATurnLetsAGracefulStopGoOn(t *testing.T) {
	t.Parallel()
	r := start(t)
	r.inTurn(t)
	stopped := conformance.StopWaiting(r.ctx, t, r.conv)

	require.True(t, r.conv.ForgetTurn())
	// The fake is at work for all it knows: the quit waits for its prompt.
	r.do(t, fake.Command{Cmd: fake.CmdTurnEnd})
	select {
	case err := <-stopped:
		require.NoError(t, err)
	case <-r.ctx.Done():
		require.FailNow(t, "the Stop never ended")
	}
}

// A conversation let go of changes nothing more.
func TestAClosedConversationForgetsNoTurn(t *testing.T) {
	t.Parallel()
	r := start(t)
	r.inTurn(t)
	require.NoError(t, r.conv.Close())
	assert.False(t, r.conv.ForgetTurn())
}
