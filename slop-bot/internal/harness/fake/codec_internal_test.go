package fake

import (
	"bytes"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/rpcdriver"
)

type brokenPipe struct{}

func (brokenPipe) Write([]byte) (int, error) { return 0, errors.New("broken pipe") }

func decodeAll(t *testing.T, c *codec, w *rpcdriver.Wire, lines ...string) []harness.Event {
	t.Helper()
	var evs []harness.Event
	for _, l := range lines {
		got, err := c.Decode([]byte(l), w)
		require.NoError(t, err)
		evs = append(evs, got...)
	}
	return evs
}

// The fake's requests are answered, withdrawn or denied by their id, as
// Claude Code's are.
func TestTheFakesPermissionRequests(t *testing.T) {
	t.Parallel()
	c, w := &codec{}, rpcdriver.NewWire(&bytes.Buffer{})
	evs := decodeAll(t, c, w,
		`{"ev":"permission","id":"r1","tool":"Bash","text":"{}"}`,
		`{"ev":"permission","id":"r2","tool":"Bash","text":"{}"}`,
		`{"ev":"permission_cancel","id":"nope"}`,
		`{"ev":"permission_cancel","id":"r1"}`,
	)
	require.Len(t, evs, 3, "a withdrawal of nothing pending makes nothing")
	assert.Equal(t, "withdrawn", evs[2].Text)

	_, err := c.Answer(w, &harness.PermissionAnswer{ID: "r1"})
	require.ErrorIs(t, err, harness.ErrNoRequest, "withdrawn")
	_, err = c.Answer(rpcdriver.NewWire(brokenPipe{}), &harness.PermissionAnswer{ID: "r2"})
	require.Error(t, err)

	evs = decodeAll(t, c, w, `{"ev":"turn_end","outcome":"completed"}`)
	require.Len(t, evs, 2, "r2, still pending after the failed answer, is denied first")
	assert.Equal(t, harness.PermissionClosed, evs[0].Kind)
	assert.Equal(t, harness.TurnEnded, evs[1].Kind)
}

// A pending request carries over to the next daemon, which asks it again
// and takes its answer.
func TestTheFakesPendingRequestsCarryOver(t *testing.T) {
	t.Parallel()
	c, w := &codec{}, rpcdriver.NewWire(&bytes.Buffer{})
	decodeAll(t, c, w, `{"ev":"permission","id":"r1","tool":"Bash","text":"{}"}`)
	state, err := c.Snapshot()
	require.NoError(t, err)

	next := &codec{}
	evs, err := next.Restore(state)
	require.NoError(t, err)
	require.Len(t, evs, 1)
	assert.Equal(t, harness.PermissionAsked, evs[0].Kind)
	assert.Equal(t, []string{"r1"}, next.Pending())
	evs, err = next.Answer(w, &harness.PermissionAnswer{ID: "r1", Allow: true})
	require.NoError(t, err)
	assert.Equal(t, "answered", evs[0].Text)
	assert.Empty(t, next.Pending())

	_, err = next.Restore([]byte("?"))
	require.Error(t, err)
}

func TestTheFakesOtherEvents(t *testing.T) {
	t.Parallel()
	c, w := &codec{}, rpcdriver.NewWire(&bytes.Buffer{})
	evs := decodeAll(t, c, w,
		`{"ev":"warning","text":"odd"}`,
		`{"ev":"usage","input":3,"output":4}`,
		`{"ev":"turn_end","outcome":"failed","cause":"limit","window":"five_hour"}`,
	)
	require.Len(t, evs, 3)
	assert.Equal(t, harness.Event{Kind: harness.Warning, Text: "odd"}, evs[0])
	assert.Equal(t, &harness.Usage{InputTokens: 3, OutputTokens: 4}, evs[1].Usage)
	assert.Equal(t, harness.FailureLimit, evs[2].Cause)
	assert.Equal(t, "five_hour", evs[2].Limit.Window)
	_, err := c.Decode([]byte(`{"ev":"bogus"}`), w)
	require.ErrorContains(t, err, `unknown event "bogus"`)
}
