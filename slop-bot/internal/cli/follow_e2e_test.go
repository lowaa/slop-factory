package cli

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
)

// awaitWriter is output a test can wait on: each write wakes the waiters,
// which look again.
type awaitWriter struct {
	mu      sync.Mutex
	buf     bytes.Buffer
	changed chan struct{}
}

func newAwaitWriter() *awaitWriter { return &awaitWriter{changed: make(chan struct{})} }

func (w *awaitWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n, err := w.buf.Write(p)
	close(w.changed)
	w.changed = make(chan struct{})
	return n, err
}

func (w *awaitWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

// await waits until the output holds want, or ctx ends.
func (w *awaitWriter) await(ctx context.Context, want string) bool {
	for {
		w.mu.Lock()
		has, changed := strings.Contains(w.buf.String(), want), w.changed
		w.mu.Unlock()
		if has {
			return true
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return false
		}
	}
}

// bgRun is a long-running command the test started.
type bgRun struct {
	out, err *awaitWriter
	cancel   context.CancelFunc
	done     chan int
}

// background runs args as the user until stop.
func (e *e2e) background(args ...string) *bgRun {
	e.t.Helper()
	b := &bgRun{out: newAwaitWriter(), err: newAwaitWriter(), done: make(chan int, 1)}
	deps := *e.h.deps
	deps.Stdout, deps.Stderr = b.out, b.err
	var ctx context.Context
	ctx, b.cancel = context.WithCancel(context.Background())
	go func() { b.done <- Execute(ctx, &deps, args) }()
	e.t.Cleanup(func() { b.stop() })
	return b
}

func (e *e2e) awaitOutput(w *awaitWriter, want string) {
	e.t.Helper()
	require.True(e.t, w.await(e.ctx(), want), "waiting for %q in:\n%s", want, w.String())
}

// stop cancels the command, and returns its exit code.
func (b *bgRun) stop() int {
	b.cancel()
	code := <-b.done
	b.done <- code
	return code
}

// `inbox --follow`, `watch` and `transcript --follow` carry on through a
// daemon restart: they reconnect and pick up where they were, rather than
// ending as if there were nothing more to see.
func TestFollowsCarryOnThroughADaemonRestart(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// Whether the daemon is one from before the RPCs, before the restart
		// and after it.
		before, after bool
	}{{name: "the same build"}, {name: "an upgrade", before: true}, {name: "a rollback", after: true}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			followsCarryOn(t, tc.before, tc.after)
		})
	}
}

func followsCarryOn(t *testing.T, before, after bool) {
	h := newHarness(t)
	h.beforeRPCs = before
	e := newE2EFrom(t, h, "", nil)
	s, _ := e.started()
	e.agent(s, "tell", "user", "before the restart")
	e.agent(s, "ask", "CSV or XLSX?")
	e.do(s, fake.CmdTurnEnd)
	agent := e.await("agent.state", toState("waiting_user")).Agent

	inbox := e.background("inbox", "--follow")
	watch := e.background("watch", agent)
	transcript := e.background("transcript", "--follow", "--format", "jsonl", agent)
	e.awaitOutput(inbox.out, "before the restart")
	e.awaitOutput(watch.out, "watching "+agent)
	e.awaitOutput(transcript.out, `"pos":1`)

	e.stop()
	h.beforeRPCs = after
	e.restart()
	for _, b := range []*bgRun{inbox, watch, transcript} {
		e.awaitOutput(b.err, "lost the daemon; reconnecting")
		e.awaitOutput(b.err, "reconnected")
	}

	// The answer resumes the agent, which tells the user something new.
	e.h.ok(t, "tell", agent, "CSV")
	resumed, err := e.ctl.Next(e.ctx())
	require.NoError(t, err)
	require.True(t, resumed.Resumed)
	_, err = resumed.Expect(e.ctx(), fake.RepUser)
	require.NoError(t, err)
	e.do(resumed, fake.CmdTurnStart)
	e.agent(resumed, "tell", "user", "after the restart")
	e.do(resumed, fake.CmdTurnEnd)

	e.awaitOutput(inbox.out, "after the restart")
	e.awaitOutput(watch.out, "turn ended")
	assert.Equal(t, 1, strings.Count(watch.out.String(), "watching "), "a resumed watch doesn't say whom again")
	// "before the restart" may show twice: its ack can lose the race with
	// the stop the test makes as soon as it is printed. The inbox is
	// at-least-once; what must not happen is losing it.
	assert.GreaterOrEqual(t, strings.Count(inbox.out.String(), "before the restart"), 1)
	for _, b := range []*bgRun{inbox, watch, transcript} {
		assert.Equal(t, 0, b.stop(), "cancelling a follow is not an error")
	}
}
