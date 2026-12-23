// Package conformance is the suite every harness implementation runs, the
// fake and each real harness alike, so the core can rely on Conversation
// behaving the same whichever harness and driver is behind it. An
// implementation that passes is a drop-in replacement for another.
package conformance

import (
	"cmp"
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/testwait"
)

// Puppet makes the harness under test do things: the fake through its
// controller, a real harness through the scripted model. Each method arranges
// what the harness does in response to the next message it is sent.
type Puppet interface {
	// Reply makes the next turn answer with text and complete.
	Reply(ctx context.Context, text string) error
	// LongTool makes the next turn start a tool call that runs until release
	// is called. A message sent meanwhile is mid-turn.
	LongTool(ctx context.Context) (release func(context.Context) error, err error)
	// Accepted returns once the harness has taken in text, sent mid-turn,
	// so the turn cannot end before it does. A puppet that can't see that
	// before the next model call returns at once.
	Accepted(ctx context.Context, text string) error
	// Received checks that the harness received text in the current
	// session, mid-turn or not. It may be called once the turn the text
	// arrived in has ended: a real harness shows a steer to the model only
	// at its next model call, after the running tool.
	Received(ctx context.Context, text string, midTurn bool) error
	// Remembers checks that the current, resumed session still has text,
	// which an earlier session of the conversation received.
	Remembers(ctx context.Context, text string) error
	// Interrupted checks that the harness saw an interrupt.
	Interrupted(ctx context.Context) error
	// Crash makes the harness process die with a non-zero status.
	Crash(ctx context.Context) error
	// Started waits for a session to start, reporting whether it resumed id.
	Started(ctx context.Context) (id string, resumed bool, err error)
	// Missing is a conversation id the harness has no record of.
	Missing() string
}

// Flooder is a Puppet that can make a turn emit more events than any
// consumer's buffer holds, for the slow-consumer case; one that can't
// (the scripted model's turns are short) runs it with one reply.
type Flooder interface {
	// Flood makes the next turn answer with n texts, and complete.
	Flood(ctx context.Context, n int) error
}

// Subject is one harness implementation under test.
type Subject struct {
	Harness harness.AIHarness
	// Workspace returns a fresh workspace for one conversation.
	Workspace func(t *testing.T) *harness.Workspace
	Puppet    Puppet
	// Timeout, when set, bounds a check's steps in testwait's place: for a
	// real model, which can take longer.
	Timeout time.Duration
	// NoTextEvents says the driver reports none of the agent's own text in
	// Events (agy's TUI: its text is in its transcript, not its hooks).
	NoTextEvents bool
}

// Run runs the suite. new makes a fresh Subject per test, so tests can run
// in parallel.
func Run(t *testing.T, new func(t *testing.T) *Subject) {
	tests := map[string]func(*testing.T, *Subject){
		"starts ready, with an id":                               testStarts,
		"an idle message runs a turn":                            testIdleTurn,
		"a mid-turn message reaches the running turn":            testMidTurn,
		"interrupt ends the turn and keeps the session":          testInterrupt,
		"stop while idle exits cleanly":                          testStopIdle,
		"stop waits for the running turn":                        testStopWaits,
		"forced stop ends a running turn":                        testStopForce,
		"resume continues the same conversation":                 testResume,
		"resuming a missing conversation fails as gone":          testResumeMissing,
		"a crash is reported with its status":                    testCrash,
		"send during stop is refused":                            testSendDuringStop,
		"send and interrupt after exit are refused":              testAfterExit,
		"stop with an ended context forces the stop":             testStopEnded,
		"concurrent mid-turn messages all arrive":                testConcurrentSends,
		"turns start and end in pairs":                           testTurnPairs,
		"a crash mid-turn closes Events after Exited":            testCrashMidTurn,
		"interrupt while idle does nothing":                      testInterruptIdle,
		"without steering, a mid-turn message is the next turn":  testBoundaryDelivery,
		"a consumer that isn't reading holds nothing up":         testSlowConsumer,
		"a reply's text arrives inside its turn":                 testReplyText,
		"resume continues a conversation after a crash":          testResumeAfterCrash,
		"what a turn received is not undelivered":                testNothingUndelivered,
		"a stop whose context ends while it waits forces it":     testStopEndedWhileWaiting,
		"a let-go conversation is adopted where it was left":     testAdopt,
		"a tool-free session is refused by a driver without it":  testToolFreeRefused,
		"an ephemeral session is refused by a driver without it": testEphemeralRefused,
		"a system prompt is refused by a driver without it":      testSystemPromptRefused,
	}
	for name, fn := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fn(t, new(t))
		})
	}
}

