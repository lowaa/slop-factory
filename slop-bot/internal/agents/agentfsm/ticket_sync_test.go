package agentfsm

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The ticket changes the owner offers (BlockersChanged, ReposAdded), as
// the feed and reconciles offer them, more than once, in every Activity
// leaf, Lifecycle leaf and conversation (none, running, being resumed): a
// notice is queued at most once however often a change is offered, and
// what the machine records of it (BlockedTold, a worktree sync under way)
// is set only by the step that queued it. One the machine drops leaves
// nothing recorded, for the owner to offer again.
func TestATicketChangeIsToldOnceWhereverItLands(t *testing.T) {
	t.Parallel()
	activity := []State{Starting, Working, Idle, WaitingUser, Stalled, Attached, Exited, Crashed, Released, Done}
	lifecycle := []State{LifeLive, Attaching, Parking, Parked, Draining, Ending}
	convs := map[string]func(c *agentCtx){
		"no conversation": func(*agentCtx) {},
		"running":         func(c *agentCtx) { c.Gens.Arm(GenConv) },
		"being resumed":   func(c *agentCtx) { c.Gens.Arm(GenConv); c.Resuming = true },
	}
	for _, leaf := range activity {
		for _, life := range lifecycle {
			for convName, conv := range convs {
				name := fmt.Sprintf("%v/%v/%s", leaf, life, convName)
				t.Run(name, func(t *testing.T) {
					t.Parallel()
					c := newCtx()
					conv(c)
					r := restored(t, c, leaf, life)
					live, dead := r.m.Is(Live), r.m.Is(Dead)

					var notices []Notify
					for range 3 {
						notices = append(notices, effectsOf[Notify](fireAll(t, r, BlockersChanged{When: now(), Any: true, Notice: "blocked"}))...)
					}
					takes := live || dead
					assert.Equal(t, takes, len(notices) == 1, "told once where it lands, else not at all: %v", notices)
					assert.LessOrEqual(t, len(notices), 1)
					assert.Equal(t, len(notices) == 1, r.m.Context().BlockedTold, "recorded only by the step that told it")

					var syncs []SyncWorktrees
					for range 3 {
						syncs = append(syncs, effectsOf[SyncWorktrees](fireAll(t, r, ReposAdded{When: now()}))...)
					}
					assert.LessOrEqual(t, len(syncs), 1, "one sync at a time")
					assert.Equal(t, live && convUp(r.m.Context()), len(syncs) == 1)
					assert.Equal(t, len(syncs) == 1, r.m.Context().armed(GenRepos), "a sync under way only once one went out")
					if len(syncs) == 1 {
						told := effectsOf[Notify](fireAll(t, r, WorktreesSynced{When: now(), Gen: syncs[0].Gen, Notice: "made"}))
						assert.Len(t, told, 1)
						assert.Empty(t, effectsOf[Notify](fireAll(t, r, WorktreesSynced{When: now(), Gen: syncs[0].Gen, Notice: "made"})), "a sync's notice once")
						assert.False(t, r.m.Context().armed(GenRepos))
					}
				})
			}
		}
	}
}

// fireAll fires ev, and returns its effects: those of a configuration the
// machine refuses an event in are none, as the owner's post is then.
func fireAll(t *testing.T, r *harnessRun, ev Event) []Effect {
	t.Helper()
	res, err := r.m.Fire(context.Background(), ev)
	require.NoError(t, err, "%T in %v", ev, r.m.Configuration())
	return res.Effects
}
