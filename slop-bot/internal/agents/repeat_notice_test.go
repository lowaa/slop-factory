package agents_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/worktree"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

const (
	stalledText = "keeps stopping without saying why"
	failedText  = "its turn failed"
)

// unnudged stalls an agent at its first stop without a reason.
const unnudged = "agents: {nudges: 0}\n"

// noReason ends a turn that says nothing about why.
var noReason = fake.Command{Cmd: fake.CmdTurnEnd}

// failed ends a turn that failed.
var failed = fake.Command{Cmd: fake.CmdTurnEnd, Outcome: string(harness.TurnFailed)}

// noticesFrom is how many notices about agent the user hasn't read contain
// text.
func (f *fixture) noticesFrom(agent ident.AgentID, text string) int {
	f.t.Helper()
	unread, err := f.state.Messages.UnreadNotices(f.ctx())
	require.NoError(f.t, err)
	n := 0
	for _, m := range unread {
		if m.From == state.AgentParty(agent) && strings.Contains(m.Body, text) {
			n++
		}
	}
	return n
}

// stalls plays a turn of agent's that ends as stalled for reason. A turn the
// test starts with nothing delivered is what a harness's background task
// brings about.
func (f *fixture) stalls(s *fake.Session, agent ident.AgentID, end fake.Command) {
	f.t.Helper()
	f.do(s, fake.Command{Cmd: fake.CmdTurnStart}, end)
	f.await(agents.EventState, func(e *state.Event) bool { return e.Agent == agent && toState(state.StateStalled)(e) })
}

// settled waits until agent's notices so far are in the inbox: it stalls
// once more, by end, whose notice, containing text, follows theirs.
func (f *fixture) settled(s *fake.Session, agent ident.AgentID, end fake.Command, text string) {
	f.t.Helper()
	f.stalls(s, agent, end)
	f.await(agents.EventUserTold, func(e *state.Event) bool { return e.Agent == agent && toldContaining(text)(e) })
}

func TestAStallThatRepeatsIsOneNotice(t *testing.T) {
	t.Parallel()
	f := newFixture(t, unnudged)
	s, _, p := f.startedAgent("t", nil)
	for range 4 {
		f.stalls(s, p.Agent, noReason)
		f.clock.Advance(time.Minute)
	}
	f.settled(s, p.Agent, failed, failedText)
	assert.Equal(t, 1, f.noticesFrom(p.Agent, stalledText))
	assert.Equal(t, 1, f.count(func(e *state.Event) bool {
		return string(e.Type) == agents.EventUserTold && toldContaining(stalledText)(e)
	}), "a repeat isn't logged as told")
}

func TestAStallAfterTheAgentWasSteeredIsANewNotice(t *testing.T) {
	t.Parallel()
	f := newFixture(t, unnudged)
	s, _, p := f.startedAgent("t", nil)
	f.stalls(s, p.Agent, noReason)
	f.stalls(s, p.Agent, noReason)
	f.tell(p.Agent, "carry on")
	f.user(s)
	f.stalls(s, p.Agent, noReason)
	f.settled(s, p.Agent, failed, failedText)
	assert.Equal(t, 2, f.noticesFrom(p.Agent, stalledText))
}

func TestAgentsStallsArentMerged(t *testing.T) {
	t.Parallel()
	f := newFixture(t, unnudged)
	s1, _, p1 := f.startedAgent("one", nil)
	s2, _, p2 := f.startedAgent("two", nil)
	for range 2 {
		f.stalls(s1, p1.Agent, noReason)
		f.stalls(s2, p2.Agent, noReason)
	}
	f.settled(s1, p1.Agent, failed, failedText)
	f.settled(s2, p2.Agent, failed, failedText)
	assert.Equal(t, 1, f.noticesFrom(p1.Agent, stalledText))
	assert.Equal(t, 1, f.noticesFrom(p2.Agent, stalledText))
}

func TestATurnFailureThatRepeatsIsOneNotice(t *testing.T) {
	t.Parallel()
	f := newFixture(t, unnudged)
	s, _, p := f.startedAgent("t", nil)
	f.stalls(s, p.Agent, failed)
	f.stalls(s, p.Agent, failed)
	f.settled(s, p.Agent, noReason, stalledText)
	assert.Equal(t, 1, f.noticesFrom(p.Agent, failedText))
}

// An agent that goes quiet was going until then, so each time is news.
func TestGoingQuietAgainIsANewNotice(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "agents: {nudges: 0, stall_after: 15m}\n")
	s, a := f.working("t")
	for range 2 {
		f.clock.Advance(16 * time.Minute)
		f.await(agents.EventUserTold, toldContaining("has gone quiet"))
		f.do(s, fake.Command{Cmd: fake.CmdText, Text: "still here"})
		f.await(agents.EventState, withReason(state.StateRefining, "active again"))
	}
	assert.Equal(t, 2, f.noticesFrom(a.ID, "has gone quiet"))
}

// An agent nudged while it waits for the merge declares it again.
func TestADeclarationMadeAgainIsOneNotice(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, _, p := f.startedAgent("t", nil)
	f.do(s, fake.Command{Cmd: fake.CmdTurnStart})
	declare := map[string]func() error{
		"is ready to merge": func() error { return f.mgr.ReadyToMerge(f.ctx(), p, "") },
		"needs a decision":  func() error { return f.mgr.Discuss(f.ctx(), p, "Drop the column?", nil, "") },
	}
	for _, text := range []string{"is ready to merge", "needs a decision"} {
		require.NoError(t, declare[text]())
		require.NoError(t, declare[text]())
		assert.Equal(t, 1, f.noticesFrom(p.Agent, text), text)
	}
}

// Each start looks again at the worktrees nothing records.
func TestAWorktreeLeftAtEachStartIsOneNotice(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	left := func() { f.wts.onDisk = []*worktree.Worktree{{Ticket: "9", Repo: "app", Path: "/w/t9-app"}} }
	f.restartWith(left)
	f.restartWith(nil)
	unread, err := f.state.Messages.UnreadNotices(f.ctx())
	require.NoError(t, err)
	require.Len(t, unread, 1)
	assert.Contains(t, unread[0].Body, "couldn't fully clean up /w/t9-app")
}