func ctxFor(t *testing.T, s *Subject) context.Context {
	t.Helper()
	return testwait.ContextWithin(t, cmp.Or(s.Timeout, testwait.Limit), "the conversation's steps")
}

func start(ctx context.Context, t *testing.T, s *Subject, resume *harness.ConversationRef) harness.Conversation {
	t.Helper()
	conv, err := s.Harness.Start(ctx, s.Workspace(t), resume)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conv.Stop(context.Background(), true) })
	_, _, err = s.Puppet.Started(ctx)
	require.NoError(t, err)
	ready(ctx, t, conv)
	return conv
}

// ready waits for Ready, failing on any turn event before it: a turn
// reported before the session is up would be counted by the core as work
// it never asked for.
func ready(ctx context.Context, t *testing.T, conv harness.Conversation) {
	t.Helper()
	for {
		ev, open := waitFor(ctx, t, eventOrClose(conv), "waiting for ready").get()
		require.True(t, open, "events closed waiting for ready")
		require.NotContainsf(t, []harness.EventKind{harness.TurnStarted, harness.TurnEnded, harness.Exited}, ev.Kind,
			"%s came before ready (%v)", ev.Kind, ev.Err)
		if ev.Kind == harness.Ready {
			return
		}
	}
}

// next returns the next event of kind, skipping others (text, usage, tools)
// a real harness emits in between.
func next(ctx context.Context, t *testing.T, conv harness.Conversation, kind harness.EventKind) harness.Event {
	t.Helper()
	for {
		select {
		case ev, ok := <-conv.Events():
			require.True(t, ok, "events closed waiting for %s", kind)
			if ev.Kind == kind {
				return ev
			}
			if ev.Kind == harness.Exited && kind != harness.Exited {
				require.Failf(t, "exited", "waiting for %s, the harness exited: %v", kind, ev.Err)
			}
		case <-ctx.Done():
			require.FailNow(t, "timed out", "waiting for %s", kind)
		}
	}
}

func send(ctx context.Context, t *testing.T, conv harness.Conversation, text string) {
	t.Helper()
	require.NoError(t, conv.Send(ctx, &harness.Message{Text: text}))
}

// inLongTool starts a conversation and leaves it in a turn, inside a tool
// call that runs until release is called.
func inLongTool(ctx context.Context, t *testing.T, s *Subject) (harness.Conversation, func(context.Context) error) {
	t.Helper()
	conv := start(ctx, t, s, nil)
	release, err := s.Puppet.LongTool(ctx)
	require.NoError(t, err)
	send(ctx, t, conv, "do the long thing")
	next(ctx, t, conv, harness.ToolStarted)
	return conv, release
}

func testStarts(t *testing.T, s *Subject) {
	conv := start(ctxFor(t, s), t, s, nil)
	ref := conv.Ref()
	assert.NotEmpty(t, ref.ID)
	assert.Equal(t, s.Harness.Name(), ref.Harness)
	assert.Equal(t, s.Harness.Driver(), ref.Driver)
}

func testIdleTurn(t *testing.T, s *Subject) {
	ctx := ctxFor(t, s)
	conv := start(ctx, t, s, nil)
	require.NoError(t, s.Puppet.Reply(ctx, "hello back"))
	send(ctx, t, conv, "hello")
	next(ctx, t, conv, harness.TurnStarted)
	ended := next(ctx, t, conv, harness.TurnEnded)
	assert.Equal(t, harness.TurnCompleted, ended.Outcome)
	require.NoError(t, s.Puppet.Received(ctx, "hello", false))
}

