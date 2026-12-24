package rpcdriver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/driverkit"
)

// FatalStep runs the codec's action only while the session is live, and a
// returned error ends it for that error.
func TestFatalStepRunsOnlyOnALiveConversation(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]*Conversation{
		"detached": {detached: true},
		"ending":   {ending: true},
		"fatal":    {fatal: errors.New("broken")},
	} {
		ran := false
		c.fatalStep(func() error {
			ran = true
			return errors.New("late")
		})
		assert.False(t, ran, name)
	}
}

func TestFatalStepWithNoErrorLeavesTheSessionAlone(t *testing.T) {
	t.Parallel()
	c := &Conversation{}
	ran := false
	c.fatalStep(func() error {
		ran = true
		return nil
	})
	assert.True(t, ran)
	assert.NoError(t, c.fatal)
}

func TestObserverFatalStepHandsOverTheAction(t *testing.T) {
	t.Parallel()
	got := false
	(&Wire{}).Observe(&Observer{FatalStep: func(action func() error) {
		got = true
		_ = action()
	}}).FatalStep(func() error { return nil })
	assert.True(t, got)
}

type fatalTestCodec struct{}

func (fatalTestCodec) Open(context.Context, *Wire, func(context.Context) ([]byte, error)) (string, error) {
	return "", nil
}
func (fatalTestCodec) Send(context.Context, *Wire, *harness.Message, bool) error { return nil }
func (fatalTestCodec) Interrupt(context.Context, *Wire) error                    { return nil }
func (fatalTestCodec) Decode([]byte, *Wire) ([]harness.Event, error)             { return nil, nil }
func (fatalTestCodec) Snapshot() (json.RawMessage, error)                        { return json.RawMessage("{}"), nil }
func (fatalTestCodec) Restore(json.RawMessage) ([]harness.Event, error)          { return nil, nil }

type fatalTestProc struct{}

func (fatalTestProc) Stdin() io.WriteCloser       { return nil }
func (fatalTestProc) Stdout() io.ReadCloser       { return nil }
func (fatalTestProc) Done() <-chan struct{}       { return nil }
func (fatalTestProc) ExitCode() int               { return 0 }
func (fatalTestProc) Stderr() string              { return "" }
func (fatalTestProc) Signal(syscall.Signal) error { return nil }
func (fatalTestProc) Kill()                       {}
func (fatalTestProc) Detach(*Handoff) error       { return nil }

// A Close cannot hand a failed session over: its expired prompt is not part
// of the handoff and Undelivered must return it to the caller instead.
func TestCloseRefusesASessionThatHasFailed(t *testing.T) {
	t.Parallel()
	c := &Conversation{
		opts: &Options{
			Harness: "test",
			Codec:   fatalTestCodec{},
			Logger:  slog.New(slog.DiscardHandler),
		},
		proc:  fatalTestProc{},
		turns: driverkit.NewTurns(),
	}
	c.fatalStep(func() error { return fmt.Errorf("%w: timed out", ErrFatal) })
	require.True(t, c.turns.Stopping(), "the failed session is stopping")

	err := c.Close()
	require.ErrorIs(t, err, ErrFatal)
	assert.True(t, c.turns.Stopping(), "a refused Close leaves the failed session stopping")
	assert.False(t, c.detached)
	assert.False(t, c.carried)
}

func TestFatalStepWithANonFatalErrorLeavesTheSessionAlone(t *testing.T) {
	t.Parallel()
	c := &Conversation{opts: &Options{Harness: "test", Logger: slog.New(slog.DiscardHandler)}}
	c.fatalStep(func() error { return errors.New("line problem") })
	assert.NoError(t, c.failed())
}
