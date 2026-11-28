package pi

import (
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/rpcdriver"
)

func unknownIn(t *testing.T, lines ...string) []string {
	t.Helper()
	var unknown []string
	w := rpcdriver.NewWire(io.Discard).Observe(func(string) {}, func(k string) { unknown = append(unknown, k) })
	c := testCodec()
	for _, l := range lines {
		_, err := c.Decode([]byte(l), w)
		require.NoError(t, err)
	}
	return unknown
}

func TestRecordedSessionsHaveNothingUnknown(t *testing.T) {
	t.Parallel()
	for _, f := range []string{"turn_with_tool.jsonl", "steer_mid_tool.jsonl", "abort_with_queued_steer.jsonl"} {
		assert.Empty(t, unknownIn(t, fixture(t, f)...), f)
	}
}

func TestAnUnknownRecordIsCounted(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []string{"agent_finished"}, unknownIn(t, agentStart, `{"type":"agent_finished"}`))
}

// A tool's end too long to read (its whole output) still ends the tool.
func TestAnOversizedToolEndStillEndsTheTool(t *testing.T) {
	t.Parallel()
	c := testCodec()
	decodeAll(t, c, nil, agentStart)
	evs, err := c.Oversized([]byte(`{"type":"tool_execution_end","toolCallId":"c1","toolName":"bash","result":{"content":[{"type":"text","text":"lots`), nil)
	require.NoError(t, err)
	assert.Equal(t, []harness.Event{{Kind: harness.ToolEnded, Tool: "bash"}}, evs)
	evs, err = c.Oversized([]byte(`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"lots`), nil)
	require.NoError(t, err)
	assert.Empty(t, evs, "a message cut off says nothing")
}
