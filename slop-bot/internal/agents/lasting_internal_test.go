package agents

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

// A runner treats a session as lasting only when its harness says sessions
// outlive the daemon and the conversation can be let go of (Lasting): either
// alone is a conversation that ends with the daemon.
func TestASessionLastsOnlyWhenItsHarnessSaysSoAndItCanBeLetGo(t *testing.T) {
	t.Parallel()
	outlives := harness.Capabilities{OutlivesDaemon: true}

	assert.Nil(t, newLastingSession(idleConv{}, outlives), "not Lasting")
	assert.Nil(t, newLastingSession(&lastingConv{}, harness.Capabilities{}), "its harness doesn't say it outlives the daemon")
	l := newLastingSession(&lastingConv{}, outlives)
	require.NotNil(t, l)
	assert.False(t, l.mayHavePerson(), "nobody joined or adopted it")
}

// A conversation that ends with the daemon has no lasting session, and asks
// of one answer as for a session nobody can be in.
func TestNoLastingSessionHasNobodyInIt(t *testing.T) {
	t.Parallel()
	var l *lastingSession

	assert.False(t, l.mayHavePerson())
	assert.False(t, l.exitedJoined(true))
	assert.False(t, l.claimRejoin())
}

// A person may be in a session they joined, or in one adopted after a
// restart, so neither is parked.
func TestAJoinedOrAdoptedSessionIsNeverParked(t *testing.T) {
	t.Parallel()
	for name, mark := range map[string]func(*lastingSession){
		"joined":  (*lastingSession).join,
		"adopted": (*lastingSession).adopt,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			conv := &lastingConv{}
			r := idleRunner("a", time.Time{})
			r.conv = conv
			r.lasting = newLastingSession(conv, harness.Capabilities{OutlivesDaemon: true})
			require.True(t, r.parkable(), "an idle lasting session nobody is in parks")

			mark(r.lasting)

			assert.True(t, r.lasting.mayHavePerson())
			assert.False(t, r.parkable())
		})
	}
}

// Whichever of a joined session's exit and its hand-back comes first
// settles it: an exit first is the person quitting (the hand-back resumes
// the conversation, so it claims nothing); a hand-back first claims the
// session, and an exit after it is a crash.
func TestAJoinedSessionsExitAndHandBackSettleWhichCameFirst(t *testing.T) {
	t.Parallel()
	t.Run("exit first", func(t *testing.T) {
		t.Parallel()
		l := &lastingSession{Lasting: &lastingConv{}}
		l.join()

		assert.True(t, l.exitedJoined(true))
		assert.False(t, l.claimRejoin())
	})
	t.Run("hand-back first", func(t *testing.T) {
		t.Parallel()
		l := &lastingSession{Lasting: &lastingConv{}}
		l.join()

		assert.True(t, l.claimRejoin())
		assert.False(t, l.exitedJoined(true))
	})
	t.Run("not attached", func(t *testing.T) {
		t.Parallel()
		l := &lastingSession{Lasting: &lastingConv{}}
		l.join()

		assert.False(t, l.exitedJoined(false), "an agent no longer attached exited as any other")
		assert.True(t, l.claimRejoin())
	})
	t.Run("never joined", func(t *testing.T) {
		t.Parallel()
		l := &lastingSession{Lasting: &lastingConv{}}

		assert.False(t, l.exitedJoined(true))
		assert.False(t, l.claimRejoin())
	})
	t.Run("joined again", func(t *testing.T) {
		t.Parallel()
		l := &lastingSession{Lasting: &lastingConv{}}
		l.join()
		require.True(t, l.claimRejoin())

		l.join()

		assert.True(t, l.exitedJoined(true), "a new join forgets the last hand-back's claim")
	})
}

// A join plan from a harness whose sessions can't be joined, or don't outlive
// the daemon, is refused rather than taken: nothing would keep the person's
// session apart from the agent's.
func TestAJoinIsRefusedForASessionThatCantBeJoined(t *testing.T) {
	t.Parallel()
	plan := &harness.AttachPlan{Kind: harness.Join, Command: &harness.LaunchSpec{Path: "tmux"}}
	for name, caps := range map[string]harness.Capabilities{
		"not joinable":            {OutlivesDaemon: true},
		"doesn't outlive daemons": {Joinable: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			conv := &lastingConv{}
			r := idleRunner("a", time.Time{})
			r.conv, r.caps = conv, caps
			r.lasting = newLastingSession(conv, caps)
			r.setAttaching(true)

			got, err := bareManager(t, 1).joinForAttach(context.Background(), r, &state.Agent{ID: r.id, Harness: "tui"}, plan, &AttachRequest{})

			require.ErrorIs(t, err, ErrNoHandOver)
			assert.Nil(t, got)
			assert.False(t, r.attaching, "the refused attach is let go of")
			assert.False(t, r.lasting.mayHavePerson(), "nobody joined")
		})
	}
}
