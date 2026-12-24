package rpcdriver

import (
	"context"
	"log/slog"
	"os"
	"os/exec"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/conformance"
	"github.com/lowaa/slop-factory/harness/testwait"
)

// forgetCodec is rawCodec with turn state of its own, counting the resets.
type forgetCodec struct {
	rawCodec
	forgot *atomic.Int32
}

func (c forgetCodec) ForgetTurn() { c.forgot.Add(1) }

// startUnasked runs a harness that reports a turn start before anything is
// sent to it, then echoes what it reads, as startRaw's does.
func startUnasked(t *testing.T, codec Codec) *Conversation {
	t.Helper()
	sh, err := exec.LookPath("sh")
	require.NoError(t, err)
	c, err := Start(context.Background(), &Options{
		Harness: "test", Driver: "test", Codec: codec,
		Spec: &harness.LaunchSpec{Path: sh, Args: []string{"-c", `echo ready; echo start; while read l; do echo "$l"; done`},
			Env: []string{"PATH=" + os.Getenv("PATH")}, Dir: t.TempDir()},
		Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{},
	})
	require.NoError(t, err)
	t.Cleanup(func() { c.proc.Kill() })
	return c
}

func next(ctx context.Context, t *testing.T, c *Conversation, kind harness.EventKind) harness.Event {
	t.Helper()
	for {
		select {
		case ev, ok := <-c.Events():
			require.True(t, ok, "events closed before a %s", kind)
			if ev.Kind == kind {
				return ev
			}
		case <-ctx.Done():
			require.FailNow(t, "no "+string(kind))
		}
	}
}

// A turn the harness announced with nothing sent is forgotten: its bracket
// closes, the codec is reset with the kit, and the next message opens a
// turn of its own, announced as any.
func TestATurnNothingWentIntoIsForgotten(t *testing.T) {
	t.Parallel()
	forgot := &atomic.Int32{}
	c := startUnasked(t, forgetCodec{forgot: forgot})
	ctx := testwait.Context(t, "the conversation's steps")
	next(ctx, t, c, harness.TurnStarted)

	require.True(t, c.ForgetTurn())
	ended := next(ctx, t, c, harness.TurnEnded)
	assert.Equal(t, harness.TurnForgotten, ended.Outcome)
	assert.Equal(t, int32(1), forgot.Load())
	assert.False(t, c.ForgetTurn(), "no turn runs to forget")

	require.NoError(t, c.Send(ctx, &harness.Message{Text: "start"}))
	next(ctx, t, c, harness.TurnStarted)
	require.NoError(t, c.Send(ctx, &harness.Message{Text: "end"}))
	next(ctx, t, c, harness.TurnEnded)
}

// A turn a message went into is the agent's: it isn't forgotten.
func TestATurnAMessageWentIntoIsNotForgotten(t *testing.T) {
	t.Parallel()
	forgot := &atomic.Int32{}
	c := startRawWith(t, forgetCodec{forgot: forgot})
	ctx := testwait.Context(t, "the conversation's steps")
	assert.False(t, c.ForgetTurn(), "idle")
	require.NoError(t, c.Send(ctx, &harness.Message{Text: "start"}))
	next(ctx, t, c, harness.TurnStarted)

	assert.False(t, c.ForgetTurn())
	assert.Zero(t, forgot.Load())
}

// A steer is a message into the turn too, even one the harness opened.
func TestATurnSteeredIntoIsNotForgotten(t *testing.T) {
	t.Parallel()
	c := startUnasked(t, rawCodec{})
	ctx := testwait.Context(t, "the conversation's steps")
	next(ctx, t, c, harness.TurnStarted)
	require.NoError(t, c.Send(ctx, &harness.Message{Text: "steer", MidTurnOnly: true}))

	assert.False(t, c.ForgetTurn())
}

// A graceful Stop waiting on a turn that isn't one ends once it is
// forgotten, rather than waiting for an end that never comes.
func TestForgettingATurnLetsAGracefulStopEnd(t *testing.T) {
	t.Parallel()
	c := startUnasked(t, rawCodec{})
	ctx := testwait.Context(t, "the conversation's steps")
	next(ctx, t, c, harness.TurnStarted)
	stopped := conformance.StopWaiting(ctx, t, c)

	require.True(t, c.ForgetTurn())

	select {
	case err := <-stopped:
		require.NoError(t, err)
	case <-ctx.Done():
		require.FailNow(t, "the Stop never ended")
	}
}

// pendingCodec is rawCodec with a permission request pending.
type pendingCodec struct{ rawCodec }

func (pendingCodec) Answer(*Wire, *harness.PermissionAnswer) ([]harness.Event, error) {
	return nil, harness.ErrNoRequest
}
func (pendingCodec) DenyAll(*Wire, string) []harness.Event { return nil }
func (pendingCodec) Pending() []string                     { return []string{"req-1"} }

// A turn with a permission request pending is one: the harness waits on
// the answer.
func TestATurnWaitingOnAPermissionIsNotForgotten(t *testing.T) {
	t.Parallel()
	c := startUnasked(t, pendingCodec{})
	ctx := testwait.Context(t, "the conversation's steps")
	next(ctx, t, c, harness.TurnStarted)

	assert.False(t, c.ForgetTurn())
}
