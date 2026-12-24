package state_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

func tell(from, to state.Party, body string) *state.NewMessage {
	return &state.NewMessage{From: from, To: to, Kind: state.KindTell, Body: body}
}

func (f *fixture) enqueue(t *testing.T, n *state.NewMessage) *state.Message {
	t.Helper()
	m, err := f.Messages.Enqueue(context.Background(), n)
	require.NoError(t, err)
	return m
}

func bodies(msgs []state.Message) []string {
	out := make([]string, len(msgs))
	for i, m := range msgs {
		out[i] = m.Body
	}
	return out
}

func TestPartyOf(t *testing.T) {
	t.Parallel()
	assert.Equal(t, state.UserParty, state.PartyOf(ident.UserPrincipal()))
	assert.Equal(t, state.Party("a1"), state.PartyOf(ident.AgentPrincipal("a1", "1")))
}

func TestEnqueueAndPendingAreOldestFirstPerRecipient(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	m := f.enqueue(t, tell(state.UserParty, "a1", "one"))
	assert.Equal(t, state.Message{
		ID: m.ID, From: state.UserParty, To: "a1", Kind: state.KindTell, Body: "one",
		CreatedAt: t0, Status: state.StatusQueued,
	}, *m)
	f.enqueue(t, tell("a2", "a1", "two"))
	f.enqueue(t, tell("a1", state.UserParty, "for the user"))
	f.enqueue(t, &state.NewMessage{From: state.UserParty, To: "a1", Kind: state.KindNudge, Body: "three"})

	pending, err := f.Messages.Pending(ctx, "a1")
	require.NoError(t, err)
	assert.Equal(t, []string{"one", "two", "three"}, bodies(pending))
	pending, err = f.Messages.Pending(ctx, state.UserParty)
	require.NoError(t, err)
	assert.Equal(t, []string{"for the user"}, bodies(pending))
}

func TestEnqueueRefusesAsksAndAnswers(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	for _, k := range []state.MessageKind{state.KindAsk, state.KindAnswer} {
		_, err := f.Messages.Enqueue(ctx, &state.NewMessage{From: "a1", To: state.UserParty, Kind: k, Body: "x"})
		assert.Error(t, err, k)
	}
	_, err := f.Messages.Enqueue(ctx, &state.NewMessage{From: "a1", To: state.UserParty, Kind: "gossip", Body: "x"})
	assert.ErrorContains(t, err, "CHECK")
	assert.EqualValues(t, 0, f.count(t, "messages"))
}

func notice(from state.Party, body string) *state.NewMessage {
	return &state.NewMessage{From: from, To: state.UserParty, Kind: state.KindSystem, Body: body}
}

func TestEnqueueOnceSkipsANoticeThatStands(t *testing.T) {
	t.Parallel()
	const stalled = "it's stalled"
	for name, c := range map[string]struct {
		// first is the standing notice; a1's when unset.
		first *state.NewMessage
		// between happens after it, before a1's notice comes again.
		between func(t *testing.T, f *fixture, first *state.Message)
		again   *state.NewMessage
		queued  bool
	}{
		"the same again": {},
		"a nudge since": {between: func(t *testing.T, f *fixture, _ *state.Message) {
			f.enqueue(t, &state.NewMessage{From: state.UserParty, To: "a1", Kind: state.KindNudge, Body: "why?"})
		}},
		"the agent wrote since": {between: func(t *testing.T, f *fixture, _ *state.Message) {
			f.enqueue(t, tell("a1", state.UserParty, "waiting for a lock"))
		}},
		"another agent was told something since": {between: func(t *testing.T, f *fixture, _ *state.Message) {
			f.enqueue(t, tell(state.UserParty, "a2", "carry on"))
		}},
		"delivered but not read": {between: func(t *testing.T, f *fixture, first *state.Message) {
			require.NoError(t, f.Messages.MarkDelivered(context.Background(), first.ID, state.DeliveryInbox))
		}},
		"the agent was told something since": {queued: true, between: func(t *testing.T, f *fixture, _ *state.Message) {
			f.enqueue(t, tell(state.UserParty, "a1", "carry on"))
		}},
		"read since": {queued: true, between: func(t *testing.T, f *fixture, first *state.Message) {
			n, err := f.Messages.MarkRead(context.Background(), state.UserParty, []int64{first.ID})
			require.NoError(t, err)
			require.EqualValues(t, 1, n)
		}},
		"another text":        {again: notice("a1", "its turn failed"), queued: true},
		"another agent":       {again: notice("a2", stalled), queued: true},
		"not a notice before": {first: tell("a1", state.UserParty, stalled), queued: true},
		// Every message to the user since is one to its sender too.
		"slop-bot's own": {
			first: notice(state.UserParty, "kept /w"), again: notice(state.UserParty, "kept /w"),
			between: func(t *testing.T, f *fixture, _ *state.Message) {
				f.enqueue(t, tell("a1", state.UserParty, "hello"))
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			ctx := context.Background()
			if c.first == nil {
				c.first = notice("a1", stalled)
			}
			if c.again == nil {
				c.again = notice("a1", stalled)
			}
			first := f.enqueue(t, c.first)
			f.clock.Advance(time.Minute)
			if c.between != nil {
				c.between(t, f, first)
			}
			before := f.count(t, "messages")

			queued, err := f.Messages.EnqueueOnce(ctx, c.again)
			require.NoError(t, err)
			assert.Equal(t, c.queued, queued)
			want := before
			if c.queued {
				want++
			}
			assert.EqualValues(t, want, f.count(t, "messages"))
		})
	}
}

