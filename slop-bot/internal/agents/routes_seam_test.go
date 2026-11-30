package agents_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
)

// The attach routes find a live agent by its id or its ticket's, and log
// what they observe of it on its ticket.
func TestTheAttachRoutesFindAnAgentAndLogOnItsTicket(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	_, a := f.working("t")

	byTicket, err := f.mgr.LiveAgent(f.ctx(), string(a.Ticket))
	require.NoError(t, err)
	assert.Equal(t, a.ID, byTicket.ID)
	byID, err := f.mgr.LiveAgent(f.ctx(), string(a.ID))
	require.NoError(t, err)
	assert.Equal(t, a.ID, byID.ID)

	f.mgr.Record(f.ctx(), agents.EventTUILaunched, a.ID, &api.TUILaunchedPayload{PID: 42})
	ev := f.await(agents.EventTUILaunched, nil)
	assert.Equal(t, a.Ticket, ev.Ticket)

	_, err = f.mgr.LiveAgent(f.ctx(), "no-such-agent")
	assert.ErrorIs(t, err, agents.ErrUnknownTarget)
}
