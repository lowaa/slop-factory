package agentfsm

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

// awaiting is an agent in a turn its harness has asked permission in.
func awaiting(t testing.TB) *harnessRun {
	t.Helper()
	r := working(t)
	r.fire(PermissionAsked{r.conv()})
	require.Equal(t, AwaitingPermission, r.leaf())
	return r
}

func TestAPermissionRequestPutsTheAgentInWaitingUser(t *testing.T) {
	t.Parallel()
	r := awaiting(t)
	assert.Equal(t, []string{"asked the user for permission"}, r.names())
	recorded, ok := ToAgentState(r.leaf())
	require.True(t, ok)
	assert.Equal(t, state.StateWaitingUser, recorded, "status shows it as needing the user")
	assert.True(t, r.m.Is(Turning), "the turn is still running")
}

func TestAnAgentAwaitingPermissionIsNeverStalled(t *testing.T) {
	t.Parallel()
	r := awaiting(t)
	r.names()
	r.fire(StallDue{When: now(), After: time.Hour})
	assert.Equal(t, AwaitingPermission, r.leaf())
	assert.Empty(t, r.names())
}

func TestTheTurnGoesOnOnceEveryRequestHasClosed(t *testing.T) {
	t.Parallel()
	r := awaiting(t)
	r.fire(PermissionAsked{r.conv()})
	r.names()

	r.fire(PermissionClosed{Conv: r.conv(), Pending: 1})
	assert.Equal(t, AwaitingPermission, r.leaf(), "one still waits on the user")
	r.fire(PermissionClosed{Conv: r.conv(), Refining: true})
	assert.Equal(t, Refining, r.leaf(), "back to refining or working, as the ticket is")
	assert.Equal(t, []string{"permission request closed"}, r.names())

	r.fire(StallDue{When: now(), After: time.Hour})
	assert.Equal(t, Stalled, r.leaf(), "stallable again")
}

func TestAStaleConversationsRequestIsDropped(t *testing.T) {
	t.Parallel()
	r := working(t)
	stale := Conv{When: now(), Gen: r.gen(GenConv) - 1}
	r.fire(PermissionAsked{stale})
	assert.Equal(t, Working, r.leaf())

	r = awaiting(t)
	r.fire(PermissionClosed{Conv: stale})
	assert.Equal(t, AwaitingPermission, r.leaf(), "only the running conversation's close counts")
}

func TestARequestOutsideTheAgentsTurnIsDropped(t *testing.T) {
	t.Parallel()
	r := restored(t, withConv(newCtx()), Idle)
	r.fire(PermissionAsked{r.conv()})
	assert.Equal(t, Idle, r.leaf())

	r = joined(t)
	r.fire(TurnStarted{Conv: r.conv()})
	r.fire(PermissionAsked{r.conv()})
	assert.Equal(t, Attached, r.leaf(), "a person's turn is theirs")
}

func TestATurnEndingWhileAwaitingSettles(t *testing.T) {
	t.Parallel()
	r := awaiting(t)
	r.endTurn(harness.TurnInterrupted, SettleFacts{Outcome: harness.TurnInterrupted})
	assert.Equal(t, Idle, r.leaf())
	assert.True(t, r.m.Is(NoTurn))
}

func TestAnExitWhileAwaitingIsAnExit(t *testing.T) {
	t.Parallel()
	r := awaiting(t)
	r.fire(HarnessExited{Conv: r.conv(), Code: 1, Err: "boom"})
	assert.Equal(t, Crashed, r.leaf())
}

func TestAnAgentAwaitingPermissionIsNotParkable(t *testing.T) {
	t.Parallel()
	r := awaiting(t)
	assert.False(t, parkable(r.m.Context(), r.m))
}