func testMidTurn(t *testing.T, s *Subject) {
	steers(t, s)
	ctx := ctxFor(t, s)
	conv, release := inLongTool(ctx, t, s)
	send(ctx, t, conv, "main is broken, stop merging")
	require.NoError(t, s.Puppet.Accepted(ctx, "main is broken, stop merging"))
	require.NoError(t, release(ctx))
	assert.Equal(t, harness.TurnCompleted, next(ctx, t, conv, harness.TurnEnded).Outcome)
	require.NoError(t, s.Puppet.Received(ctx, "main is broken, stop merging", true))
}

func testInterrupt(t *testing.T, s *Subject) {
	ctx := ctxFor(t, s)
	conv, _ := inLongTool(ctx, t, s)
	require.NoError(t, conv.Interrupt(ctx))
	ended := next(ctx, t, conv, harness.TurnEnded)
	assert.Equal(t, harness.TurnInterrupted, ended.Outcome)
	require.NoError(t, s.Puppet.Interrupted(ctx))

	// Still usable.
	require.NoError(t, s.Puppet.Reply(ctx, "ok"))
	send(ctx, t, conv, "carry on")
	assert.Equal(t, harness.TurnCompleted, next(ctx, t, conv, harness.TurnEnded).Outcome)
}

func testStopIdle(t *testing.T, s *Subject) {
	ctx := ctxFor(t, s)
	conv := start(ctx, t, s, nil)
	require.NoError(t, conv.Stop(ctx, false))
	exited := next(ctx, t, conv, harness.Exited)
	assert.Equal(t, 0, exited.ExitCode)
	assert.NoError(t, exited.Err)
	_, open := <-conv.Events()
	assert.False(t, open, "Events closes after Exited")
}

// A Stop that didn't wait would end the session before the turn does: the
// Exited would come first, failing next, or the release would find no
// session. StopWaiting returns only once Stop is waiting, so the release
// can't overtake it.
func testStopWaits(t *testing.T, s *Subject) {
	ctx := ctxFor(t, s)
	conv, release := inLongTool(ctx, t, s)
	stopped := StopWaiting(ctx, t, conv)

	require.NoError(t, release(ctx))
	assert.Equal(t, harness.TurnCompleted, next(ctx, t, conv, harness.TurnEnded).Outcome)
	require.NoError(t, <-stopped)
	next(ctx, t, conv, harness.Exited)
}

func testStopForce(t *testing.T, s *Subject) {
	ctx := ctxFor(t, s)
	conv, _ := inLongTool(ctx, t, s)
	require.NoError(t, conv.Stop(ctx, true))
	next(ctx, t, conv, harness.Exited)
}

// The first session runs a turn: a real harness keeps nothing to resume
// until a conversation has one (Codex writes no rollout before it).
func testResume(t *testing.T, s *Subject) {
	ctx := ctxFor(t, s)
	conv := start(ctx, t, s, nil)
	require.NoError(t, s.Puppet.Reply(ctx, "noted"))
	send(ctx, t, conv, "remember KUMQUAT")
	require.Equal(t, harness.TurnCompleted, next(ctx, t, conv, harness.TurnEnded).Outcome)
	ref := conv.Ref()
	require.NoError(t, conv.Stop(ctx, false))
	next(ctx, t, conv, harness.Exited)

	resumed, err := s.Harness.Start(ctx, s.Workspace(t), &ref)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resumed.Stop(context.Background(), true) })
	id, wasResumed, err := s.Puppet.Started(ctx)
	require.NoError(t, err)
	assert.True(t, wasResumed)
	assert.Equal(t, ref.ID, id)
	next(ctx, t, resumed, harness.Ready)
	assert.Equal(t, ref.ID, resumed.Ref().ID)

	require.NoError(t, s.Puppet.Reply(ctx, "KUMQUAT"))
	send(ctx, t, resumed, "what was the word?")
	require.Equal(t, harness.TurnCompleted, next(ctx, t, resumed, harness.TurnEnded).Outcome)
	require.NoError(t, s.Puppet.Received(ctx, "what was the word?", false))
	require.NoError(t, s.Puppet.Remembers(ctx, "remember KUMQUAT"))
}

