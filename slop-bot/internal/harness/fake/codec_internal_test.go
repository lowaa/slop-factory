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