func TestEnqueueOnceQueuesOneOfConcurrentRepeats(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			_, err := f.Messages.EnqueueOnce(context.Background(), notice("a1", "it's stalled"))
			assert.NoError(t, err)
		})
	}
	wg.Wait()
	assert.EqualValues(t, 1, f.count(t, "messages"))
}

func TestEnqueueOnceIsForNoticesOnly(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	_, err := f.Messages.EnqueueOnce(context.Background(), tell("a1", state.UserParty, "hi"))
	require.Error(t, err)
	assert.EqualValues(t, 0, f.count(t, "messages"))
}

func TestEnqueueOnceReportsAFailedWrite(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	require.NoError(t, f.exec(t, `CREATE TRIGGER no_messages BEFORE INSERT ON messages
		BEGIN SELECT RAISE(ABORT, 'messages refused'); END`))
	queued, err := f.Messages.EnqueueOnce(context.Background(), notice("a1", "it's stalled"))
	assert.ErrorContains(t, err, "messages refused")
	assert.False(t, queued)
}

func leadSweep(to state.Party, body string) *state.NewMessage {
	return &state.NewMessage{
		From: state.UserParty, To: to, Kind: state.KindSystem,
		Body: state.LeadSweepPrefix + " " + body,
	}
}

func TestEnqueueLeadSweepReplacesTheQueuedSweepInPlace(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	before := f.enqueue(t, tell(state.UserParty, "a1", "real before"))
	first, err := f.Messages.EnqueueLeadSweep(ctx, leadSweep("a1", "one"))
	require.NoError(t, err)
	assert.Equal(t, state.KindSystem, first.Kind)
	userTell := f.enqueue(t, tell(state.UserParty, "a1", "Periodic sweep of the backlog, please"))
	notice := f.enqueue(t, &state.NewMessage{
		From: state.UserParty, To: "a1", Kind: state.KindSystem, Body: "ticket 1 is ready to merge",
	})
	after := f.enqueue(t, tell(state.UserParty, "a1", "real after"))
	other, err := f.Messages.EnqueueLeadSweep(ctx, leadSweep("a2", "other lead"))
	require.NoError(t, err)

	f.clock.Advance(time.Minute)
	latest, err := f.Messages.EnqueueLeadSweep(ctx, leadSweep("a1", "two"))
	require.NoError(t, err)
	assert.Equal(t, first.ID, latest.ID, "the queued sweep row is reused")
	assert.Equal(t, t0, latest.CreatedAt, "its original queue position is kept")
	assert.Equal(t, state.LeadSweepPrefix+" two", latest.Body)
	assert.True(t, state.IsLeadSweep(latest))

	pending, err := f.Messages.Pending(ctx, "a1")
	require.NoError(t, err)
	assert.Equal(t, []int64{before.ID, first.ID, userTell.ID, notice.ID, after.ID}, messageIDs(pending))
	assert.Equal(t, []string{"real before", state.LeadSweepPrefix + " two", "Periodic sweep of the backlog, please", "ticket 1 is ready to merge", "real after"}, bodies(pending))
	pending, err = f.Messages.Pending(ctx, "a2")
	require.NoError(t, err)
	require.Len(t, pending, 1)
	assert.Equal(t, state.LeadSweepPrefix+" other lead", pending[0].Body)
	assert.Equal(t, other.ID, pending[0].ID)
}

func TestEnqueueLeadSweepLeavesAUserTellWithTheSameWordsAlone(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	userTell := f.enqueue(t, tell(state.UserParty, "a1", "Periodic sweep of the backlog, please"))

	swept, err := f.Messages.EnqueueLeadSweep(ctx, leadSweep("a1", "one"))
	require.NoError(t, err)
	assert.NotEqual(t, userTell.ID, swept.ID, "a user tell is never reused as the sweep row")
	latest, err := f.Messages.EnqueueLeadSweep(ctx, leadSweep("a1", "two"))
	require.NoError(t, err)
	assert.Equal(t, swept.ID, latest.ID, "later sweeps still coalesce into the sweep row")

	pending, err := f.Messages.Pending(ctx, "a1")
	require.NoError(t, err)
	assert.Equal(t, []int64{userTell.ID, swept.ID}, messageIDs(pending))
	assert.Equal(t, []string{"Periodic sweep of the backlog, please", state.LeadSweepPrefix + " two"}, bodies(pending))
}

