package tuidriver_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/tuidriver"
	"github.com/lowaa/slop-factory/slop-bot/internal/testwait"
)

// tappedHub is the rig's hub, with the handler each session is routed to
// kept, so a test can run hooks in-process: many, fast.
type tappedHub struct {
	tuidriver.HookHub
	mu       sync.Mutex
	handlers map[string]tuidriver.HookHandler
}

func (h *tappedHub) Route(session string, handler tuidriver.HookHandler) (func(), error) {
	h.mu.Lock()
	h.handlers[session] = handler
	h.mu.Unlock()
	return h.HookHub.Route(session, handler)
}

func (h *tappedHub) run(ctx context.Context, session, event string, payload *fake.HookPayload) error {
	h.mu.Lock()
	handler := h.handlers[session]
	h.mu.Unlock()
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = handler(ctx, event, b)
	return err
}

func tapped(t *testing.T) (*rig, *tappedHub) {
	t.Helper()
	r := newRig(t)
	hub := &tappedHub{HookHub: r.Harness.Hub, handlers: map[string]tuidriver.HookHandler{}}
	r.Harness.Hub = hub
	r.conv = r.launch(t, nil)
	return r, hub
}

// A hook is answered whether or not the consumer is reading: the harness
// waits on the answer (agy's hooks, a merge guard's verdict), and the
// consumer may be busy writing to the database, or gone.
func TestHooksAreAnsweredWhileTheConsumerIsntReading(t *testing.T) {
	t.Parallel()
	r, hub := tapped(t)
	ctx := testwait.Context(t, "the hooks to be answered")
	const hooks = 500
	done := make(chan error, 1)
	go func() {
		for range hooks {
			if err := hub.run(ctx, fake.SessionName("a1"), fake.HookText, &fake.HookPayload{ConversationID: r.fake.ID, Text: "busy"}); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-ctx.Done():
		require.FailNow(t, "a hook waited for the consumer")
	}

	texts := 0
	for texts < hooks {
		if next(r.ctx, t, r.conv, harness.Text).Text == "busy" {
			texts++
		}
	}
}

// Close leaves what was emitted before it to the consumer: it doesn't read
// the events itself, so an Exited racing it can't be swallowed either.
func TestCloseLeavesTheEventsToTheConsumer(t *testing.T) {
	t.Parallel()
	r, hub := tapped(t)
	require.NoError(t, hub.run(r.ctx, fake.SessionName("a1"), fake.HookText, &fake.HookPayload{ConversationID: r.fake.ID, Text: "before close"}))

	require.NoError(t, r.conv.Close())

	var texts []string
	for ev := range r.conv.Events() {
		if ev.Kind == harness.Text {
			texts = append(texts, ev.Text)
		}
	}
	assert.Equal(t, []string{"before close"}, texts)
}
