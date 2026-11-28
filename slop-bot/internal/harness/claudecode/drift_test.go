package claudecode

import (
	"bufio"
	"io"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/rpcdriver"
)

// observing decodes lines through a Wire that records what the codec
// reports about the protocol.
func observing(t *testing.T, lines ...string) (versions, unknown []string) {
	t.Helper()
	w := rpcdriver.NewWire(io.Discard).Observe(
		func(v string) { versions = append(versions, v) },
		func(k string) { unknown = append(unknown, k) })
	c := &codec{}
	for _, l := range lines {
		_, err := c.Decode([]byte(l), w)
		require.NoError(t, err)
	}
	return versions, unknown
}

func TestARecordedTurnHasNothingUnknown(t *testing.T) {
	t.Parallel()
	f, err := os.Open("testdata/turn_with_tool.jsonl")
	require.NoError(t, err)
	defer func() { _ = f.Close() }()
	var lines []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	_, unknown := observing(t, lines...)
	assert.Empty(t, unknown)
}

func TestInitReportsTheVersionAndAnUnknownRecordIsCounted(t *testing.T) {
	t.Parallel()
	versions, unknown := observing(t,
		`{"type":"system","subtype":"init","claude_code_version":"2.1.332"}`,
		`{"type":"turn_finished"}`)
	assert.Equal(t, []string{"2.1.332"}, versions)
	assert.Equal(t, []string{"turn_finished"}, unknown)
}

// A result too long to read: its outcome comes before its text.
func TestAnOversizedResultStillEndsTheTurn(t *testing.T) {
	t.Parallel()
	c := &codec{}
	decodeAll(t, c, `{"type":"system","subtype":"init"}`)
	evs, err := c.Oversized([]byte(`{"type":"result","subtype":"success","is_error":false,"result":"an enormous answ`), nil)
	require.NoError(t, err)
	require.NotEmpty(t, evs)
	ended := evs[len(evs)-1]
	assert.Equal(t, harness.TurnEnded, ended.Kind)
	assert.Equal(t, harness.TurnCompleted, ended.Outcome)
}

// An oversized record with no field whole before the cut says nothing.
func TestAnOversizedRecordWithNothingWholeSaysNothing(t *testing.T) {
	t.Parallel()
	evs, err := (&codec{}).Oversized([]byte(`{"type":"resu`), nil)
	require.NoError(t, err)
	assert.Empty(t, evs)
}