func TestEnqueueLeadSweepDoesNotReplaceADeliveredSweep(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	delivered, err := f.Messages.EnqueueLeadSweep(ctx, leadSweep("a1", "one"))
	require.NoError(t, err)
	require.NoError(t, f.Messages.MarkDelivered(ctx, delivered.ID, state.DeliveryInbox))

	next, err := f.Messages.EnqueueLeadSweep(ctx, leadSweep("a1", "two"))
	require.NoError(t, err)
	assert.NotEqual(t, delivered.ID, next.ID)
	pending, err := f.Messages.Pending(ctx, "a1")
	require.NoError(t, err)
	require.Len(t, pending, 1)
	assert.Equal(t, state.LeadSweepPrefix+" two", pending[0].Body)
}

func legacySweepBody(every, epic string, active ...string) string {
	body := fmt.Sprintf("%s (every %s): epic %s is still open", state.LeadSweepPrefix, every, epic)
	if len(active) > 0 {
		body += " with active tickets: " + strings.Join(active, ", ")
	}
	return body + ". Check whether anything is unexpectedly stuck (waiting on a human, an unmerged PR, a failed step) and progress it; leave deliberate waits alone."
}

func legacySweep(to state.Party, epic string, active ...string) *state.NewMessage {
	return tell(state.UserParty, to, legacySweepBody("10m0s", epic, active...))
}

func TestCompactLeadSweepsClearsPilesKeepingTheLatestInPlace(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	before := f.enqueue(t, tell(state.UserParty, "a1", "real before"))
	first := f.enqueue(t, legacySweep("a1", "7"))
	middle := f.enqueue(t, tell(state.UserParty, "a1", "real middle"))
	userTell := f.enqueue(t, tell(state.UserParty, "a1", "Periodic sweep (every 10m0s): epic 7 is still open, typing"))
	f.enqueue(t, legacySweep("a1", "7", "#8 in_progress/dev_working"))
	latestBody := legacySweepBody("10m0s", "7", "#8 in_progress/dev_working", "#9 in_review/in_review")
	f.enqueue(t, tell(state.UserParty, "a1", latestBody))
	after := f.enqueue(t, tell(state.UserParty, "a1", "real after"))
	only := f.enqueue(t, legacySweep("a2", "9"))
	nonSweep := f.enqueue(t, tell(state.UserParty, "a3", "carry on"))
	delivered := f.enqueue(t, legacySweep("a1", "7"))
	require.NoError(t, f.Messages.MarkDelivered(ctx, delivered.ID, state.DeliveryInbox))
	read := f.enqueue(t, legacySweep("a1", "7"))
	_, err := f.Messages.MarkRead(ctx, "a1", []int64{read.ID})
	require.NoError(t, err)

	cleared, err := f.Messages.CompactLeadSweeps(ctx)
	require.NoError(t, err)
	assert.Equal(t, []state.LeadSweepCompaction{
		{Lead: "a1", KeptID: first.ID, Removed: 2, Updated: true},
		{Lead: "a2", KeptID: only.ID, Removed: 0, Updated: true},
	}, cleared, "a3 had no sweep, and delivered/read sweeps are history")

	pending, err := f.Messages.Pending(ctx, "a1")
	require.NoError(t, err)
	assert.Equal(t, []int64{before.ID, first.ID, middle.ID, userTell.ID, after.ID}, messageIDs(pending))
	assert.Equal(t, []string{"real before", latestBody, "real middle", "Periodic sweep (every 10m0s): epic 7 is still open, typing", "real after"}, bodies(pending))
	assert.Equal(t, state.KindSystem, pending[1].Kind)
	assert.True(t, state.IsLeadSweep(&pending[1]), "the kept sweep takes the new marker for future coalescing")

	pending, err = f.Messages.Pending(ctx, "a2")
	require.NoError(t, err)
	require.Len(t, pending, 1)
	assert.Equal(t, only.ID, pending[0].ID)
	assert.Equal(t, legacySweepBody("10m0s", "9"), pending[0].Body)
	assert.Equal(t, state.KindSystem, pending[0].Kind, "a lead whose only pending message is an old sweep keeps it as a sweep")

	pending, err = f.Messages.Pending(ctx, "a3")
	require.NoError(t, err)
	assert.Equal(t, []int64{nonSweep.ID}, messageIDs(pending))

	log, err := f.Messages.Log(ctx, &state.LogQuery{Party: "a1", Limit: 100})
	require.NoError(t, err)
	byID := map[int64]state.Message{}
	for _, m := range log {
		byID[m.ID] = m
	}
	assert.Equal(t, state.StatusDelivered, byID[delivered.ID].Status)
	assert.Equal(t, legacySweepBody("10m0s", "7"), byID[delivered.ID].Body)
	assert.Equal(t, state.KindTell, byID[delivered.ID].Kind)
	assert.Equal(t, state.StatusRead, byID[read.ID].Status)
	assert.Equal(t, legacySweepBody("10m0s", "7"), byID[read.ID].Body)
	assert.Equal(t, state.KindTell, byID[read.ID].Kind)

	total := f.count(t, "messages")
	pendingBefore := append([]state.Message(nil), pending...)
	cleared, err = f.Messages.CompactLeadSweeps(ctx)
	require.NoError(t, err)
	assert.Empty(t, cleared, "a second run changes nothing")
	assert.EqualValues(t, total, f.count(t, "messages"))
	pending, err = f.Messages.Pending(ctx, "a3")
	require.NoError(t, err)
	assert.Equal(t, pendingBefore, pending)
	pending, err = f.Messages.Pending(ctx, "a2")
	require.NoError(t, err)
	require.Len(t, pending, 1)
	assert.Equal(t, state.KindSystem, pending[0].Kind)
}

