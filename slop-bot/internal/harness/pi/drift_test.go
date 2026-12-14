package pi

import (
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness/rpcdriver"
)

func unknownIn(t *testing.T, lines ...string) []string {
	t.Helper()
	var unknown []string
	w := rpcdriver.NewWire(io.Discard).Observe(&rpcdriver.Observer{Unknown: func(k string) { unknown = append(unknown, k) }})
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

// A record pi sends that can't be read at all is an error for the kit to
// count, as is a message_end whose message can't be; an extension's error
// is only logged, and an assistant message with content of another shape
// says nothing.
func TestRecordsThatCantBeReadAreErrorsOrNothing(t *testing.T) {
	t.Parallel()
	w := rpcdriver.NewWire(io.Discard)
	for name, line := range map[string]string{
		"not JSON":           `{"type":`,
		"a message not read": `{"type":"message_end","message":"text"}`,
	} {
		_, err := testCodec().Decode([]byte(line), w)
		assert.Error(t, err, name)
	}
	for name, line := range map[string]string{
		"an extension's error": `{"type":"extension_error","event":"session_start","error":"boom"}`,
		"content not blocks":   `{"type":"message_end","message":{"role":"assistant","content":"fine","stopReason":"stop"}}`,
	} {
		evs, err := testCodec().Decode([]byte(line), w)
		require.NoError(t, err, name)
		assert.Empty(t, evs, name)
	}
}
