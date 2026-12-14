package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/codex/protocol"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/rpcdriver"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/rpcdriver/rpctest"
)

// These drive Codex's codec inside a real conversation, the test playing
// app-server: what a message that can't go at once comes to, as
// harness.Conversation shows it.

type codexConv struct {
	t    *testing.T
	conv *rpcdriver.Conversation
	p    *rpctest.Peer
	evs  *rpctest.Events
}

func startConv(t *testing.T) *codexConv {
	t.Helper()
	f := newFixture(t, nil)
	c := &codexConv{t: t}
	c.conv, c.p = rpctest.Start(t, &rpcdriver.Options{Codec: f.c}, func(p *rpctest.Peer) {
		c.p = p
		c.respond(c.request(protocol.MethodInitialize), `{"userAgent":"codex/0.172.0 (Linux) (slop-bot; 0)"}`)
		c.request(protocol.MethodInitialized)
		c.respond(c.request(protocol.MethodThreadStart), `{"thread":{"id":"`+thread+`"}}`)
	})
	c.evs = rpctest.NewEvents(t, c.conv)
	return c
}

// request is the next message Codex reads, which must be method.
func (c *codexConv) request(method string) *message {
	c.t.Helper()
	var m message
	c.p.RecvJSON(&m)
	require.Equal(c.t, method, m.Method)
	return &m
}

// input is the text a turn/start or turn/steer carries.
func input(t *testing.T, m *message) string {
	t.Helper()
	var p struct {
		Input []protocol.UserInput `json:"input"`
	}
	require.NoError(t, json.Unmarshal(m.Params, &p))
	require.Len(t, p.Input, 1)
	return p.Input[0].Text
}

func (c *codexConv) respond(m *message, result string) {
	c.p.Write(fmt.Sprintf(`{"id":%s,"result":%s}`, m.ID, result))
}

func (c *codexConv) refuse(m *message, text string) {
	c.p.Write(fmt.Sprintf(`{"id":%s,"error":{"code":-32600,"message":%q}}`, m.ID, text))
}

func (c *codexConv) send(text string) {
	c.t.Helper()
	require.NoError(c.t, c.conv.Send(context.Background(), &harness.Message{Text: text, IDs: []int64{int64(len(text))}}))
}

// startTurn takes the turn/start carrying text, and starts turn id.
func (c *codexConv) startTurn(text, id string) {
	c.t.Helper()
	m := c.request(protocol.MethodTurnStart)
	require.Equal(c.t, text, input(c.t, m))
	c.respond(m, `{"turn":{"id":"`+id+`","status":"inProgress"}}`)
	c.p.Write(`{"method":"turn/started","params":{"threadId":"` + thread + `","turn":{"id":"` + id + `","status":"inProgress"}}}`)
}

func (c *codexConv) said(text string) {
	c.p.Write(`{"method":"item/completed","params":{"threadId":"` + thread + `","item":{"type":"agentMessage","id":"m-` + text + `","text":"` + text + `"}}}`)
}

func (c *codexConv) completed(id, status string) {
	c.p.Write(`{"method":"turn/completed","params":{"threadId":"` + thread + `","turn":{"id":"` + id + `","status":"` + status + `"}}}`)
}

func (c *codexConv) turn() harness.Event {
	c.t.Helper()
	return c.evs.Next(harness.TurnStarted, harness.TurnEnded, harness.Text)
}

// running is a conversation in turn t1, started by "one".
func running(t *testing.T) *codexConv {
	t.Helper()
	c := startConv(t)
	c.send("one")
	c.startTurn("one", "t1")
	require.Equal(t, harness.TurnStarted, c.turn().Kind)
	return c
}

func TestAMessageSentWhileATurnStartsIsSteeredIntoIt(t *testing.T) {
	t.Parallel()
	c := startConv(t)
	c.send("one")
	start := c.request(protocol.MethodTurnStart)
	c.send("two")
	c.respond(start, `{"turn":{"id":"t1","status":"inProgress"}}`)
	steer := c.request(protocol.MethodTurnSteer)
	assert.Equal(t, "two", input(t, steer))
	var p protocol.TurnSteerParams
	require.NoError(t, json.Unmarshal(steer.Params, &p))
	assert.Equal(t, "t1", p.ExpectedTurnID)
}

func TestAMessageWaitingOnARefusedTurnStartStartsItsOwn(t *testing.T) {
	t.Parallel()
	c := startConv(t)
	c.send("one")
	start := c.request(protocol.MethodTurnStart)
	c.send("two")
	c.refuse(start, "bad input")
	c.startTurn("two", "t2")
	assert.Equal(t, harness.TurnStarted, c.turn().Kind)
	end := c.turn()
	require.Equal(t, harness.TurnEnded, end.Kind)
	assert.Equal(t, harness.TurnFailed, end.Outcome, "one's turn failed, and says so")
	assert.Equal(t, "bad input", end.Text)
	assert.Equal(t, harness.TurnStarted, c.turn().Kind, "two's turn")
}

func TestARefusedSteerStartsTheNextTurnInTheSameOne(t *testing.T) {
	t.Parallel()
	c := running(t)
	c.send("two")
	steer := c.request(protocol.MethodTurnSteer)
	c.refuse(steer, "no active turn to steer")
	stop := make(chan error, 1)
	go func() { stop <- c.conv.Stop(context.Background(), false) }()
	c.said("a")
	c.completed("t1", "completed")
	// A Stop waits through t1's end: two's turn/start reaches Codex.
	c.startTurn("two", "t2")
	c.said("b")
	c.completed("t2", "completed")

	assert.Equal(t, "a", c.turn().Text)
	assert.Equal(t, "b", c.turn().Text, "no turn end between t1 and t2")
	assert.Equal(t, harness.TurnEnded, c.turn().Kind)
	c.p.Closed()
	c.p.Exit()
	require.NoError(t, <-stop)
}

func TestASteerRefusedAfterItsTurnEndedStartsTheNext(t *testing.T) {
	t.Parallel()
	c := running(t)
	c.send("two")
	steer := c.request(protocol.MethodTurnSteer)
	c.completed("t1", "completed")
	assert.Equal(t, harness.TurnEnded, c.turn().Kind)
	c.refuse(steer, "no active turn to steer")
	c.startTurn("two", "t2")
	assert.Equal(t, harness.TurnStarted, c.turn().Kind)
}

func TestAMessageSentAfterAnInterruptIsTheNextTurn(t *testing.T) {
	t.Parallel()
	c := running(t)
	require.NoError(t, c.conv.Interrupt(context.Background()))
	c.request(protocol.MethodTurnInterrupt)
	c.send("two")
	c.completed("t1", "interrupted")
	end := c.turn()
	require.Equal(t, harness.TurnEnded, end.Kind)
	assert.Equal(t, harness.TurnInterrupted, end.Outcome)
	c.request(protocol.MethodThreadBackgroundTerminalsClean)
	// "Stop, do this instead": not steered into the turn going down.
	c.startTurn("two", "t2")
	assert.Equal(t, harness.TurnStarted, c.turn().Kind)
}

func TestAMessageHeldBehindAnInterruptIsUndeliveredWhenCodexExits(t *testing.T) {
	t.Parallel()
	c := running(t)
	require.NoError(t, c.conv.Interrupt(context.Background()))
	c.request(protocol.MethodTurnInterrupt)
	c.send("two")
	c.p.Exit()
	c.evs.Drain()
	var got []string
	for _, m := range c.conv.Undelivered() {
		got = append(got, m.Text)
	}
	assert.Equal(t, []string{"two"}, got)
}