// A resume that finds nothing fails Start with ErrConversationGone, which
// the core tells apart from a harness that crashed on the way up: resuming
// again can't help. A harness that carries on in a new conversation instead
// (pi, agy) would lose the agent's history without a word.
func testResumeMissing(t *testing.T, s *Subject) {
	ctx := ctxFor(t, s)
	ref := &harness.ConversationRef{Harness: s.Harness.Name(), Driver: s.Harness.Driver(), ID: s.Puppet.Missing()}
	_, err := s.Harness.Start(ctx, s.Workspace(t), ref)
	require.ErrorIs(t, err, harness.ErrConversationGone)
}

// A driver that ignored ToolFree would hand its caller an agent with every
// tool on. One that has the capability is tested where its harness can be
// attacked (pi's tier 2 tests).
func testToolFreeRefused(t *testing.T, s *Subject) {
	onlyIf(t, !s.Harness.Capabilities().ToolFree, "the driver runs tool-free sessions")
	ctx := ctxFor(t, s)
	ws := *s.Workspace(t)
	ws.ToolFree = true
	_, err := s.Harness.Start(ctx, &ws, nil)
	require.ErrorIs(t, err, harness.ErrToolFree)
}

// A driver that ignored Ephemeral would leave on disk what its caller promised
// not to keep.
func testEphemeralRefused(t *testing.T, s *Subject) {
	onlyIf(t, !s.Harness.Capabilities().Ephemeral, "the driver runs ephemeral sessions")
	ws := *s.Workspace(t)
	ws.Ephemeral = true
	_, err := s.Harness.Start(ctxFor(t, s), &ws, nil)
	require.ErrorIs(t, err, harness.ErrUnsupported)
}

func testSystemPromptRefused(t *testing.T, s *Subject) {
	onlyIf(t, !s.Harness.Capabilities().SystemPrompt, "the driver replaces the system prompt")
	ws := *s.Workspace(t)
	ws.SystemPrompt = "You summarise."
	_, err := s.Harness.Start(ctxFor(t, s), &ws, nil)
	require.ErrorIs(t, err, harness.ErrUnsupported)
}

func testCrash(t *testing.T, s *Subject) {
	ctx := ctxFor(t, s)
	conv := start(ctx, t, s, nil)
	require.NoError(t, s.Puppet.Crash(ctx))
	exited := next(ctx, t, conv, harness.Exited)
	assert.NotEqual(t, 0, exited.ExitCode)
	assert.Error(t, exited.Err)
}

// waiting is a context that says when it is first waited on: a Stop that
// waits for a turn to settle selects on Done, so once asked, it is waiting
// (or has already returned, which the caller checks first).
type waiting struct {
	context.Context
	once  sync.Once
	asked chan struct{}
}

func waitingOn(ctx context.Context) *waiting {
	return &waiting{Context: ctx, asked: make(chan struct{})}
}

func (w *waiting) Done() <-chan struct{} {
	w.once.Do(func() { close(w.asked) })
	return w.Context.Done()
}

// StopWaiting starts a graceful Stop of a conversation in a turn, and
// returns once the Stop is waiting for the turn: failing if it returned
// instead. A check that it hasn't returned, made without it, runs before
// the Stop has and passes whatever the Stop does.
func StopWaiting(ctx context.Context, t *testing.T, conv harness.Conversation) <-chan error {
	t.Helper()
	w := waitingOn(ctx)
	stopped := make(chan error, 1)
	go func() { stopped <- conv.Stop(w, false) }()
	select {
	case err := <-stopped:
		require.FailNowf(t, "stop didn't wait", "returned %v while the turn ran", err)
	case <-w.asked:
	case <-ctx.Done():
		require.FailNow(t, "timed out", "waiting for Stop to wait")
	}
	return stopped
}

// Once a Stop has begun, nothing more is sent: a message Send took then
// would be cut off with the session, so it is refused, for the caller to
// keep for the next session.
func testSendDuringStop(t *testing.T, s *Subject) {
	ctx := ctxFor(t, s)
	conv, release := inLongTool(ctx, t, s)
	stopped := StopWaiting(ctx, t, conv)

	require.ErrorIs(t, conv.Send(ctx, &harness.Message{Text: "too late"}), harness.ErrStopping)
	require.ErrorIs(t, conv.Interrupt(ctx), harness.ErrStopping)

	require.NoError(t, release(ctx))
	assert.Equal(t, harness.TurnCompleted, next(ctx, t, conv, harness.TurnEnded).Outcome)
	require.NoError(t, <-stopped)
	next(ctx, t, conv, harness.Exited)
}

