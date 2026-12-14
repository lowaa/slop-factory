package codex

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness/rpcdriver"
)

// observed is a fixture whose Wire records what the codec reports about
// the protocol.
func observed(t *testing.T) (f *fixture, versions, unknown *[]string) {
	t.Helper()
	f = newFixture(t, nil)
	versions, unknown = &[]string{}, &[]string{}
	f.w.Observe(&rpcdriver.Observer{
		Version: func(v string) { *versions = append(*versions, v) },
		Unknown: func(k string) { *unknown = append(*unknown, k) },
	})
	return f, versions, unknown
}

func TestTheHandshakeReportsCodexsVersion(t *testing.T) {
	t.Parallel()
	f, versions, _ := observed(t)
	f.open()
	assert.Equal(t, []string{"0.172.0"}, *versions, "from the userAgent, not the client's own version")
}

func TestRecordedTurnsHaveNothingUnknown(t *testing.T) {
	t.Parallel()
	f, _, unknown := observed(t)
	f.open()
	f.send("Reply PONG")
	newPlayer(t, f.p, "turn_completed").decode(f.c, f.w, nil)
	assert.Empty(t, *unknown)
}

func TestAnUnknownMethodIsCounted(t *testing.T) {
	t.Parallel()
	f, _, unknown := observed(t)
	f.open()
	_, err := f.c.Decode([]byte(`{"method":"turn/finished","params":{"threadId":"`+thread+`"}}`), f.w)
	require.NoError(t, err)
	assert.Equal(t, []string{"turn/finished"}, *unknown)
}