func TestCompactLeadSweepsLeavesRealTellsAloneAndHandlesNone(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	cleared, err := f.Messages.CompactLeadSweeps(ctx)
	require.NoError(t, err)
	assert.Empty(t, cleared)

	lookalikes := []*state.NewMessage{
		tell(state.UserParty, "a1", "Periodic sweep (every 10m0s): epic 7 is still open, typing"),
		tell(state.UserParty, "a1", "Periodic sweep (every 10m0s): epic 7 is still open. Check whether anything is unexpectedly stuck (waiting on a human, an unmerged PR, a failed step) and progress it; leave deliberate waits alone"),
		tell(state.UserParty, "a1", legacySweepBody("10m0s", "7")+" "),
		tell(state.UserParty, "a1", legacySweepBody("10m0s", "7", "#8 weird")),
		tell("a2", "a1", legacySweepBody("10m0s", "7")),
	}
	var ids []int64
	for _, n := range lookalikes {
		ids = append(ids, f.enqueue(t, n).ID)
	}

	cleared, err = f.Messages.CompactLeadSweeps(ctx)
	require.NoError(t, err)
	assert.Empty(t, cleared)
	pending, err := f.Messages.Pending(ctx, "a1")
	require.NoError(t, err)
	assert.Equal(t, ids, messageIDs(pending))
	for _, m := range pending {
		assert.Equal(t, state.KindTell, m.Kind)
	}
}

func TestCompactLeadSweepsReportsFailures(t *testing.T) {
	t.Parallel()
	t.Run("listing queued sweeps", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		ctx := context.Background()
		f.enqueue(t, legacySweep("a1", "7"))
		require.NoError(t, f.exec(t, "DROP TABLE messages"))

		_, err := f.Messages.CompactLeadSweeps(ctx)
		require.Error(t, err)
		assert.ErrorContains(t, err, "state: listing queued lead sweeps")
		assert.ErrorContains(t, err, "no such table: messages")
	})
	t.Run("removing piled sweeps", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		ctx := context.Background()
		f.enqueue(t, legacySweep("a1", "7"))
		f.enqueue(t, legacySweep("a1", "7"))
		require.NoError(t, f.exec(t, `CREATE TRIGGER no_message_delete BEFORE DELETE ON messages
			BEGIN SELECT RAISE(ABORT, 'delete refused'); END`))

		_, err := f.Messages.CompactLeadSweeps(ctx)
		require.Error(t, err)
		assert.ErrorContains(t, err, "state: removing piled lead sweeps for a1")
		assert.ErrorContains(t, err, "delete refused")
		pending, err := f.Messages.Pending(ctx, "a1")
		require.NoError(t, err)
		assert.Len(t, pending, 2, "the failed delete rolls the compaction back")
	})
	t.Run("updating the kept sweep", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		ctx := context.Background()
		f.enqueue(t, legacySweep("a1", "7"))
		require.NoError(t, f.exec(t, `CREATE TRIGGER no_message_update BEFORE UPDATE ON messages
			BEGIN SELECT RAISE(ABORT, 'update refused'); END`))

		_, err := f.Messages.CompactLeadSweeps(ctx)
		require.Error(t, err)
		assert.ErrorContains(t, err, "state: compacting lead sweep for a1")
		assert.ErrorContains(t, err, "update refused")
		pending, err := f.Messages.Pending(ctx, "a1")
		require.NoError(t, err)
		require.Len(t, pending, 1)
		assert.Equal(t, state.KindTell, pending[0].Kind, "the failed update leaves the old sweep intact")
	})
}

func TestEnqueueLeadSweepReportsFailures(t *testing.T) {
	t.Parallel()
	t.Run("listing existing sweeps", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		ctx := context.Background()
		require.NoError(t, f.exec(t, "DROP TABLE messages"))

		_, err := f.Messages.EnqueueLeadSweep(ctx, leadSweep("a1", "one"))
		require.Error(t, err)
		assert.ErrorContains(t, err, "state: looking for a queued lead sweep")
		assert.ErrorContains(t, err, "no such table: messages")
	})
	t.Run("updating the queued sweep", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		ctx := context.Background()
		_, err := f.Messages.EnqueueLeadSweep(ctx, leadSweep("a1", "one"))
		require.NoError(t, err)
		require.NoError(t, f.exec(t, `CREATE TRIGGER no_message_update BEFORE UPDATE ON messages
			BEGIN SELECT RAISE(ABORT, 'update refused'); END`))

		_, err = f.Messages.EnqueueLeadSweep(ctx, leadSweep("a1", "two"))
		require.Error(t, err)
		assert.ErrorContains(t, err, "state: updating queued lead sweep")
		assert.ErrorContains(t, err, "update refused")
	})
}

