package agents

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
)

// A worktree sync that can't read the agent says it is over all the same,
// so its machine takes the next: one left outstanding would refuse every
// repo added after.
func TestAWorktreeSyncThatCantReadIsOverAllTheSame(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 4)
	m.opts.State = openState(t, clock.Real{})
	a := idleAgent("not-recorded", time.Time{})
	a.runBy(m)

	ev, ok := a.syncWorktrees(context.Background(), 7)

	require.True(t, ok)
	assert.Equal(t, agentfsm.WorktreesSynced{When: ev.(agentfsm.WorktreesSynced).When, Gen: 7}, ev, "over, with nothing to tell")
}

// What the machine asks the agent or the user to be told says what
// happened, and names the agent and its ticket for the user.
func TestNoticesAndUserNotesSayWhatHappened(t *testing.T) {
	t.Parallel()
	assert.Equal(t, handBackNote, noticeText(agentfsm.Notify{Notice: agentfsm.NoticeHandBack}))
	assert.Contains(t, noticeText(agentfsm.Notify{Notice: agentfsm.NoticeDoneFailed, Detail: "it's blocked"}), "`done` didn't go through: it's blocked")
	assert.Equal(t, "blocked by 2", noticeText(agentfsm.Notify{Notice: agentfsm.NoticeBlocked, Detail: "blocked by 2"}))

	a := idleAgent("a1", time.Time{})
	for note, want := range map[agentfsm.UserNote]string{
		agentfsm.UserStalled:      "has gone quiet for 15m",
		agentfsm.UserTurnFailed:   "its turn failed: 15m",
		agentfsm.UserNudgedOut:    "keeps stopping without saying why",
		agentfsm.UserUnsubmitted:  "didn't take the pointer to its inbox (15m)",
		agentfsm.UserExited:       "exited with status 15m",
		agentfsm.UserResumeFailed: "couldn't be resumed after its attach: 15m",
		agentfsm.UserNote(99):     "agent a1 (ticket t-a1): 15m",
	} {
		got := a.userText(agentfsm.TellUser{Note: note, Detail: "15m"})
		assert.Contains(t, got, want, "note %d", note)
		assert.Contains(t, got, "agent a1 (ticket t-a1)")
	}
	stalled := a.userText(agentfsm.TellUser{Note: agentfsm.UserStalled, Detail: "15m", Tool: "bash"})
	assert.Contains(t, stalled, "last tool: bash")
}

func TestRunningToolTracksTheCommandAndProgressKeepsIt(t *testing.T) {
	t.Parallel()
	last := trackRunningTool("", &harness.Event{Kind: harness.ToolStarted, Tool: "bash", Text: "docker build --no-cache ."})
	assert.Equal(t, "bash: docker build --no-cache .", last)
	last = trackRunningTool(last, &harness.Event{Kind: harness.ToolProgress, Tool: "bash"})
	assert.Equal(t, "bash: docker build --no-cache .", last)
	assert.Empty(t, trackRunningTool(last, &harness.Event{Kind: harness.ToolEnded, Tool: "bash"}))
}

// Each harness event is the machine's of the same meaning, stamped with
// its conversation; one the machine has no use for is none. Only a turn's
// start, or a stalled agent's progress, reads the ticket.
func TestAHarnessEventIsTheMachinesOwn(t *testing.T) {
	t.Parallel()
	a := idleAgent("a1", time.Time{})
	a.runBy(bareManager(t, 4))
	a.deps.jitter = func() float64 { return 0.5 }
	cv := agentfsm.Conv{When: agentfsm.When{At: t0Park}, Gen: 3}
	for name, c := range map[string]struct {
		ev   harness.Event
		want agentfsm.Event
	}{
		"ready":     {ev: harness.Event{Kind: harness.Ready}, want: agentfsm.Ready{Conv: cv}},
		"progress":  {ev: harness.Event{Kind: harness.ToolStarted}, want: agentfsm.Progress{Conv: cv, Answered: true}},
		"text":      {ev: harness.Event{Kind: harness.Text}, want: agentfsm.Progress{Conv: cv}},
		"thinking":  {ev: harness.Event{Kind: harness.Thinking}, want: agentfsm.Progress{Conv: cv}},
		"lost":      {ev: harness.Event{Kind: harness.Reconnecting}, want: agentfsm.Reconnecting{Conv: cv}},
		"turn end":  {ev: harness.Event{Kind: harness.TurnEnded, Outcome: harness.TurnFailed, Text: "boom"}, want: agentfsm.TurnEnded{Conv: cv, Outcome: harness.TurnFailed, Text: "boom", Jitter: 0.5}},
		"limit":     {ev: harness.Event{Kind: harness.LimitReport}, want: agentfsm.LimitReport{Conv: cv}},
		"usage":     {ev: harness.Event{Kind: harness.UsageReport}, want: agentfsm.UsageReport{Conv: cv}},
		"warning":   {ev: harness.Event{Kind: harness.Warning}, want: agentfsm.Warning{Conv: cv}},
		"exit":      {ev: harness.Event{Kind: harness.Exited, ExitCode: 3, Err: errors.New("gone")}, want: agentfsm.HarnessExited{Conv: cv, Code: 3, Err: "gone"}},
		"clean":     {ev: harness.Event{Kind: harness.Exited}, want: agentfsm.HarnessExited{Conv: cv}},
		"not known": {ev: harness.Event{Kind: "compaction"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, c.want, a.machineEvent(context.Background(), cv, &c.ev))
		})
	}
}

// The notices of an agent's move to stalled are known for what they are, and
// only those, and only as that agent's: attention counts the stall once.
func TestStallNoticesAreKnownByTheirText(t *testing.T) {
	t.Parallel()
	a := &agent{id: "a1", ticket: "t-a1"}
	for note, stall := range map[agentfsm.UserNote]bool{
		agentfsm.UserStalled: true, agentfsm.UserTurnFailed: true, agentfsm.UserNudgedOut: true, agentfsm.UserUnsubmitted: true,
		agentfsm.UserExited: false, agentfsm.UserResumeFailed: false, agentfsm.UserNote(99): false,
	} {
		body := a.userText(agentfsm.TellUser{Note: note, Detail: "15m"})
		assert.Equal(t, stall, IsStallNotice("a1", "t-a1", body), "note %d: %s", note, body)
		assert.False(t, IsStallNotice("a2", "t-a1", body), "another agent's")
	}
}
