package codex

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/codex/protocol"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// A codec mid-turn, with a steer in flight, a command running and usage
// counted, carries over to a bare codec the harness makes: the steer's
// response, the turn's end and the usage are handled as they would have
// been, the guard screens for the same agent, and request ids go on.
func TestTheCodecsStateCarriesOverToABareCodec(t *testing.T) {
	t.Parallel()
	g := &fakeGuard{}
	f := guardedFixture(t, g)
	f.c.opts.effort = "low"
	f.send("go")
	var start message
	for _, m := range f.p.sent {
		if m.Method == protocol.MethodTurnStart {
			start = m
		}
	}
	for _, l := range []string{
		`{"id":` + string(start.ID) + `,"result":{"turn":{"id":"t","items":[],"status":"inProgress"}}}`,
		`{"method":"turn/started","params":{"threadId":"` + thread + `","turn":{"id":"t","items":[],"status":"inProgress"}}}`,
		`{"method":"item/started","params":{"threadId":"` + thread + `","item":{"type":"commandExecution","id":"c1"}}}`,
		`{"method":"thread/tokenUsage/updated","params":{"threadId":"` + thread + `","turnId":"t","tokenUsage":{"last":{"inputTokens":100,"cachedInputTokens":40,"outputTokens":7}}}}`,
	} {
		_, err := f.decode([]byte(l))
		require.NoError(t, err)
	}
	f.send("steer")
	steer := f.p.sent[len(f.p.sent)-1]
	require.Equal(t, protocol.MethodTurnSteer, steer.Method)
	state, err := f.c.Snapshot()
	require.NoError(t, err)

	q := newFixture(t, nil)
	q.c = (&Harness{Gate: g}).bareCodec()
	q.c.opts.logger = f.c.opts.logger
	evs, err := q.c.Restore(state)
	require.NoError(t, err)
	assert.Empty(t, evs, "codex has no pending approval to ask again")
	assert.Equal(t, "low", q.c.opts.effort)
	assert.Equal(t, "t", q.c.turnID)

	// The steer was written before the let-go; its response is the next
	// daemon's to see.
	_, err = q.decode([]byte(`{"id":` + string(steer.ID) + `,"result":{"turnId":"t"}}`))
	require.NoError(t, err)
	assert.Empty(t, q.held, "the steer was taken, not held")

	// Screened for the same agent, and answered by the request's own id.
	_, err = q.decode(approvalLine(t, 9, thread, "t"))
	require.NoError(t, err)
	assert.Equal(t, []ident.Principal{ident.AgentPrincipal("a1", "7")}, g.by)
	assert.Equal(t, `{"decision":"accept"}`, q.answers()["9"])

	evs, err = q.decode([]byte(`{"method":"turn/completed","params":{"threadId":"` + thread + `","turn":{"id":"t","items":[],"status":"completed"}}}`))
	require.NoError(t, err)
	assert.Equal(t, []harness.EventKind{harness.ToolEnded, harness.UsageReport, harness.TurnEnded}, kinds(evs), "the open command is closed")
	assert.Equal(t, &harness.Usage{InputTokens: 60, CacheReadTokens: 40, OutputTokens: 7}, evs[1].Usage)

	q.send("next")
	var next protocol.TurnStartParams
	q.p.last(protocol.MethodTurnStart, &next)
	assert.EqualValues(t, "low", next.Effort)
	sent := q.p.sent[len(q.p.sent)-1]
	assert.Greater(t, responseID(sent.ID), responseID(steer.ID), "ids carry on")
}

// A refused steer's decline survives the let-go: the command is declined
// once the reason's response comes to the next daemon.
func TestAPendingRefusalIsDeclinedByTheNextDaemon(t *testing.T) {
	t.Parallel()
	g := &fakeGuard{verdicts: []*harness.ToolVerdict{{Reason: refusal}}}
	f := guardedFixture(t, g)
	_, err := f.c.Decode([]byte(`{"method":"turn/started","params":{"threadId":"`+thread+`","turn":{"id":"t","items":[],"status":"inProgress"}}}`), f.w)
	require.NoError(t, err)
	_, err = f.decode(approvalLine(t, 4, thread, "t"))
	require.NoError(t, err)
	steer := f.p.sent[len(f.p.sent)-1]
	require.Equal(t, protocol.MethodTurnSteer, steer.Method)
	state, err := f.c.Snapshot()
	require.NoError(t, err)

	q := newFixture(t, nil)
	q.c = (&Harness{Gate: g}).bareCodec()
	_, err = q.c.Restore(state)
	require.NoError(t, err)
	_, err = q.c.Decode([]byte(`{"id":`+string(steer.ID)+`,"result":{"turnId":"t"}}`), q.w)
	require.NoError(t, err)
	assert.Equal(t, `{"decision":"decline"}`, q.answers()["4"])
}

// A command the guard is still deciding on can't be carried: nothing in
// the next daemon would answer it.
func TestASessionScreeningACommandIsntLetGo(t *testing.T) {
	t.Parallel()
	g := &blockingGuard{asked: make(chan struct{}), release: make(chan struct{})}
	ws := &harness.Workspace{Agent: "a1", Ticket: "7", Dir: "/ws", Permissive: true}
	f := newFixture(t, (&Harness{Gate: g}).codecOptions(ws, nil))
	f.open()
	_, err := f.c.Decode(approvalLine(t, 4, thread, "t"), f.w)
	require.NoError(t, err)
	<-g.asked
	_, err = f.c.Snapshot()
	require.Error(t, err)

	close(g.release)
	f.c.checks.Wait()
	_, err = f.c.Snapshot()
	require.NoError(t, err, "carried once the guard has answered")
}

func TestAnUnguardedSessionIsntRestoredGuarded(t *testing.T) {
	t.Parallel()
	f := guardedFixture(t, &fakeGuard{})
	state, err := f.c.Snapshot()
	require.NoError(t, err)
	_, err = (&Harness{}).bareCodec().Restore(state)
	require.Error(t, err)

	var s snapshot
	require.NoError(t, json.Unmarshal(state, &s))
	s.Guarded = false
	state, err = json.Marshal(&s)
	require.NoError(t, err)
	c := (&Harness{Gate: &fakeGuard{}}).bareCodec()
	_, err = c.Restore(state)
	require.NoError(t, err)
	assert.Nil(t, c.opts.guard, "the gate is for a guarded agent only")
}
