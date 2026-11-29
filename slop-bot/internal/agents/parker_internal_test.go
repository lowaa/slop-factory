package agents

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// These test the park policy alone, over candidates set up directly: it
// decides over what the agents say of themselves, so needs no agent.

func candidate(id string, since time.Time, queuedAt int) parkCandidate {
	return parkCandidate{r: &runner{id: ident.AgentID(id)}, since: since, queuedAt: queuedAt}
}

func victimID(r *runner) string {
	if r == nil {
		return ""
	}
	return string(r.id)
}

// The agent that has waited longest goes first, ties to the lower id. One
// queued for a slot has work to do: it goes only when nothing else can, and
// only for a start whose agent is ahead of it in the queue.
func TestTheParkPolicyStopsWhoWaitedLongest(t *testing.T) {
	t.Parallel()
	early, late := t0Park, t0Park.Add(time.Minute)
	pk := &parker{maxLive: func() int { return 2 }}
	for _, tc := range []struct {
		name   string
		headAt int
		cands  []parkCandidate
		want   string
	}{
		{"longest waiting", -1, []parkCandidate{candidate("b", late, -1), candidate("c", early, -1)}, "c"},
		{"ties to the lower id", -1, []parkCandidate{candidate("c", early, -1), candidate("b", early, -1)}, "b"},
		{"an unqueued agent before a queued one", 0, []parkCandidate{candidate("q", early, 1), candidate("f", late, -1)}, "f"},
		{"a queued one behind the head", 0, []parkCandidate{candidate("q", early, 1)}, "q"},
		{"never one ahead of the head", 1, []parkCandidate{candidate("q", early, 0)}, ""},
		{"never a queued one for new work", -1, []parkCandidate{candidate("q", early, 0)}, ""},
		{"nobody to park", -1, nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, victimID(pk.victim(tc.headAt, tc.cands)))
		})
	}
}

// There is room while the live processes are under max_live, read as each
// choice is made.
func TestTheParkPolicyHasRoomUnderMaxLive(t *testing.T) {
	t.Parallel()
	maxLive := 2
	pk := &parker{maxLive: func() int { return maxLive }}
	assert.True(t, pk.room(1))
	assert.False(t, pk.room(2))
	maxLive = 3
	assert.True(t, pk.room(2))
}

// A parked agent is woken for what it must hear of: repos added since it
// started, or its blockers coming or going. Anything else waits.
func TestAParkedAgentWakesForWhatItMustHearOf(t *testing.T) {
	t.Parallel()
	pk := &parker{}
	a := &state.Agent{Worktrees: []state.Worktree{{Repo: "app"}}}
	blocked := []tickets.TicketRef{{ID: "2"}}
	assert.False(t, pk.mustWake(a, &tickets.Ticket{Repos: []string{"app"}}))
	assert.True(t, pk.mustWake(a, &tickets.Ticket{Repos: []string{"app", "lib"}}), "a new repo")
	assert.True(t, pk.mustWake(a, &tickets.Ticket{Repos: []string{"app"}, BlockedBy: blocked}), "newly blocked")
	told := &state.Agent{Worktrees: a.Worktrees, BlockedTold: true}
	assert.False(t, pk.mustWake(told, &tickets.Ticket{Repos: []string{"app"}, BlockedBy: blocked}), "already told")
	assert.True(t, pk.mustWake(told, &tickets.Ticket{Repos: []string{"app"}}), "unblocked")
}

var t0Park = time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)
