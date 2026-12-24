package pi

import (
	"context"
	"testing"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/rpcdriver"
	"github.com/lowaa/slop-factory/harness/rpcdriver/rpctest"
)

// These drive pi's codec inside a real conversation, the test playing pi:
// what a message pi refuses comes to, as harness.Conversation shows it.

const (
	busy         = `"success":false,"error":"busy"`
	compactBusy  = `"success":false,"error":"Cannot submit a prompt while compaction is in progress"`
	started      = `"success":true,"data":{"disposition":"started"}`
	compactStart = `{"type":"compaction_start","reason":"threshold"}`
	compactEnd   = `{"type":"compaction_end","reason":"threshold","aborted":false}`
	compactAbort = `{"type":"compaction_end","reason":"threshold","aborted":true}`
	abortSettled = `{"type":"agent_settled","aborted":true}`
)

type piConv struct {
	t    *testing.T
	conv *rpcdriver.Conversation
	p    *rpctest.Peer
	evs  *rpctest.Events
}

func startConv(t *testing.T) *piConv {
	t.Helper()
	return startConvWith(t, testCodec(), clock.Real{})
}

func startConvWith(t *testing.T, c *codec, clk clock.Clock) *piConv {
	t.Helper()
	conv, p := rpctest.Start(t, &rpcdriver.Options{Codec: c, Clock: clk}, func(p *rpctest.Peer) {
		var cmd command
		p.RecvJSON(&cmd)
		require.Equal(t, "get_state", cmd.Type)
		p.Write(`{"id":"` + cmd.ID + `","type":"response","command":"get_state","success":true,` +
			`"data":{"sessionId":"probe-0001","model":{"provider":"p","id":"m"}}}`)
	})
	return &piConv{t: t, conv: conv, p: p, evs: rpctest.NewEvents(t, conv)}
}

// send sends text, returning the prompt pi read.
func (c *piConv) send(text string) command {
	c.t.Helper()
	require.NoError(c.t, c.conv.Send(context.Background(), &harness.Message{Text: text, IDs: []int64{int64(len(text))}}))
	return c.prompt(text)
}

// prompt is the next command pi reads, a prompt carrying text.
func (c *piConv) prompt(text string) command {
	c.t.Helper()
	var cmd command
	c.p.RecvJSON(&cmd)
	require.Equal(c.t, "prompt", cmd.Type)
	require.Equal(c.t, text, cmd.Message)
	return cmd
}

func (c *piConv) answer(cmd command, body string) { c.p.Write(response(cmd.ID, body)) }

// turn is the next turn event, or a Text.
func (c *piConv) turn() harness.Event {
	c.t.Helper()
	return c.evs.Next(harness.TurnStarted, harness.TurnEnded, harness.Text)
}

func text(s string) string {
	return `{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"` + s + `"}],"stopReason":"stop"}}`
}

// running is a conversation in a run started by "one".
func running(t *testing.T) *piConv {
	t.Helper()
	c := startConv(t)
	c.answer(c.send("one"), started)
	c.p.Write(agentStart)
	require.Equal(t, harness.TurnStarted, c.turn().Kind)
	return c
}

func stopping(c *piConv) <-chan error {
	done := make(chan error, 1)
	go func() { done <- c.conv.Stop(context.Background(), false) }()
	return done
}

func TestARefusedMessageIsResentAtTheSettleInTheSameTurn(t *testing.T) {
	t.Parallel()
	c := running(t)
	c.answer(c.send("two"), busy)
	stop := stopping(c)
	c.p.Write(text("a"), settled)
	// A Stop waits through the settle: the resend reaches pi, stdin open.
	c.answer(c.prompt("two"), started)
	c.p.Write(agentStart, text("b"), settled)

	assert.Equal(t, "a", c.turn().Text)
	assert.Equal(t, "b", c.turn().Text, "no turn end between the two runs")
	end := c.turn()
	assert.Equal(t, harness.TurnEnded, end.Kind)
	assert.Equal(t, harness.TurnCompleted, end.Outcome)
	c.p.Closed()
	c.p.Exit()
	require.NoError(t, <-stop)
}

