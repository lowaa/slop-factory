package claudecode

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// What the codec knows of the session carries over to the next daemon's,
// made bare by the harness: a request pending at the let-go is asked
// again, and answered by its id; the gate screens for the same agent, in
// the same cwd; the turn and the request ids carry on.
func TestTheCodecsStateCarriesOverToABareCodec(t *testing.T) {
	t.Parallel()
	gate := &recordingGate{}
	p := newPermCodec(gate)
	p.c.id = "sess-1"
	evs := p.decode(t, initLine, canUseToolLine("req-1", "touch f.txt"))
	require.NoError(t, p.c.Interrupt(t.Context(), p.w))
	state, err := p.c.Snapshot()
	require.NoError(t, err)

	h := &Harness{Gate: gate}
	q := newPermCodec(nil)
	q.c = h.bareCodec()
	restored, err := q.c.Restore(state)
	require.NoError(t, err)
	require.Len(t, restored, 1)
	assert.Equal(t, harness.PermissionAsked, restored[0].Kind)
	assert.Equal(t, evs[1].Permission, restored[0].Permission)
	assert.Equal(t, []string{"req-1"}, q.c.Pending())
	assert.Equal(t, "sess-1", q.c.id)
	assert.True(t, q.c.inTurn, "mid-turn: the next record starts no turn")
	assert.Equal(t, int64(1), q.c.request.Load())

	closed, err := q.c.Answer(q.w, &harness.PermissionAnswer{ID: "req-1", Allow: true})
	require.NoError(t, err)
	require.Len(t, closed, 1)
	assert.Equal(t, "req-1", q.written(t)[0].Response.RequestID)

	asked := q.decode(t, canUseToolLine("req-2", "ls"))
	require.Len(t, gate.by, 2)
	assert.Equal(t, ident.AgentPrincipal("t1-a", "t1"), gate.by[1], "screened for the same agent")
	require.Len(t, asked, 1, "no second turn start")
	assert.Equal(t, "/work", asked[0].Permission.Cwd)
}