func TestEnqueueLeadSweepIsForLeadSweepsOnly(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	for _, n := range []*state.NewMessage{
		tell(state.UserParty, "a1", "not a sweep"),
		{From: state.UserParty, To: "a1", Kind: state.KindTell, Body: state.LeadSweepPrefix + " fake"},
		{From: "a2", To: "a1", Kind: state.KindSystem, Body: state.LeadSweepPrefix + " fake"},
	} {
		_, err := f.Messages.EnqueueLeadSweep(ctx, n)
		require.Error(t, err)
	}
	assert.EqualValues(t, 0, f.count(t, "messages"))
}

func messageIDs(msgs []state.Message) []int64 {
	out := make([]int64, len(msgs))
	for i, m := range msgs {
		out[i] = m.ID
	}
	return out
}

func TestMarkDeliveredClaimsAQueuedMessageOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	m := f.enqueue(t, tell(state.UserParty, "a1", "rebase"))

	f.clock.Advance(time.Second)
	require.NoError(t, f.Messages.MarkDelivered(ctx, m.ID, state.DeliverySteer))
	assert.ErrorIs(t, f.Messages.MarkDelivered(ctx, m.ID, state.DeliveryTurn), state.ErrConflict)
	assert.ErrorIs(t, f.Messages.MarkDelivered(ctx, m.ID+100, state.DeliveryTurn), state.ErrNotFound)

	pending, err := f.Messages.Pending(ctx, "a1")
	require.NoError(t, err)
	assert.Empty(t, pending)
	unread, err := f.Messages.Unread(ctx, "a1")
	require.NoError(t, err)
	require.Len(t, unread, 1)
	assert.Equal(t, state.StatusDelivered, unread[0].Status)
	assert.Equal(t, state.DeliverySteer, unread[0].DeliveryPath)
	assert.Equal(t, ptr(t0.Add(time.Second)), unread[0].DeliveredAt)
}

// Requeue puts delivered messages back in the queue, and only those: a
// session that held them never got them to the model.
func TestRequeuePutsDeliveredMessagesBack(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	delivered := f.enqueue(t, tell(state.UserParty, "a1", "held"))
	queued := f.enqueue(t, tell(state.UserParty, "a1", "waiting"))
	require.NoError(t, f.Messages.MarkDelivered(ctx, delivered.ID, state.DeliverySteer))

	require.NoError(t, f.Messages.Requeue(ctx, nil), "nothing to put back")
	require.NoError(t, f.Messages.MarkPointed(ctx, nil), "nothing pointed at")
	require.NoError(t, f.Messages.Requeue(ctx, []int64{delivered.ID, queued.ID}))

	pending, err := f.Messages.Pending(ctx, state.AgentParty("a1"))
	require.NoError(t, err)
	require.Len(t, pending, 2)
	for _, m := range pending {
		assert.Equal(t, state.StatusQueued, m.Status)
		assert.Empty(t, m.DeliveryPath)
		assert.Nil(t, m.DeliveredAt)
	}
}

func TestMarkReadIsScopedToTheRecipient(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	queued := f.enqueue(t, tell(state.UserParty, "a1", "queued"))
	pushed := f.enqueue(t, tell(state.UserParty, "a1", "pushed"))
	others := f.enqueue(t, tell(state.UserParty, "a2", "a2's"))
	require.NoError(t, f.Messages.MarkDelivered(ctx, pushed.ID, state.DeliveryHook))

	f.clock.Advance(time.Second)
	n, err := f.Messages.MarkRead(ctx, "a1", []int64{queued.ID, pushed.ID, others.ID})
	require.NoError(t, err)
	assert.EqualValues(t, 2, n, "a2's message isn't a1's to mark")
	n, err = f.Messages.MarkRead(ctx, "a1", []int64{queued.ID})
	require.NoError(t, err)
	assert.EqualValues(t, 0, n, "already read")

	log, err := f.Messages.Log(ctx, &state.LogQuery{})
	require.NoError(t, err)
	require.Len(t, log, 3)
	read := ptr(t0.Add(time.Second))
	assert.Equal(t, state.StatusRead, log[0].Status)
	assert.Equal(t, state.DeliveryInbox, log[0].DeliveryPath, "read before any push: pulled from the inbox")
	assert.Equal(t, read, log[0].DeliveredAt)
	assert.Equal(t, read, log[0].ReadAt)
	assert.Equal(t, state.DeliveryHook, log[1].DeliveryPath, "keeps the path it was pushed by")
	assert.Equal(t, ptr(t0), log[1].DeliveredAt)
	assert.Equal(t, state.StatusQueued, log[2].Status)

	unread, err := f.Messages.Unread(ctx, "a1")
	require.NoError(t, err)
	assert.Empty(t, unread)
}

