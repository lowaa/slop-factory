package rpcdriver

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
)

// permCodec is a Permissions codec that answers with what it is given
// and records the denials the driver makes.
type permCodec struct {
	readyCodec
	closed harness.Event

	mu     sync.Mutex
	denied []string
}

func (p *permCodec) Answer(*Wire, *harness.PermissionAnswer) ([]harness.Event, error) {
	return []harness.Event{p.closed}, nil
}

func (p *permCodec) DenyAll(_ *Wire, reason string) []harness.Event {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.denied = append(p.denied, reason)
	return nil
}

func (p *permCodec) Pending() []string { return nil }

func (p *permCodec) denials() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.denied...)
}

func TestACodecWithoutPermissionsHasNoRequestToAnswer(t *testing.T) {
	t.Parallel()
	c := startScript(t, `echo ready; read x`, clock.NewFake(time.Unix(0, 0)))
	err := c.AnswerPermission(context.Background(), &harness.PermissionAnswer{ID: "req-1"})
	require.ErrorIs(t, err, harness.ErrNoRequest)
}

// An answer's events reach Events, and a Stop and the exit each deny
// what is still pending before the session goes.
func TestAnswersAreDeliveredAndAStopDeniesWhatIsPending(t *testing.T) {
	t.Parallel()
	codec := &permCodec{closed: harness.Event{Kind: harness.PermissionClosed, Text: "allowed by the user"}}
	c := startScriptWith(t, `echo ready; read x`, clock.NewFake(time.Unix(0, 0)), codec)
	require.Equal(t, harness.Ready, (<-c.Events()).Kind)

	require.NoError(t, c.AnswerPermission(context.Background(), &harness.PermissionAnswer{ID: "req-1", Allow: true}))
	ev := <-c.Events()
	assert.Equal(t, harness.PermissionClosed, ev.Kind)
	assert.Equal(t, "allowed by the user", ev.Text)

	require.NoError(t, c.Stop(context.Background(), true))
	assert.Equal(t, harness.Exited, lastEvent(c).Kind)
	assert.Equal(t, []string{stopping, gone}, codec.denials())
}

// stopCodec opens a turn on "turn" and asks on "ask"; a denial of what it
// has pending ends its turn, as Claude Code's does once told no.
type stopCodec struct {
	readyCodec
	pending bool
	denied  chan string
}

func (s *stopCodec) Decode(line []byte, _ *Wire) ([]harness.Event, error) {
	switch string(line) {
	case "turn":
		return []harness.Event{{Kind: harness.TurnStarted}}, nil
	case "ask":
		s.pending = true
		return []harness.Event{{Kind: harness.PermissionAsked, Pending: 1}}, nil
	}
	return nil, nil
}

func (s *stopCodec) Answer(*Wire, *harness.PermissionAnswer) ([]harness.Event, error) {
	return nil, harness.ErrNoRequest
}

func (s *stopCodec) Pending() []string { return nil }

func (s *stopCodec) DenyAll(_ *Wire, reason string) []harness.Event {
	s.denied <- reason
	if !s.pending {
		return nil
	}
	s.pending = false
	return []harness.Event{{Kind: harness.PermissionClosed, Text: reason}, {Kind: harness.TurnEnded}}
}

// A request that comes after a graceful Stop's denial is denied too, or
// the Stop would wait on its turn for ever.
func TestARequestDuringAStopIsDenied(t *testing.T) {
	t.Parallel()
	fifo := filepath.Join(t.TempDir(), "go")
	require.NoError(t, syscall.Mkfifo(fifo, 0o600))
	codec := &stopCodec{denied: make(chan string, 4)}
	c := startScriptWith(t, `echo ready; echo turn; read x < `+fifo+`; echo ask; read y`, clock.NewFake(time.Unix(0, 0)), codec)
	for ev := range c.Events() {
		if ev.Kind == harness.TurnStarted {
			break
		}
	}

	stopped := make(chan error, 1)
	go func() { stopped <- c.Stop(context.Background(), false) }()
	assert.Equal(t, stopping, <-codec.denied, "the Stop's own denial, with nothing pending")
	require.NoError(t, os.WriteFile(fifo, []byte("go\n"), 0o600))
	assert.Equal(t, stopping, <-codec.denied, "the request after it")
	require.NoError(t, <-stopped)
}