func TestAMessageRefusedAgainAtTheSettleEndsTheTurnAndWaitsForCompaction(t *testing.T) {
	t.Parallel()
	c := running(t)
	c.answer(c.send("two"), busy)
	c.p.Write(settled)
	again := c.prompt("two")
	c.p.Write(compactStart)
	c.answer(again, compactBusy)
	end := c.turn()
	require.Equal(t, harness.TurnEnded, end.Kind)
	assert.Equal(t, harness.TurnCompleted, end.Outcome, "the run itself completed")

	c.p.Write(compactEnd)
	c.answer(c.prompt("two"), started)
	c.p.Write(agentStart, settled)
	assert.Equal(t, harness.TurnStarted, c.turn().Kind)
	assert.Equal(t, harness.TurnEnded, c.turn().Kind)
}

func TestAMessageRefusedWhileCompactingMidRunIsResentWhenItEnds(t *testing.T) {
	t.Parallel()
	c := running(t)
	c.p.Write(compactStart)
	c.answer(c.send("two"), compactBusy)
	c.p.Write(compactEnd)
	c.answer(c.prompt("two"), `"success":true,"data":{"disposition":"queued"}`)
	c.p.Write(settled)
	end := c.turn()
	assert.Equal(t, harness.TurnEnded, end.Kind)
	// Sent once: the next Send's prompt is the next thing pi reads.
	c.send("three")
}

func TestAnInterruptDoesntRestartTheAgentWithAHeldMessage(t *testing.T) {
	t.Parallel()
	c := running(t)
	c.answer(c.send("two"), busy)
	require.NoError(t, c.conv.Interrupt(context.Background()))
	var abort command
	c.p.RecvJSON(&abort)
	require.Equal(t, "abort", abort.Type)
	c.p.Write(abortSettled)
	end := c.turn()
	require.Equal(t, harness.TurnEnded, end.Kind)
	assert.Equal(t, harness.TurnInterrupted, end.Outcome)

	// Nothing was resent: the next Send's prompts are the next pi reads,
	// the held message first.
	require.NoError(t, c.conv.Send(context.Background(), &harness.Message{Text: "three"}))
	c.prompt("two")
	c.prompt("three")
}

func TestAMessageRefusedWhileCompactingOutsideARunIsResentWhenItEnds(t *testing.T) {
	t.Parallel()
	c := startConv(t)
	c.p.Write(compactStart)
	c.answer(c.send("one"), compactBusy)
	stop := stopping(c)
	c.p.Write(compactEnd)
	c.answer(c.prompt("one"), started)
	c.p.Write(agentStart, settled)
	assert.Equal(t, harness.TurnStarted, c.turn().Kind)
	assert.Equal(t, harness.TurnEnded, c.turn().Kind)
	c.p.Closed()
	c.p.Exit()
	require.NoError(t, <-stop)
}

// The Send opened a turn, and no run will close it: without a turn end, a
// graceful Stop (attach --now) would wait for ever.
func TestAnInterruptedCompactionEndsTheTurnOfAMessageItHeld(t *testing.T) {
	t.Parallel()
	c := startConv(t)
	c.p.Write(compactStart)
	c.answer(c.send("one"), compactBusy)
	stop := stopping(c)
	c.p.Write(compactAbort)
	assert.Equal(t, harness.TurnStarted, c.turn().Kind)
	end := c.turn()
	require.Equal(t, harness.TurnEnded, end.Kind)
	assert.Equal(t, harness.TurnInterrupted, end.Outcome)
	c.p.Closed()
	c.p.Exit()
	require.NoError(t, <-stop)
	assert.Equal(t, []string{"one"}, undelivered(c), "never delivered: the core keeps it")
}

func TestAHeldMessageIsUndeliveredWhenPiExits(t *testing.T) {
	t.Parallel()
	c := running(t)
	c.answer(c.send("two"), busy)
	c.p.Exit()
	c.evs.Drain()
	assert.Equal(t, []string{"two"}, undelivered(c))
}

func undelivered(c *piConv) []string {
	var out []string
	for _, m := range c.conv.Undelivered() {
		out = append(out, m.Text)
	}
	return out
}
