package orchestrator

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/conversation"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// puppet is a harness whose test says what happens in it.
type puppet struct {
	harness.AIHarness
	scoped bool
	ws     chan *harness.Workspace
	conv   *puppetConversation
}

func (p *puppet) Capabilities() harness.Capabilities {
	return harness.Capabilities{MidTurnSteer: true, TurnScopedSteer: p.scoped}
}

func (p *puppet) Start(_ context.Context, ws *harness.Workspace, _ *harness.ConversationRef) (harness.Conversation, error) {
	p.ws <- ws
	return p.conv, nil
}

type puppetConversation struct {
	harness.Conversation
	events chan harness.Event
	sent   chan *harness.Message
	// Set, it takes no more messages.
	exited atomic.Bool
}

func (*puppetConversation) Ref() harness.ConversationRef {
	return harness.ConversationRef{ID: "native"}
}
func (c *puppetConversation) Events() <-chan harness.Event     { return c.events }
func (*puppetConversation) Interrupt(context.Context) error    { return nil }
func (c *puppetConversation) Stop(context.Context, bool) error { close(c.events); return nil }
func (c *puppetConversation) Send(_ context.Context, m *harness.Message) error {
	if c.exited.Load() {
		return harness.ErrExited
	}
	c.sent <- m
	return nil
}

type joinFixture struct {
	*fixture
	p    *puppet
	id   int64
	turn *Turn
	// The first prompt, as the harness got it.
	first *harness.Message
}

// joining is a chat whose first prompt, message 1, has been sent and no more.
func joining(t *testing.T, scoped bool) *joinFixture {
	f := setup(t)
	p := &puppet{AIHarness: f.h, scoped: scoped, ws: make(chan *harness.Workspace, 1),
		// Unbuffered, so that an event given has been taken by the turn.
		conv: &puppetConversation{events: make(chan harness.Event), sent: make(chan *harness.Message, 16)}}
	f.opts.Driver = func(string, *config.HarnessConfig) harness.AIHarness { return p }
	j := &joinFixture{fixture: f, p: p, id: f.chat()}
	j.turn = f.submit(Prompt{ConversationID: j.id, RequestID: "first", Text: "Fix the bug."})
	assert.True(t, (<-p.ws).TellRead)
	j.first = j.received()
	return j
}

func (j *joinFixture) received() *harness.Message {
	j.t.Helper()
	select {
	case m := <-j.p.conv.sent:
		return m
	case <-j.ctx.Done():
		require.FailNow(j.t, "nothing was sent to the harness")
		return nil
	}
}

func (j *joinFixture) give(evs ...harness.Event) {
	j.t.Helper()
	for _, ev := range evs {
		select {
		case j.p.conv.events <- ev:
		case <-j.ctx.Done():
			require.FailNow(j.t, "the turn takes no events")
		}
	}
}

func (j *joinFixture) read(m *harness.Message) {
	j.t.Helper()
	j.give(harness.Event{Kind: harness.MessageRead, Message: m})
}

func (j *joinFixture) starts() { j.give(harness.Event{Kind: harness.TurnStarted}) }

func (j *joinFixture) ends() {
	j.give(harness.Event{Kind: harness.TurnEnded, Outcome: harness.TurnCompleted})
}

func (j *joinFixture) says(text string) { j.give(harness.Event{Kind: harness.Text, Text: text}) }

func (j *joinFixture) direct(action, key, text string, turn int64) error {
	return j.Direct(j.ctx, ident.UserPrincipal(), j.id, &conversation.Send{Role: "user", Action: action, RequestID: key, Body: text, TurnID: turn})
}

func (j *joinFixture) join(key, text string, turn int64) {
	j.t.Helper()
	require.NoError(j.t, j.direct(Join, key, text, turn))
}

func (j *joinFixture) over() {
	j.t.Helper()
	require.NoError(j.t, j.turn.Wait())
	assert.Empty(j.t, j.p.conv.sent, "nothing is sent twice")
}

// answers are what the agent said, by the turn it is filed under.
func (j *joinFixture) answers() map[string]int64 {
	out := map[string]int64{}
	for _, m := range j.rows(j.id) {
		if m.Role == "assistant" {
			out[m.Body] = m.TurnID
		}
	}
	return out
}

func TestAJoinReachesTheRunningTurn(t *testing.T) {
	t.Parallel()
	for name, scoped := range map[string]bool{"codex": true, "claude": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			j := joining(t, scoped)
			j.read(j.first)
			j.starts()
			j.join("second", "But change nothing yet.", 1)
			second := j.received()
			assert.Equal(t, "But change nothing yet.", second.Text)
			assert.Equal(t, ident.UserPrincipal(), second.From)
			assert.Equal(t, scoped, second.MidTurnOnly)
			assert.Equal(t, []int64{2}, j.Status(j.id).Queued, "until it is read")
			j.read(second)
			j.says("Here is what I would do.")
			assert.Empty(t, j.Status(j.id).Queued)
			require.ErrorIs(t, j.direct(Join, "second", "But change nothing yet.", 1), ErrReplay)
			j.ends()
			j.over()
			assert.Equal(t, map[string]int64{"Here is what I would do.": 1}, j.answers())
		})
	}
}