func TestAPointedMessageStaysInTheAgentsInboxUntilRead(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	pushed := f.enqueue(t, tell(state.UserParty, "a1", "pushed"))
	before := f.enqueue(t, tell(state.UserParty, "a1", "pointed, then delivered"))
	after := f.enqueue(t, tell(state.UserParty, "a1", "delivered, then pointed"))
	queued := f.enqueue(t, tell(state.UserParty, "a1", "still queued"))
	require.NoError(t, f.Messages.MarkDelivered(ctx, pushed.ID, state.DeliveryHook))
	// Typed while idle: the pointer goes in, then the send that typed it
	// returns and marks the message delivered.
	require.NoError(t, f.Messages.MarkPointed(ctx, []int64{before.ID}))
	require.NoError(t, f.Messages.MarkDelivered(ctx, before.ID, state.DeliveryTurn))
	// Sent mid-turn: marked delivered as the send returns, pointed at once
	// the turn ends without a hook to carry it.
	require.NoError(t, f.Messages.MarkDelivered(ctx, after.ID, state.DeliverySteer))
	require.NoError(t, f.Messages.MarkPointed(ctx, []int64{after.ID}))

	inbox, err := f.Messages.AgentInbox(ctx, "a1")
	require.NoError(t, err)
	assert.Equal(t, []string{"pointed, then delivered", "delivered, then pointed", "still queued"}, bodies(inbox),
		"what reached the model already isn't shown again")
	for _, m := range inbox[:2] {
		assert.Equal(t, state.DeliveryPointer, m.DeliveryPath)
		assert.Equal(t, state.StatusDelivered, m.Status)
	}

	_, err = f.Messages.MarkRead(ctx, "a1", []int64{before.ID, after.ID, queued.ID})
	require.NoError(t, err)
	inbox, err = f.Messages.AgentInbox(ctx, "a1")
	require.NoError(t, err)
	assert.Empty(t, inbox)
	require.NoError(t, f.Messages.MarkPointed(ctx, []int64{queued.ID}))
	log, err := f.Messages.Log(ctx, &state.LogQuery{Party: "a1"})
	require.NoError(t, err)
	assert.Equal(t, state.DeliveryInbox, log[3].DeliveryPath, "a read message keeps how it went")
}

func TestAsksAndAnswers(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.askers(t, "a1", "a2")
	first, err := f.Messages.Ask(ctx, &state.NewAsk{From: "a1", Question: "archived rows?", Options: []string{"A", "B"}, Recommendation: "A"})
	require.NoError(t, err)
	f.clock.Advance(time.Second)
	_, err = f.Messages.Ask(ctx, &state.NewAsk{From: "a2", Question: "v2?"})
	require.NoError(t, err)
	f.clock.Advance(time.Second)
	_, err = f.Messages.Ask(ctx, &state.NewAsk{From: "a1", Question: "and deleted ones?"})
	require.NoError(t, err)

	open, err := f.Messages.OpenAsks(ctx)
	require.NoError(t, err)
	require.Len(t, open, 3)
	assert.Equal(t, []string{"archived rows?", "v2?", "and deleted ones?"}, []string{open[0].Body, open[1].Body, open[2].Body})
	assert.Equal(t, first, open[0])
	assert.Equal(t, state.KindAsk, open[0].Kind)
	assert.Equal(t, state.UserParty, open[0].To)
	assert.Equal(t, []string{"A", "B"}, open[0].Options)
	assert.Equal(t, []string{}, open[1].Options)

	// The user's reply answers every ask a1 has open, and only a1's.
	answer, n, err := f.Messages.Answer(ctx, &state.NewMessage{From: state.UserParty, To: "a1", Body: "include them"})
	require.NoError(t, err)
	assert.EqualValues(t, 2, n)
	assert.Equal(t, state.KindAnswer, answer.Kind)
	open, err = f.Messages.OpenAsks(ctx)
	require.NoError(t, err)
	require.Len(t, open, 1)
	assert.Equal(t, state.Party("a2"), open[0].From)
	mine, err := f.Messages.OpenAsksFrom(ctx, "a1")
	require.NoError(t, err)
	assert.Empty(t, mine)

	var answeredBy []int64
	require.NoError(t, f.db.Reader().NewRaw("SELECT answer_message_id FROM asks WHERE closed_at IS NOT NULL ORDER BY message_id").Scan(ctx, &answeredBy))
	assert.Equal(t, []int64{answer.ID, answer.ID}, answeredBy)

	// The answer is delivered like any message.
	pending, err := f.Messages.Pending(ctx, "a1")
	require.NoError(t, err)
	assert.Equal(t, []string{"include them"}, bodies(pending))

	_, n, err = f.Messages.Answer(ctx, &state.NewMessage{From: state.UserParty, To: "a1", Body: "again"})
	require.NoError(t, err)
	assert.EqualValues(t, 0, n, "nothing left open")
	_, _, err = f.Messages.Answer(ctx, &state.NewMessage{From: "a1", To: state.UserParty, Body: "x"})
	assert.Error(t, err)
}