func testAfterExit(t *testing.T, s *Subject) {
	ctx := ctxFor(t, s)
	conv := start(ctx, t, s, nil)
	require.NoError(t, conv.Stop(ctx, false))
	next(ctx, t, conv, harness.Exited)

	require.ErrorIs(t, conv.Send(ctx, &harness.Message{Text: "anyone there?"}), harness.ErrExited)
	require.ErrorIs(t, conv.Interrupt(ctx), harness.ErrExited)
	assert.NoError(t, conv.Stop(ctx, false), "stopping an exited session has nothing to do")
}

// steers skips a test of steering for a harness that can't.
func steers(t *testing.T, s *Subject) {
	t.Helper()
	onlyIf(t, s.Harness.Capabilities().MidTurnSteer, "the harness can't steer a running turn")
}

// onlyIf skips a test that applies only if ok; otherwise is why it doesn't.
func onlyIf(t *testing.T, ok bool, otherwise string) {
	t.Helper()
	if !ok {
		t.Skip(otherwise)
	}
}

// waitFor fails the test if done hasn't happened by the step's bound.
func waitFor[T any](ctx context.Context, t *testing.T, done <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-done:
		return v
	case <-ctx.Done():
		require.FailNow(t, "timed out", what)
	}
	var zero T
	return zero
}

// A Stop whose context has ended forces the stop, and returns without
// anyone reading Events: a caller giving up must not hang on the session.
func testStopEnded(t *testing.T, s *Subject) {
	ctx := ctxFor(t, s)
	conv, _ := inLongTool(ctx, t, s)
	ended, cancel := context.WithCancel(ctx)
	cancel()
	stopped := make(chan error, 1)
	go func() { stopped <- conv.Stop(ended, false) }()
	// Its error is the driver's to choose: the stop was forced, as asked.
	_ = waitFor(ctx, t, stopped, "a Stop with an ended context to return")
	next(ctx, t, conv, harness.Exited)
}

// Messages sent at once, mid-turn, each reach the running turn: none lost
// or garbled with another.
func testConcurrentSends(t *testing.T, s *Subject) {
	steers(t, s)
	ctx := ctxFor(t, s)
	conv, release := inLongTool(ctx, t, s)
	texts := []string{"first of three", "second of three", "third of three"}
	errs := make(chan error, len(texts))
	for _, text := range texts {
		go func() { errs <- conv.Send(ctx, &harness.Message{Text: text}) }()
	}
	for range texts {
		require.NoError(t, waitFor(ctx, t, errs, "the Sends to return"))
	}
	for _, text := range texts {
		require.NoError(t, s.Puppet.Accepted(ctx, text))
	}
	require.NoError(t, release(ctx))
	assert.Equal(t, harness.TurnCompleted, next(ctx, t, conv, harness.TurnEnded).Outcome)
	for _, text := range texts {
		require.NoError(t, s.Puppet.Received(ctx, text, true))
	}
}

// recorder is next, keeping the turn events it passes.
type recorder struct {
	conv  harness.Conversation
	turns []harness.EventKind
}

func (r *recorder) next(ctx context.Context, t *testing.T, kind harness.EventKind) harness.Event {
	t.Helper()
	for {
		ev, open := waitFor(ctx, t, eventOrClose(r.conv), "waiting for "+string(kind)).get()
		require.True(t, open, "events closed waiting for %s", kind)
		if ev.Kind == harness.TurnStarted || ev.Kind == harness.TurnEnded {
			r.turns = append(r.turns, ev.Kind)
		}
		if ev.Kind == kind {
			return ev
		}
	}
}

