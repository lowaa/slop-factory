package agents

import (
	"cmp"
	"slices"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// parker is the scheduler's park policy: whether there is a live place for
// one more process, which waiting agent to stop for one when there isn't,
// and which ticket changes wake a parked agent. It decides over what each
// agent says of itself (whether it can be parked, and since when it has
// waited) and the slot queue; stopping the chosen agent is the agent's own
// work, which can still refuse.
type parker struct {
	// maxLive is concurrency.max_live, read as each choice is made.
	maxLive func() int
}

// parkCandidate is a running agent that can be parked, as the policy sees
// it.
type parkCandidate struct {
	a *agent
	// since is when it entered the state it waits in.
	since time.Time
	// queuedAt is its place in the slot queue, or -1.
	queuedAt int
	// background is a background ticket's agent, parked before any other.
	background bool
}

// room reports whether live processes leave a place for one more.
func (pk *parker) room(live int) bool { return live < pk.maxLive() }

// over reports whether live processes are past max_live already, so
// parking one would leave no place.
func (pk *parker) over(live int) bool { return live > pk.maxLive() }

// victim is the candidate that has waited longest, or nil, on behalf of a
// start for the agent queued at headAt (-1 for new work). One queued for a
// slot has work to do, so it goes only when there is no other and the head
// is ahead of it: parked, it keeps its place and is resumed when served,
// where sparing it would leave the head, and everyone behind it, waiting
// for good. Ties go to the lower id, so the choice is the same on every
// run.
func (pk *parker) victim(headAt int, cands []parkCandidate) *agent {
	var free, behind []parkCandidate
	for _, c := range cands {
		switch {
		case c.queuedAt < 0:
			free = append(free, c)
		case headAt >= 0 && c.queuedAt > headAt:
			behind = append(behind, c)
		}
	}
	pick := free
	if len(pick) == 0 {
		pick = behind
	}
	if len(pick) == 0 {
		return nil
	}
	return slices.MinFunc(pick, func(a, b parkCandidate) int {
		if a.background != b.background {
			if a.background {
				return -1
			}
			return 1
		}
		if c := a.since.Compare(b.since); c != 0 {
			return c
		}
		return cmp.Compare(a.a.id, b.a.id)
	}).a
}

// mustWake reports whether a change to a parked agent's ticket t is one it
// must be told of, so it is queued to be resumed: repos added since it
// started, or its blockers going from none to some or back since it was
// last told (blockedTold, its machine's).
func (pk *parker) mustWake(a *state.Agent, blockedTold bool, t *tickets.Ticket) bool {
	have := map[string]bool{}
	for _, w := range a.Worktrees {
		have[w.Repo] = true
	}
	newRepo := slices.ContainsFunc(t.Repos, func(repo string) bool { return !have[repo] })
	return newRepo || (len(t.BlockedBy) > 0) != blockedTold
}
