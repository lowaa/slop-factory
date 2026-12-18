package rpcdriver

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
)

var errSend = errors.New("the harness's stdin is gone")

// failSendCodec is readyCodec whose Send always fails.
type failSendCodec struct{ readyCodec }

func (failSendCodec) Send(context.Context, *Wire, *harness.Message, bool) error { return errSend }

func (c *Conversation) turnOn() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.turns.Running()
}

// A send to a harness that has gone is refused, and opens no turn: nothing
// would end it, and the caller (the agents' delivery) keeps the message.
func TestASendAfterTheHarnessHasGoneIsRefused(t *testing.T) {
	t.Parallel()
	c := startScript(t, `echo ready`, clock.NewFake(time.Unix(0, 0)))
	for range c.Events() {
	}

	err := c.Send(context.Background(), &harness.Message{Text: "too late"})

	require.ErrorIs(t, err, harness.ErrExited)
	assert.False(t, c.turnOn())
}

// A send that fails while idle takes back the turn it opened, so a Stop
// doesn't wait for a turn the harness never heard of; one that fails mid-turn
// leaves the running turn alone.
func TestAFailedSendUndoesOnlyTheTurnItOpened(t *testing.T) {
	t.Parallel()
	for _, mid := range []bool{false, true} {
		c := startScript(t, `echo ready; read x`, clock.NewFake(time.Unix(0, 0)))
		c.opts.Codec = failSendCodec{}
		if mid {
			c.mu.Lock()
			c.turns.Open()
			c.mu.Unlock()
		}

		err := c.Send(context.Background(), &harness.Message{Text: "hi"})

		require.ErrorIs(t, err, errSend, "mid-turn %v", mid)
		assert.Equal(t, mid, c.turnOn(), "mid-turn %v", mid)
	}
}

func TestExpiredYieldCannotOpenATurn(t *testing.T) {
	t.Parallel()
	c := startScript(t, `echo ready; read x`, clock.NewFake(time.Unix(0, 0)))
	c.opts.Codec = failSendCodec{}
	require.NoError(t, c.Send(t.Context(), &harness.Message{Text: "yield", MidTurnOnly: true}))
	assert.False(t, c.turnOn())
}

type refusingYield struct {
	readyCodec
	entered chan struct{}
	refuse  chan struct{}
}

func (f *refusingYield) Send(_ context.Context, w *Wire, msg *harness.Message, _ bool) error {
	close(f.entered)
	<-f.refuse
	w.Hold(msg)
	return nil
}

func TestTurnEndCannotSplitAYieldCheckAndSendOrRetryIt(t *testing.T) {
	t.Parallel()
	c := startScript(t, `echo ready; read x`, clock.NewFake(time.Unix(0, 0)))
	codec := &refusingYield{entered: make(chan struct{}), refuse: make(chan struct{})}
	c.opts.Codec = codec
	c.deliver([]harness.Event{{Kind: harness.TurnStarted}})
	sent := make(chan error, 1)
	go func() { sent <- c.Send(t.Context(), &harness.Message{Text: "yield", MidTurnOnly: true}) }()
	<-codec.entered
	// dispatch holds permMu from decoding the turn end through publishing it.
	if c.permMu.TryLock() {
		c.permMu.Unlock()
		t.Error("dispatch could end the turn in the middle of the steer")
	}
	close(codec.refuse)
	require.NoError(t, <-sent)
	assert.False(t, c.deliver([]harness.Event{{Kind: harness.TurnEnded, Outcome: harness.TurnCompleted}}), "nothing to resend")
	assert.Empty(t, c.Undelivered())
	assert.False(t, c.turnOn())
}