// Every TurnEnded follows its own TurnStarted, through a completed turn,
// an interrupted one, and one after the interrupt: the core counts on the
// pairs (an unpaired start would leave an agent working for ever).
func testTurnPairs(t *testing.T, s *Subject) {
	ctx := ctxFor(t, s)
	conv := start(ctx, t, s, nil)
	rec := &recorder{conv: conv}

	require.NoError(t, s.Puppet.Reply(ctx, "one"))
	send(ctx, t, conv, "turn one")
	assert.Equal(t, harness.TurnCompleted, rec.next(ctx, t, harness.TurnEnded).Outcome)

	_, err := s.Puppet.LongTool(ctx)
	require.NoError(t, err)
	send(ctx, t, conv, "turn two")
	rec.next(ctx, t, harness.ToolStarted)
	require.NoError(t, conv.Interrupt(ctx))
	assert.Equal(t, harness.TurnInterrupted, rec.next(ctx, t, harness.TurnEnded).Outcome)
	require.NoError(t, s.Puppet.Interrupted(ctx))

	require.NoError(t, s.Puppet.Reply(ctx, "three"))
	send(ctx, t, conv, "turn three")
	assert.Equal(t, harness.TurnCompleted, rec.next(ctx, t, harness.TurnEnded).Outcome)
	require.NoError(t, conv.Stop(ctx, false))
	rec.next(ctx, t, harness.Exited)

	pair := []harness.EventKind{harness.TurnStarted, harness.TurnEnded}
	assert.Equal(t, append(append(append([]harness.EventKind{}, pair...), pair...), pair...), rec.turns)
}

// A session that dies mid-turn reports it, last, and Events closes: no
// TurnEnded is owed, the Exited says it; and nothing more is sent.
func testCrashMidTurn(t *testing.T, s *Subject) {
	ctx := ctxFor(t, s)
	conv, _ := inLongTool(ctx, t, s)
	require.NoError(t, s.Puppet.Crash(ctx))
	var last harness.Event
	for {
		ev, open := waitFor(ctx, t, eventOrClose(conv), "Events to close after the crash").get()
		if !open {
			break
		}
		last = ev
	}
	assert.Equal(t, harness.Exited, last.Kind, "Exited is the last event")
	assert.NotEqual(t, 0, last.ExitCode)
	require.ErrorIs(t, conv.Send(ctx, &harness.Message{Text: "anyone there?"}), harness.ErrExited)
}

type received struct {
	ev   harness.Event
	open bool
}

func (r received) get() (harness.Event, bool) { return r.ev, r.open }

// eventOrClose receives the next event, or that Events closed.
func eventOrClose(conv harness.Conversation) <-chan received {
	ch := make(chan received, 1)
	go func() {
		ev, open := <-conv.Events()
		ch <- received{ev, open}
	}()
	return ch
}

// Idle, there is no turn to interrupt: nothing happens, and the next
// message runs a turn as ever.
func testInterruptIdle(t *testing.T, s *Subject) {
	ctx := ctxFor(t, s)
	conv := start(ctx, t, s, nil)
	require.NoError(t, conv.Interrupt(ctx))
	require.NoError(t, s.Puppet.Reply(ctx, "still here"))
	send(ctx, t, conv, "hello after nothing")
	assert.Equal(t, harness.TurnCompleted, next(ctx, t, conv, harness.TurnEnded).Outcome)
	require.NoError(t, s.Puppet.Received(ctx, "hello after nothing", false))
}

// A harness that can't steer takes a mid-turn message as the next turn,
// once the running one ends.
func testBoundaryDelivery(t *testing.T, s *Subject) {
	onlyIf(t, !s.Harness.Capabilities().MidTurnSteer, "the harness steers a running turn")
	ctx := ctxFor(t, s)
	conv, release := inLongTool(ctx, t, s)
	require.NoError(t, s.Puppet.Reply(ctx, "after the turn"))
	send(ctx, t, conv, "for the next turn")
	require.NoError(t, release(ctx))
	assert.Equal(t, harness.TurnCompleted, next(ctx, t, conv, harness.TurnEnded).Outcome)
	next(ctx, t, conv, harness.TurnStarted)
	assert.Equal(t, harness.TurnCompleted, next(ctx, t, conv, harness.TurnEnded).Outcome)
	require.NoError(t, s.Puppet.Received(ctx, "for the next turn", false))
}

