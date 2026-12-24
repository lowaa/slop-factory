package rpcdriver_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/rpcdriver"
	"github.com/lowaa/slop-factory/harness/rpcdriver/rpctest"
)

// holdCodec writes each message's text, and does what the harness's lines
// say: "start", "end:<outcome>", "hold:<text>" (the harness refused that
// message), "retry" (it can take what is held).
type holdCodec struct {
	mu   sync.Mutex
	sent map[string]*harness.Message
	wire *rpcdriver.Wire
	// failing fails every Send, as a write to a harness that has gone does.
	failing bool
}

func (c *holdCodec) Open(_ context.Context, w *rpcdriver.Wire, _ func(context.Context) ([]byte, error)) (string, error) {
	c.mu.Lock()
	c.wire = w
	c.mu.Unlock()
	return "id", nil
}

func (c *holdCodec) Send(_ context.Context, w *rpcdriver.Wire, msg *harness.Message, _ bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.failing {
		return errors.New("broken pipe")
	}
	c.sent[msg.Text] = msg
	return w.WriteMessage([]byte(msg.Text), msg)
}

func (c *holdCodec) Interrupt(_ context.Context, w *rpcdriver.Wire) error {
	return w.WriteLine([]byte("interrupt"))
}

func (c *holdCodec) Decode(line []byte, w *rpcdriver.Wire) ([]harness.Event, error) {
	verb, arg, _ := strings.Cut(string(line), ":")
	switch verb {
	case "start":
		return []harness.Event{{Kind: harness.TurnStarted}}, nil
	case "end":
		return []harness.Event{{Kind: harness.UsageReport}, {Kind: harness.TurnEnded, Outcome: harness.TurnOutcome(arg)}}, nil
	case "hold":
		c.mu.Lock()
		msg := c.sent[arg]
		c.mu.Unlock()
		w.Hold(msg)
	case "retry":
		w.Retry()
	}
	return nil, nil
}

// Oversized implements rpcdriver.Oversizer: a line cut off still says
// what it starts with.
func (c *holdCodec) Oversized(prefix []byte, w *rpcdriver.Wire) ([]harness.Event, error) {
	verb, _, _ := strings.Cut(string(prefix), " ")
	return c.Decode([]byte(verb), w)
}

func (c *holdCodec) fail() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.failing = true
}

type holdConv struct {
	t     *testing.T
	codec *holdCodec
	conv  *rpcdriver.Conversation
	p     *rpctest.Peer
	evs   *rpctest.Events
}

// maxLine bounds a line, so a test can send one too long to read whole.
const maxLine = 1024

// inTurn is a conversation in a turn "one" started, with "two" held.
func inTurn(t *testing.T) *holdConv {
	t.Helper()
	codec := &holdCodec{sent: map[string]*harness.Message{}}
	conv, p := rpctest.Start(t, &rpcdriver.Options{Codec: codec, MaxLine: maxLine}, nil)
	c := &holdConv{t: t, codec: codec, conv: conv, p: p, evs: rpctest.NewEvents(t, conv)}
	c.send("one")
	c.send("two")
	// Lines are decoded in order: the start's event says the hold is in.
	c.p.Write("hold:two", "start")
	require.Equal(t, harness.TurnStarted, c.next().Kind)
	return c
}

func (c *holdConv) send(text string) {
	c.t.Helper()
	require.NoError(c.t, c.conv.Send(context.Background(), &harness.Message{Text: text}))
	assert.Equal(c.t, text, string(c.p.Recv()))
}

func (c *holdConv) next() harness.Event {
	c.t.Helper()
	return c.evs.Next(harness.TurnStarted, harness.TurnEnded)
}

func (c *holdConv) undelivered() []string {
	var out []string
	for _, m := range c.conv.Undelivered() {
		out = append(out, m.Text)
	}
	return out
}

func TestAMessageHeldAgainAtTheSettleLetsTheTurnEnd(t *testing.T) {
	t.Parallel()
	c := inTurn(t)
	c.p.Write("end:" + string(harness.TurnCompleted))
	assert.Equal(t, "two", string(c.p.Recv()), "resent at the settle")
	c.p.Write("hold:two")
	end := c.next()
	require.Equal(t, harness.TurnEnded, end.Kind, "held back until the resend's fate was known")
	assert.Equal(t, harness.TurnCompleted, end.Outcome)
	assert.Equal(t, []string{"two"}, c.undelivered())

	require.NoError(t, c.conv.Send(context.Background(), &harness.Message{Text: "three"}))
	assert.Equal(t, "two", string(c.p.Recv()), "held messages go ahead of the next Send's")
	assert.Equal(t, "three", string(c.p.Recv()))
}

func TestATurnEndFromTheCodecsOwnStepResendsWhatIsHeld(t *testing.T) {
	t.Parallel()
	c := inTurn(t)
	// A timer out of band, as a prompt's answer timeout is: not inside a
	// Decode call, where the conversation already holds its permission lock.
	c.codec.wire.EmitStep(func() []harness.Event {
		return []harness.Event{{Kind: harness.TurnEnded, Outcome: harness.TurnCompleted}}
	})
	assert.Equal(t, "two", string(c.p.Recv()), "a resend from a turn end the codec reported itself")
	c.p.Write("hold:two")
	end := c.next()
	require.Equal(t, harness.TurnEnded, end.Kind, "held back until the resend's fate was known")
	assert.Equal(t, harness.TurnCompleted, end.Outcome)
}