// Before the turn has begun, or is known to tell, a message could be lost.
func TestAJoinWaitsUntilTheHarnessTells(t *testing.T) {
	t.Parallel()
	for name, steps := range map[string][2]func(*joinFixture){
		"started first": {(*joinFixture).starts, func(j *joinFixture) { j.read(j.first) }},
		"told first":    {func(j *joinFixture) { j.read(j.first) }, (*joinFixture).starts},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			j := joining(t, true)
			j.join("second", "two", 1)
			steps[0](j)
			// The second of these is taken only once the first is dealt with.
			j.join("third", "three", 1)
			j.join("fourth", "four", 1)
			assert.Empty(t, j.p.conv.sent)
			steps[1](j)
			for _, text := range []string{"two", "three", "four"} {
				m := j.received()
				assert.Equal(t, text, m.Text)
				j.read(m)
			}
			j.ends()
			j.over()
		})
	}
}

func TestAJoinIsTheNextTurnIfTheHarnessNeverTells(t *testing.T) {
	t.Parallel()
	for name, scoped := range map[string]bool{"scoped": true, "not": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			j := joining(t, scoped)
			j.starts()
			require.NoError(t, j.direct(Queue, "other", "Something else.", 1))
			j.join("second", "But change", 1)
			j.join("third", "nothing yet.", 1)
			j.says("Fixed.")
			assert.Empty(t, j.p.conv.sent)
			j.ends()
			next := j.received()
			assert.Equal(t, "But change nothing yet.", next.Text, "together, and before what was asked separately")
			assert.False(t, next.MidTurnOnly)
			assert.Equal(t, int64(3), j.Status(j.id).TurnID)
			j.starts()
			j.says("I had already.")
			j.ends()
			assert.Equal(t, "Something else.", j.received().Text)
			j.starts()
			j.ends()
			j.over()
			assert.Equal(t, map[string]int64{"Fixed.": 1, "I had already.": 3}, j.answers())
		})
	}
}

// The turn ended before the model could be given it. Codex then drops it, and
// Claude Code begins a turn with it by itself.
func TestAJoinThatCameTooLateIsTheNextTurn(t *testing.T) {
	t.Parallel()
	for name, scoped := range map[string]bool{"codex": true, "claude": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			j := joining(t, scoped)
			j.read(j.first)
			j.starts()
			j.join("second", "Add ten.", 1)
			second := j.received()
			j.says("56")
			j.ends()
			if scoped {
				second = j.received()
				assert.Equal(t, "Add ten.", second.Text)
				assert.False(t, second.MidTurnOnly)
			}
			j.read(second)
			j.starts()
			assert.Equal(t, int64(2), j.Status(j.id).TurnID)
			j.join("third", "And two.", 2)
			third := j.received()
			j.read(third)
			j.says("68")
			j.ends()
			j.over()
			assert.Equal(t, map[string]int64{"56": 1, "68": 2}, j.answers())
		})
	}
}

func TestAJoinToAWaitingPromptGoesWithIt(t *testing.T) {
	t.Parallel()
	j := joining(t, true)
	j.read(j.first)
	j.starts()
	require.NoError(t, j.direct(Queue, "next", "Merge it.", 1))
	require.NoError(t, j.direct(Queue, "last", "Then rest.", 1))
	j.join("more", "Only if it passes.", 2)
	assert.Equal(t, []int64{2, 4, 3}, j.Status(j.id).Queued)
	require.ErrorIs(t, j.direct(Join, "gone", "x", 99), conversation.ErrUnavailable)
	j.ends()
	assert.Equal(t, "Merge it. Only if it passes.", j.received().Text)
	require.ErrorIs(t, j.direct(Join, "late", "x", 1), conversation.ErrUnavailable, "its turn is over")
	j.starts()
	j.ends()
	assert.Equal(t, "Then rest.", j.received().Text)
	j.starts()
	j.ends()
	j.over()
}

func TestJoinsAreBounded(t *testing.T) {
	t.Parallel()
	j := joining(t, true)
	for i := range QueueLimit {
		j.join(string(rune('a'+i)), "more", 1)
	}
	require.ErrorIs(t, j.direct(Join, "extra", "more", 1), ErrCapacity)
	j.turn.Cancel()
	require.ErrorIs(t, j.turn.Wait(), context.Canceled)
	assert.Contains(t, j.rows(j.id)[QueueLimit+1].Body, "follow-ups cancelled")
}

func TestAJoinWithAUsedRequestIDChangesNothing(t *testing.T) {
	t.Parallel()
	j := joining(t, true)
	j.read(j.first)
	j.starts()
	require.ErrorIs(t, j.direct(Join, "first", "Something else.", 1), conversation.ErrConflict)
	assert.Empty(t, j.Status(j.id).Queued)
	j.ends()
	j.over()
}

// The agent is gone, but what the user said is still in the chat.
func TestAJoinIsKeptWhenTheHarnessExits(t *testing.T) {
	t.Parallel()
	for name, steps := range map[string][2]func(*joinFixture){
		"as it is joined": {func(j *joinFixture) { j.read(j.first); j.starts() }, func(*joinFixture) {}},
		"as it is passed": {(*joinFixture).starts, func(j *joinFixture) { j.read(j.first) }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			j := joining(t, true)
			steps[0](j)
			j.p.conv.exited.Store(true)
			j.join("second", "But change nothing yet.", 1)
			steps[1](j)
			require.ErrorIs(t, j.turn.Wait(), harness.ErrExited)
			rows := j.rows(j.id)
			assert.Equal(t, "But change nothing yet.", rows[1].Body)
			assert.Equal(t, "system", rows[len(rows)-1].Role)
		})
	}
}