// floodSize is past any consumer's buffer a driver might keep.
const floodSize = 100

// With nobody reading Events, a turn still runs and settles, and a
// graceful Stop still waits for it and returns: protocol replies and the
// turn state don't wait on the consumer. Then the consumer gets it all, in
// order, Exited last.
func testSlowConsumer(t *testing.T, s *Subject) {
	ctx := ctxFor(t, s)
	conv := start(ctx, t, s, nil)
	f, flood := s.Puppet.(Flooder)
	if flood {
		require.NoError(t, f.Flood(ctx, floodSize))
	} else {
		require.NoError(t, s.Puppet.Reply(ctx, "answered while nobody reads"))
	}
	send(ctx, t, conv, "nobody is reading")
	stopped := make(chan error, 1)
	go func() { stopped <- conv.Stop(ctx, false) }()
	require.NoError(t, waitFor(ctx, t, stopped, "a Stop nobody reads Events for to return"))
	require.NoError(t, s.Puppet.Received(ctx, "nobody is reading", false))

	var kinds []harness.EventKind
	gotTexts := 0
	for ev := range conv.Events() {
		switch ev.Kind {
		case harness.Text:
			gotTexts++
		case harness.TurnStarted, harness.TurnEnded, harness.Exited:
			kinds = append(kinds, ev.Kind)
		}
	}
	assert.Equal(t, []harness.EventKind{harness.TurnStarted, harness.TurnEnded, harness.Exited}, kinds)
	if flood {
		assert.Equal(t, floodSize, gotTexts, "every text, though nobody read them while the turn ran")
	}
}

// drain reads Events until it closes, returning the kinds that came.
func drain(ctx context.Context, t *testing.T, conv harness.Conversation) []harness.EventKind {
	t.Helper()
	var kinds []harness.EventKind
	for {
		ev, open := waitFor(ctx, t, eventOrClose(conv), "Events to close").get()
		if !open {
			return kinds
		}
		kinds = append(kinds, ev.Kind)
	}
}

// The agent's answer reaches the consumer as Text, between its turn's
// TurnStarted and TurnEnded: what the core shows and summarises of a turn
// is what came inside its brackets. A driver with no text events still
// brackets the turn.
func testReplyText(t *testing.T, s *Subject) {
	ctx := ctxFor(t, s)
	conv := start(ctx, t, s, nil)
	require.NoError(t, s.Puppet.Reply(ctx, "the answer is FIG"))
	send(ctx, t, conv, "what is the answer?")
	var said strings.Builder
	inTurn := false
	for {
		ev, open := waitFor(ctx, t, eventOrClose(conv), "the turn's events").get()
		require.True(t, open, "events closed in the turn")
		inTurn = inTurn || ev.Kind == harness.TurnStarted
		require.Falsef(t, ev.Kind == harness.Text && !inTurn, "text %q came outside a turn", ev.Text)
		if ev.Kind == harness.Text {
			said.WriteString(ev.Text)
		}
		if ev.Kind == harness.TurnEnded {
			assert.Equal(t, harness.TurnCompleted, ev.Outcome)
			break
		}
	}
	if !s.NoTextEvents {
		assert.Contains(t, said.String(), "the answer is FIG")
	}
}

// A session killed after a completed turn resumes by its id with that turn
// remembered, as a clean stop's does: the core resumes a crashed agent the
// same way it resumes a stopped one.
func testResumeAfterCrash(t *testing.T, s *Subject) {
	ctx := ctxFor(t, s)
	conv := start(ctx, t, s, nil)
	require.NoError(t, s.Puppet.Reply(ctx, "noted"))
	send(ctx, t, conv, "remember PERSIMMON")
	require.Equal(t, harness.TurnCompleted, next(ctx, t, conv, harness.TurnEnded).Outcome)
	ref := conv.Ref()
	require.NoError(t, s.Puppet.Crash(ctx))
	next(ctx, t, conv, harness.Exited)

	resumed := start(ctx, t, s, &ref)
	assert.Equal(t, ref.ID, resumed.Ref().ID)
	require.NoError(t, s.Puppet.Reply(ctx, "PERSIMMON"))
	send(ctx, t, resumed, "what was the word?")
	require.Equal(t, harness.TurnCompleted, next(ctx, t, resumed, harness.TurnEnded).Outcome)
	require.NoError(t, s.Puppet.Received(ctx, "what was the word?", false))
	require.NoError(t, s.Puppet.Remembers(ctx, "remember PERSIMMON"))
}

