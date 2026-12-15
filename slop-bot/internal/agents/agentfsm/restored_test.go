package agentfsm

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
)

// A restored agent attached with its lease gone (a hand-back the daemon
// stopped in before its resume) is moved to starting, and resumes as any
// agent cut off mid-work. The shared exploration has no such seed: outside
// a drain that configuration exists only across a restart.
func TestARestoredInterruptedHandBackResumes(t *testing.T) {
	t.Parallel()
	r := restored(t, newCtx(), Attached)
	assert.Equal(t, []Effect{KickScheduler{}}, r.fire(Restored{When: now()}), "the move alone")
	assert.Equal(t, Starting, r.leaf())
	assert.Equal(t, []string{"an interrupted hand-back"}, r.names())

	assert.True(t, has[ResumeConv](r.fire(Resume{When: now(), Note: "restarted"})), "resumed")
	r.fire(Resumed{When: now(), Gen: r.gen(GenConv)})
	assert.True(t, convUp(r.m.Context()))
}

// A restored agent whose record holds a lease it hadn't moved for (an
// attach the daemon stopped in) is attached by it, holding the lease, and
// its CLI's hand-back resumes it.
func TestARestoredAttachCutShortIsAttached(t *testing.T) {
	t.Parallel()
	r := restored(t, newCtx(), WaitingUser)
	assert.Equal(t, []Effect{KickScheduler{}}, r.fire(Restored{When: now(), Lease: true, Holder: "cli"}), "the move alone")
	require.Equal(t, Attached, r.leaf())
	assert.True(t, r.m.Context().Lease)
	assert.Equal(t, "cli", r.m.Context().Holder)

	effects := r.fire(HandBack{When: now(), Call: 4, Holder: "cli", Why: "detached"})
	assert.True(t, has[ResumeConv](effects), "resumed: %s", describe(effects))
	assert.Contains(t, effects, Effect(ReleaseLease{Holder: "cli"}))
}

// Restored changes nothing where the record was whole: an agent attached
// with its lease, one with none and nothing held, and a dead one (an
// attach is refused it, so its lease can't be one).
func TestARestoredRecordThatIsWholeIsLeftAsItIs(t *testing.T) {
	t.Parallel()
	attached := newCtx()
	attached.Holder, attached.Lease = "cli", true
	for name, c := range map[string]struct {
		ctx  *agentCtx
		leaf State
		ev   Restored
	}{
		"attached, its lease held": {attached, Attached, Restored{When: now(), Lease: true, Holder: "cli"}},
		"waiting, no lease":        {newCtx(), WaitingUser, Restored{When: now()}},
		"crashed, a lease":         {newCtx(), Crashed, Restored{When: now(), Lease: true, Holder: "cli"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := restored(t, c.ctx, c.leaf)
			assert.Empty(t, r.fire(c.ev))
			assert.Equal(t, c.leaf, r.leaf())
			assert.Empty(t, r.names())
		})
	}
}

// A give-up that leaves the ticket says so in its record, which the owner
// reads to skip parking the ticket.
func TestAGiveUpThatLeavesTheTicketRecordsIt(t *testing.T) {
	t.Parallel()
	r := restored(t, newCtx(), Starting)
	records := effectsOf[Record](r.fire(GiveUp{When: now(), Why: "never started", LeaveTicket: true}))
	assert.Equal(t, []Record{{Type: api.EventReleased, Why: "never started", LeaveTicket: true}}, records)
	assert.Equal(t, Released, r.leaf())
}