func TestAFailedTurnSaysSoAndItsHeldMessagesStartTheNext(t *testing.T) {
	t.Parallel()
	c := inTurn(t)
	c.p.Write("end:" + string(harness.TurnFailed))
	end := c.next()
	require.Equal(t, harness.TurnEnded, end.Kind)
	assert.Equal(t, harness.TurnFailed, end.Outcome, "the core acts on a failure: it isn't hidden")
	assert.Equal(t, "two", string(c.p.Recv()))
	c.p.Write("start")
	assert.Equal(t, harness.TurnStarted, c.next().Kind)
}

func TestAnInterruptedTurnKeepsWhatItHeldForTheNextSend(t *testing.T) {
	t.Parallel()
	c := inTurn(t)
	require.NoError(t, c.conv.Interrupt(context.Background()))
	assert.Equal(t, "interrupt", string(c.p.Recv()))
	c.p.Write("end:" + string(harness.TurnInterrupted))
	assert.Equal(t, harness.TurnInterrupted, c.next().Outcome)
	assert.Equal(t, []string{"two"}, c.undelivered(), "an interrupt doesn't restart the agent")
	require.NoError(t, c.conv.Send(context.Background(), &harness.Message{Text: "three"}))
	assert.Equal(t, "two", string(c.p.Recv()))
	assert.Equal(t, "three", string(c.p.Recv()))
}

func TestASendAfterAnInterruptStartsTheNextTurnWithWhatIsHeld(t *testing.T) {
	t.Parallel()
	c := inTurn(t)
	require.NoError(t, c.conv.Interrupt(context.Background()))
	assert.Equal(t, "interrupt", string(c.p.Recv()))
	require.NoError(t, c.conv.Send(context.Background(), &harness.Message{Text: "three"}))
	assert.Equal(t, "two", string(c.p.Recv()))
	assert.Equal(t, "three", string(c.p.Recv()))
	c.p.Write("hold:two", "hold:three", "end:"+string(harness.TurnInterrupted))
	assert.Equal(t, harness.TurnInterrupted, c.next().Outcome)
	assert.Equal(t, "two", string(c.p.Recv()), "stop, do this instead")
	assert.Equal(t, "three", string(c.p.Recv()))
}

func TestAResendThatCantBeWrittenStaysHeldAndTheTurnEnds(t *testing.T) {
	t.Parallel()
	c := inTurn(t)
	c.codec.fail()
	c.p.Write("end:" + string(harness.TurnCompleted))
	end := c.next()
	require.Equal(t, harness.TurnEnded, end.Kind, "nothing was resent, so nothing will end the turn but this")
	assert.Equal(t, harness.TurnCompleted, end.Outcome)
	assert.Equal(t, []string{"two"}, c.undelivered())
}

// A Send whose held message can't be written sends nothing more: the held
// message stays held, and the Send's own is the caller's (the error).
func TestASendWhoseHeldMessageCantBeWrittenFails(t *testing.T) {
	t.Parallel()
	c := inTurn(t)
	c.codec.fail()
	require.Error(t, c.conv.Send(context.Background(), &harness.Message{Text: "three"}))
	assert.Equal(t, []string{"two"}, c.undelivered())
}

func TestARetrySendsWhatIsHeldMidTurn(t *testing.T) {
	t.Parallel()
	c := inTurn(t)
	c.p.Write("retry")
	assert.Equal(t, "two", string(c.p.Recv()))
	c.p.Write("end:" + string(harness.TurnCompleted))
	assert.Equal(t, harness.TurnEnded, c.next().Kind, "nothing held: the turn ends")
}

func TestTheBridgedTurnWaitsForEveryResentMessage(t *testing.T) {
	t.Parallel()
	c := inTurn(t)
	require.NoError(t, c.conv.Send(context.Background(), &harness.Message{Text: "three"}))
	assert.Equal(t, "two", string(c.p.Recv()))
	assert.Equal(t, "three", string(c.p.Recv()))
	c.p.Write("hold:two", "hold:three", "end:"+string(harness.TurnCompleted))
	assert.Equal(t, "two", string(c.p.Recv()))
	assert.Equal(t, "three", string(c.p.Recv()))
	// two is refused again, but three's run carries the turn on, and its
	// end resends two.
	c.p.Write("hold:two", "start", "end:"+string(harness.TurnCompleted))
	assert.Equal(t, "two", string(c.p.Recv()))
	c.p.Write("start", "end:"+string(harness.TurnCompleted))
	c.p.Exit()
	var turns []harness.EventKind
	for _, ev := range c.evs.Drain(harness.TurnStarted, harness.TurnEnded) {
		turns = append(turns, ev.Kind)
	}
	assert.Equal(t, []harness.EventKind{harness.TurnEnded}, turns, "one turn, from one's start to two's run's end")
}

// A retry can come on a line too long to read whole (pi's compaction_end
// carries its summary).
func TestARetryOnAnOversizedLineSendsWhatIsHeld(t *testing.T) {
	t.Parallel()
	c := inTurn(t)
	c.p.Write("retry " + strings.Repeat("x", 2*maxLine))
	assert.Equal(t, "two", string(c.p.Recv()))
}
