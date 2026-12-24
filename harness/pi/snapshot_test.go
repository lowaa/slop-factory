package pi

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/rpcdriver"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

const (
	agentStartLine    = `{"type":"agent_start"}`
	compactionStart   = `{"type":"compaction_start"}`
	compactionEndLine = `{"type":"compaction_end","aborted":false}`
	settledLine       = `{"type":"agent_settled","aborted":false}`
	failedMessageEnd  = `{"type":"message_end","message":{"role":"assistant","stopReason":"error","errorMessage":"overloaded","content":[],"usage":{"input":10,"output":1,"cost":{"total":0.5}}}}`
)

// A codec mid-run, with a message awaiting pi's answer, a compaction under
// way and a failure so far, is the same codec once carried to a bare one:
// the answer, held message, usage, failure and request ids carry on as they
// would have.
func TestTheCodecsStateCarriesOverToABareCodec(t *testing.T) {
	t.Parallel()
	var answers []string
	h := &Harness{answered: func(text, d string) { answers = append(answers, text+":"+d) }}
	h.Logger = slog.New(slog.DiscardHandler)

	old := h.newCodec("sess-1", false)
	var sent bytes.Buffer
	steer := &harness.Message{From: ident.AgentPrincipal("t1-a", "t1"), Text: "steer", IDs: []int64{7}}
	require.NoError(t, old.Send(t.Context(), rpcdriver.NewWire(&sent), steer, true))
	var cmd command
	require.NoError(t, json.Unmarshal(sent.Bytes(), &cmd))
	decodeAll(t, old, nil, agentStartLine, failedMessageEnd, compactionStart)
	state, err := old.Snapshot()
	require.NoError(t, err)
	old.mu.Lock()
	for _, p := range old.prompts {
		old.suspendPromptLocked(p)
	}
	old.mu.Unlock()

	q := h.bareCodec()
	restored, err := q.Restore(state)
	require.NoError(t, err)
	assert.Empty(t, restored)
	assert.Equal(t, "sess-1", q.id)

	var held bytes.Buffer
	w, got := holds(&held)
	evs := decodeAll(t, q, w, response(cmd.ID, `"success":false,"error":"busy"`))
	assert.Empty(t, evs, "the run goes on: no turn of its own for a refusal")
	require.Len(t, got.msgs, 1, "the refused message is held to be sent again")
	assert.Equal(t, steer, got.msgs[0])
	assert.Equal(t, []string{"steer:"}, answers)

	decodeAll(t, q, w, compactionEndLine)
	assert.Equal(t, 1, got.retries, "the compaction was under way")

	assert.Empty(t, decodeAll(t, q, w, agentStartLine), "mid-run: no second TurnStarted")
	evs = decodeAll(t, q, w, settledLine)
	require.Equal(t, []harness.EventKind{harness.UsageReport, harness.TurnEnded}, kinds(evs))
	assert.Equal(t, &harness.Usage{InputTokens: 10, OutputTokens: 1, CostUSD: 0.5, CostEstimated: true}, evs[0].Usage, "usage since the run began")
	assert.Equal(t, harness.TurnFailed, evs[1].Outcome)
	assert.Equal(t, "overloaded", evs[1].Text)

	assert.Equal(t, "slop-bot-2", q.nextID(), "request ids carry on")
}

// A compaction outside a run is why pi refuses a message: carried over, the
// refusal is still held rather than failing a turn.
func TestACompactionOutsideARunCarriesOver(t *testing.T) {
	t.Parallel()
	h := &Harness{}
	h.Logger = slog.New(slog.DiscardHandler)
	old := h.newCodec("sess-1", false)
	id := sent(t, old)
	decodeAll(t, old, nil, compactionStart)
	state, err := old.Snapshot()
	require.NoError(t, err)
	old.mu.Lock()
	for _, p := range old.prompts {
		old.suspendPromptLocked(p)
	}
	old.mu.Unlock()

	q := h.bareCodec()
	_, err = q.Restore(state)
	require.NoError(t, err)
	w, got := holds(nil)
	assert.Empty(t, decodeAll(t, q, w, response(id, `"success":false,"error":"compacting"`)))
	require.Len(t, got.msgs, 1)
	assert.Equal(t, "hi", got.msgs[0].Text)
}

func TestRestoreRefusesAHandoffWithNoSession(t *testing.T) {
	t.Parallel()
	_, err := (&Harness{}).bareCodec().Restore(json.RawMessage(`{}`))
	require.Error(t, err)
}