func TestLogFiltersByPartyAndPagesBack(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.enqueue(t, tell(state.UserParty, "a1", "1"))
	f.enqueue(t, tell("a1", "a2", "2"))
	f.enqueue(t, tell("a2", state.UserParty, "3"))
	f.enqueue(t, tell("a2", "a1", "4"))
	f.enqueue(t, tell(state.UserParty, "a1", "5"))

	all, err := f.Messages.Log(ctx, &state.LogQuery{})
	require.NoError(t, err)
	assert.Equal(t, []string{"1", "2", "3", "4", "5"}, bodies(all))

	a1, err := f.Messages.Log(ctx, &state.LogQuery{Party: "a1"})
	require.NoError(t, err)
	assert.Equal(t, []string{"1", "2", "4", "5"}, bodies(a1), "sent and received")

	page, err := f.Messages.Log(ctx, &state.LogQuery{Party: "a1", Limit: 2})
	require.NoError(t, err)
	assert.Equal(t, []string{"4", "5"}, bodies(page), "the newest page, oldest first")
	page, err = f.Messages.Log(ctx, &state.LogQuery{Party: "a1", Limit: 2, BeforeID: page[0].ID})
	require.NoError(t, err)
	assert.Equal(t, []string{"1", "2"}, bodies(page))
}

func TestLoopGuardCounts(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.enqueue(t, tell("a1", "a2", "old"))
	f.clock.Advance(time.Minute)
	since := f.clock.Now()
	f.enqueue(t, tell("a1", "a2", "ping"))
	f.enqueue(t, tell("a2", "a1", "pong"))
	f.enqueue(t, tell("a1", "a3", "elsewhere"))
	f.enqueue(t, tell(state.UserParty, "a1", "from the user"))
	// slop-bot's notice about a1 is not a1 talking.
	f.enqueue(t, &state.NewMessage{From: "a1", To: "a2", Kind: state.KindSystem, Body: "notice"})

	n, err := f.Messages.CountBetween(ctx, "a1", "a2", since)
	require.NoError(t, err)
	assert.EqualValues(t, 2, n, "both directions, inside the window")
	n, err = f.Messages.CountBetween(ctx, "a2", "a1", since.Add(-time.Minute))
	require.NoError(t, err)
	assert.EqualValues(t, 3, n)
	n, err = f.Messages.CountSentBy(ctx, "a1", since)
	require.NoError(t, err)
	assert.EqualValues(t, 2, n)
}