// The caller queues Undelivered again for the next session: a message whose
// turn has run, reported there, would reach the agent twice.
func testNothingUndelivered(t *testing.T, s *Subject) {
	ctx := ctxFor(t, s)
	conv := start(ctx, t, s, nil)
	require.NoError(t, s.Puppet.Reply(ctx, "done"))
	send(ctx, t, conv, "one turn's worth")
	require.Equal(t, harness.TurnCompleted, next(ctx, t, conv, harness.TurnEnded).Outcome)
	require.NoError(t, s.Puppet.Received(ctx, "one turn's worth", false))
	require.NoError(t, conv.Stop(ctx, false))
	drain(ctx, t, conv)
	assert.Empty(t, conv.Undelivered())
}

// The daemon's shutdown gives a graceful Stop a deadline: when it passes
// while the Stop waits on a turn, the stop is forced and returns, though
// the turn never ends.
func testStopEndedWhileWaiting(t *testing.T, s *Subject) {
	ctx := ctxFor(t, s)
	conv, _ := inLongTool(ctx, t, s)
	deadline, cancel := context.WithCancel(ctx)
	stopped := StopWaiting(deadline, t, conv)
	cancel()
	// Its error is the driver's to choose: the stop was forced, as asked.
	_ = waitFor(ctx, t, stopped, "a Stop whose context ended while it waited to return")
	next(ctx, t, conv, harness.Exited)
}

// A Lasting conversation let go at daemon shutdown runs on, and the next
// daemon takes it back by the agent with its id and its state: a turn after
// the adopt runs, and the adopted conversation stops as any other does.
func testAdopt(t *testing.T, s *Subject) {
	adopt := s.Harness.Features().Adopt
	if adopt == nil {
		t.Skip("the harness's sessions don't outlive the daemon")
	}
	require.True(t, s.Harness.Capabilities().OutlivesDaemon, "a harness that adopts declares OutlivesDaemon")
	ctx := ctxFor(t, s)
	ws := s.Workspace(t)
	conv, err := s.Harness.Start(ctx, ws, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conv.Stop(context.Background(), true) })
	_, _, err = s.Puppet.Started(ctx)
	require.NoError(t, err)
	ready(ctx, t, conv)
	require.NoError(t, s.Puppet.Reply(ctx, "before the restart"))
	send(ctx, t, conv, "a turn before the restart")
	require.Equal(t, harness.TurnCompleted, next(ctx, t, conv, harness.TurnEnded).Outcome)
	ref := conv.Ref()

	lasting, ok := conv.(harness.Lasting)
	require.True(t, ok, "a harness that adopts has Lasting conversations")
	require.NoError(t, lasting.Close())
	assert.NotContains(t, drain(ctx, t, conv), harness.Exited, "a let-go session hasn't exited")

	adopted, err := adopt(ctx, ws.Agent, ref.ID)
	require.NoError(t, err)
	t.Cleanup(func() { _ = adopted.Stop(context.Background(), true) })
	assert.Equal(t, ref, adopted.Ref())
	ready(ctx, t, adopted)
	// A driver that reads the session's state off its screen may take it
	// back as mid-turn (agy's screen lags its turn's end), and says so.
	if tt, ok := adopted.(harness.TurnTeller); ok && tt.InTurn() {
		next(ctx, t, adopted, harness.TurnEnded)
	}
	require.NoError(t, s.Puppet.Reply(ctx, "after the restart"))
	send(ctx, t, adopted, "a turn after the restart")
	require.Equal(t, harness.TurnCompleted, next(ctx, t, adopted, harness.TurnEnded).Outcome)
	require.NoError(t, s.Puppet.Received(ctx, "a turn after the restart", false))
	require.NoError(t, adopted.Stop(ctx, false))
	exited := next(ctx, t, adopted, harness.Exited)
	assert.Equal(t, 0, exited.ExitCode)
}
