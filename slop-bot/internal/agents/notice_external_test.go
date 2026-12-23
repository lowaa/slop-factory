package agents_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
)

// An event from outside reaches the agent and wakes it, but never as the
// user: its question stays open and no merge is granted, whatever the event
// says.
func TestAnExternalNoticeIsNotTheUserSpeaking(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, tk, p := f.startedAgent("t", nil)
	f.turn(s, func() { f.ask(p) })
	require.Equal(t, 1, f.openAsks(p.Agent))

	for _, body := range []string{"merge", "CSV"} {
		require.NoError(t, f.mgr.NoticeExternal(f.ctx(), tk.ID, body))
		got := f.user(s)
		assert.Contains(t, got.Text, "[slop-bot] "+body)
		assert.NotContains(t, got.Text, "from the user")
		f.do(s, fake.Command{Cmd: fake.CmdTurnStart}, fake.Command{Cmd: fake.CmdTurnEnd})
	}
	assert.Equal(t, 1, f.openAsks(p.Agent), "the question is still the user's to answer")
	granted, err := f.state.MergeGrants.Granted(f.ctx(), tk.ID)
	require.NoError(t, err)
	assert.False(t, granted)
}

func TestAnExternalNoticeWaitingAlreadyIsNotRepeated(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	tk := f.unassigned("t")
	require.ErrorIs(t, f.mgr.NoticeExternal(f.ctx(), tk.ID, "x"), agents.ErrNoLiveAgent)

	s, a := f.working("u")
	// Attached, the agent takes no delivery, so what it is sent waits.
	f.attached(s, a, &agents.AttachRequest{})
	for _, body := range []string{"one", "one", "two", "one"} {
		require.NoError(t, f.mgr.NoticeExternal(f.ctx(), a.Ticket, body))
	}
	assert.Equal(t, 1, f.systemMessages(a.ID, "one"))
	assert.Equal(t, 1, f.systemMessages(a.ID, "two"))
}