// The loop guard's limits hold under concurrent sends: each send counts and
// queues in one write, so sends racing at the limit can't each see room.
func TestAGuardedEnqueueHoldsItsLimitsUnderConcurrentSends(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	const limit, senders = 5, 40
	guard := &state.Guard{PairSince: t0, PairLimit: limit, SentSince: t0, SentLimit: 100}
	errs := make(chan error, senders)
	var wg sync.WaitGroup
	for range senders {
		wg.Go(func() {
			_, err := f.Messages.EnqueueGuarded(ctx, tell("a1", "a2", "ping"), guard)
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	queued := 0
	for err := range errs {
		if err == nil {
			queued++
			continue
		}
		var over *state.OverLimitError
		require.ErrorAs(t, err, &over)
		assert.EqualValues(t, limit, over.Pair)
	}
	assert.Equal(t, limit, queued)
	n, err := f.Messages.CountBetween(ctx, "a1", "a2", t0)
	require.NoError(t, err)
	assert.EqualValues(t, limit, n)

	// The send rate alone, and no pair limit (an agent messaging the user).
	_, err = f.Messages.EnqueueGuarded(ctx, tell("a3", state.UserParty, "hi"), &state.Guard{SentSince: t0, SentLimit: 1})
	require.NoError(t, err)
	_, err = f.Messages.EnqueueGuarded(ctx, tell("a3", state.UserParty, "hi again"), &state.Guard{SentSince: t0, SentLimit: 1})
	var over *state.OverLimitError
	require.ErrorAs(t, err, &over)
	assert.EqualValues(t, 1, over.Sent)
	require.ErrorIs(t, err, state.ErrOverLimit)
	assert.Contains(t, err.Error(), "1 sent")

	_, err = f.Messages.EnqueueGuarded(ctx, &state.NewMessage{From: "a3", To: state.UserParty, Kind: state.KindAsk, Body: "?"}, guard)
	require.Error(t, err, "an ask goes through Ask")
}

func TestOnlyTheUserAnswers(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.askers(t, "a1")
	_, err := f.Messages.Ask(ctx, &state.NewAsk{From: "a1", Question: "q?"})
	require.NoError(t, err)

	_, _, err = f.Messages.Answer(ctx, &state.NewMessage{From: "a2", To: "a1", Body: "not mine to answer"})
	assert.Error(t, err)
	open, err := f.Messages.OpenAsks(ctx)
	require.NoError(t, err)
	assert.Len(t, open, 1)
}

// An ask is checked against the agent in the same write: one from an agent
// that has ended (the manager's in-memory check came before the end) would
// stay open for ever, since ending is what closes an agent's asks.
func TestAnEndedAgentsAskIsRefused(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.createAgent(t, "a1", "1")
	f.setState(t, "a1", state.StateDone)
	_, err := f.Messages.Ask(ctx, &state.NewAsk{From: "a1", Question: "too late"})
	require.ErrorIs(t, err, state.ErrEnded)
	_, err = f.Messages.Ask(ctx, &state.NewAsk{From: "nobody", Question: "who?"})
	require.ErrorIs(t, err, state.ErrNotFound)
	open, err := f.Messages.OpenAsks(ctx)
	require.NoError(t, err)
	assert.Empty(t, open)
	assert.Zero(t, f.count(t, "messages"), "nothing written")
}

func TestEndingAnAgentClosesItsAsks(t *testing.T) {
	t.Parallel()
	for _, end := range []state.AgentState{state.StateDone, state.StateReleased} {
		t.Run(string(end), func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			ctx := context.Background()
			f.createAgent(t, "a1", "1")
			f.createAgent(t, "a2", "2")
			_, err := f.Messages.Ask(ctx, &state.NewAsk{From: "a1", Question: "mine"})
			require.NoError(t, err)
			_, err = f.Messages.Ask(ctx, &state.NewAsk{From: "a2", Question: "another agent's"})
			require.NoError(t, err)

			f.clock.Advance(time.Minute)
			f.setState(t, "a1", end)
			open, err := f.Messages.OpenAsks(ctx)
			require.NoError(t, err)
			require.Len(t, open, 1)
			assert.Equal(t, "another agent's", open[0].Body)

			var closed []int64
			require.NoError(t, f.db.Reader().NewRaw(
				"SELECT closed_at FROM asks WHERE answer_message_id IS NULL AND closed_at IS NOT NULL").Scan(ctx, &closed))
			assert.Equal(t, []int64{t0.Add(time.Minute).UnixMilli()}, closed, "closed unanswered, when it ended")
		})
	}
}

func TestMarkReadReportsAFailedUpdate(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.createAgent(t, "a1", "1")
	m := f.enqueue(t, tell(state.UserParty, "a1", "hi"))
	require.NoError(t, f.exec(t, `CREATE TRIGGER no_message_updates BEFORE UPDATE ON messages
		BEGIN SELECT RAISE(ABORT, 'message updates refused'); END`))

	n, err := f.Messages.MarkRead(ctx, "a1", []int64{m.ID})
	require.Error(t, err)
	assert.Zero(t, n)
	assert.ErrorContains(t, err, "state: marking messages of a1 read")
	assert.ErrorContains(t, err, "message updates refused")
}

func queuedNotice(to state.Party, body string) *state.NewMessage {
	return &state.NewMessage{
		From: state.UserParty, To: to, Kind: state.KindSystem, Body: body, FollowsTicket: true,
	}
}

func TestEnqueueOnceQueuedSkipsAQueuedNoticeButNotADeliveredOne(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.enqueue(t, queuedNotice(state.AgentParty("a1"), "PR closed for ticket 2"))
	queued, err := f.Messages.EnqueueOnceQueued(ctx, queuedNotice(state.AgentParty("a1"), "PR closed for ticket 2"))
	require.NoError(t, err)
	assert.False(t, queued)
	assert.EqualValues(t, 1, f.count(t, "messages"))

	first := f.enqueue(t, &state.NewMessage{From: state.UserParty, To: state.AgentParty("a2"), Kind: state.KindSystem, Body: "delivered"})
	require.NoError(t, f.Messages.MarkDelivered(ctx, first.ID, state.DeliveryInbox))
	queued, err = f.Messages.EnqueueOnceQueued(ctx, queuedNotice(state.AgentParty("a2"), "delivered"))
	require.NoError(t, err)
	assert.True(t, queued, "a delivered notice is history, so the same words again are news")
}

func TestEnqueueOnceQueuedFindsTheNoticeQueuedForItsSuccessor(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.enqueue(t, queuedNotice(state.AgentParty("a2"), "PR merged for ticket 2"))
	queued, err := f.Messages.EnqueueOnceQueued(ctx,
		queuedNotice(state.AgentParty("a1"), "PR merged for ticket 2"), state.AgentParty("a2"))
	require.NoError(t, err)
	assert.False(t, queued)
	assert.EqualValues(t, 1, f.count(t, "messages"))
}

func TestEnqueueOnceQueuedIsForNoticesOnly(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	_, err := f.Messages.EnqueueOnceQueued(context.Background(), tell("a1", state.UserParty, "hi"))
	require.Error(t, err)
	assert.EqualValues(t, 0, f.count(t, "messages"))
}

func TestEnqueueOnceQueuedReportsAFailedWrite(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	require.NoError(t, f.exec(t, `CREATE TRIGGER no_messages BEFORE INSERT ON messages
		BEGIN SELECT RAISE(ABORT, 'messages refused'); END`))
	queued, err := f.Messages.EnqueueOnceQueued(context.Background(), queuedNotice(state.AgentParty("a1"), "PR merged for ticket 2"))
	assert.ErrorContains(t, err, "messages refused")
	assert.False(t, queued)
}
