package agents

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// These test the deliverer at its own seam: what one delivery does to the
// inbox, and what it says came of it, which its caller (and, later, the
// agent machine) acts on. The inbox is a real state.db; the conversation
// and the slots are fakes that only return what they're given.

// sendConv is a conversation whose Send returns err, recording what it was
// sent.
type sendConv struct {
	idleConv
	err  error
	sent []*harness.Message
}

func (c *sendConv) Send(_ context.Context, msg *harness.Message) error {
	c.sent = append(c.sent, msg)
	return c.err
}

// fakeSlots gives (or refuses) a slot as it is told, recording who asked.
type fakeSlots struct {
	took, carried bool
	taken         []ident.AgentID
	dequeued      []ident.AgentID
}

func (f *fakeSlots) takeSlot(a *agent) (took, carried bool) {
	f.taken = append(f.taken, a.id)
	return f.took, f.carried
}

func (f *fakeSlots) dequeue(id ident.AgentID) { f.dequeued = append(f.dequeued, id) }

// delivering is a deliverer over storedAgent's state.db, with its
// session's conversation conv, slots and the events it records.
type delivering struct {
	d      *deliverer
	r      *agent
	conv   *sendConv
	slots  *fakeSlots
	events []string
}

func newDelivering(t *testing.T, sendErr error) *delivering {
	t.Helper()
	r := storedAgent(t)
	x := &delivering{r: r, conv: &sendConv{err: sendErr}, slots: &fakeSlots{took: true}}
	r.setSession(&session{conv: x.conv, exited: make(chan struct{})})
	x.d = r.mgr().deliver
	x.d.slots = x.slots
	x.d.event = func(_ context.Context, typ string, _ ident.AgentID, _ ident.TicketID, _ any) {
		x.events = append(x.events, typ)
	}
	return x
}

func (x *delivering) queue(t *testing.T, kind state.MessageKind, body string) {
	t.Helper()
	_, err := x.r.mgr().opts.State.Messages.Enqueue(context.Background(), &state.NewMessage{
		From: state.UserParty, To: state.AgentParty(x.r.id), Kind: kind, Body: body,
	})
	require.NoError(t, err)
}

func (x *delivering) pending(t *testing.T) []state.Message {
	t.Helper()
	msgs, err := x.d.pending(context.Background(), x.r)
	require.NoError(t, err)
	return msgs
}

// What each answer from the harness comes to: a refusal with a person in
// the session is held (a pointer typed under them isn't tried again), a
// pointer nobody took is its own outcome, and any other failure is nothing
// delivered. Whatever didn't reach the agent is queued again; a pointer it
// typed did reach it.
func TestADeliveryReportsWhatCameOfIt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name            string
		err             error
		kind            deliveryKind
		unsubmitted     bool
		stillQueued     bool
		recordedAndSent bool
	}{
		{name: "sent", kind: deliverySent, recordedAndSent: true},
		{name: "a person in the session", err: harness.ErrAttached, kind: deliveryHeld, stillQueued: true},
		{name: "a pointer typed under a person", err: fmt.Errorf("%w: %w", harness.ErrAttached, harness.ErrUnsubmitted),
			kind: deliveryHeld, unsubmitted: true},
		{name: "a pointer nobody took", err: harness.ErrUnsubmitted, kind: deliveryUnsubmitted},
		{name: "a failed send", err: errors.New("broken pipe"), kind: deliveryNone, stillQueued: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			x := newDelivering(t, tc.err)
			x.queue(t, state.KindTell, "hello")

			out := x.d.deliver(context.Background(), x.r, x.r.session(), x.pending(t))

			assert.Equal(t, tc.kind, out.kind)
			assert.True(t, out.claimed, "it took a slot, whatever came of it")
			assert.Equal(t, tc.unsubmitted, out.unsubmitted)
			if tc.err != nil {
				assert.ErrorIs(t, out.err, tc.err)
			}
			assert.Equal(t, tc.stillQueued, len(x.pending(t)) == 1, "queued again")
			assert.Len(t, x.conv.sent, 1, "one send, whatever came of it")
			if tc.recordedAndSent {
				assert.True(t, out.turn)
				assert.Equal(t, []string{EventDelivered}, x.events)
			} else {
				assert.Empty(t, x.events, "only a delivery that went is recorded")
			}
		})
	}
}

// With no slot to take, nothing is sent: the agent waits in the queue (the
// slots' to keep), its messages with it.
func TestADeliveryWithNoFreeSlotWaitsForOne(t *testing.T) {
	t.Parallel()
	x := newDelivering(t, nil)
	x.slots.took = false
	x.queue(t, state.KindTell, "hello")

	out := x.d.deliver(context.Background(), x.r, x.r.session(), x.pending(t))

	assert.Equal(t, deliveryWaiting, out.kind)
	assert.False(t, out.claimed)
	assert.Empty(t, x.conv.sent)
	assert.Len(t, x.pending(t), 1)
}

// A steer goes into the running turn: it takes no slot, and is recorded as
// a steer.
func TestASteerTakesNoSlot(t *testing.T) {
	t.Parallel()
	x := newDelivering(t, nil)
	x.queue(t, state.KindTell, "hello")
	msgs := x.pending(t)

	out := x.d.steer(context.Background(), x.r, x.r.session(), msgs)

	assert.Equal(t, deliverySent, out.kind)
	assert.False(t, out.turn)
	assert.False(t, out.claimed)
	assert.Empty(t, x.slots.taken)
	got, err := x.r.mgr().opts.State.Messages.Log(context.Background(), &state.LogQuery{})
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, state.DeliverySteer, got[0].DeliveryPath)
}

// A delivery says whether it was only nudges, for the machine to end the
// agent's run of them on anything else: a nudge it ignores must still count
// towards its stall.
func TestADeliverySaysWhetherItWasOnlyNudges(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		kind state.MessageKind
		want bool
	}{
		{state.KindTell, false},
		{state.KindNudge, true},
	} {
		t.Run(string(tc.kind), func(t *testing.T) {
			t.Parallel()
			x := newDelivering(t, nil)
			x.queue(t, tc.kind, "carry on")

			out := x.d.deliver(context.Background(), x.r, x.r.session(), x.pending(t))

			require.Equal(t, deliverySent, out.kind)
			assert.Equal(t, tc.want, out.nudges)
		})
	}
}

// Nothing pending is nothing to deliver, and gives up a slot queue place
// that would only hold up the pool; a failed read leaves the place, for
// the scheduler's next pass to try again.
func TestNothingPendingGivesUpTheQueuePlace(t *testing.T) {
	t.Parallel()
	x := newDelivering(t, nil)

	msgs, err := x.d.pending(context.Background(), x.r)
	require.NoError(t, err)
	assert.Empty(t, msgs)
	assert.Equal(t, []ident.AgentID{x.r.id}, x.slots.dequeued)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = x.d.pending(ctx, x.r)
	assert.Error(t, err)
	assert.Len(t, x.slots.dequeued, 1, "a failed read keeps it")
}

// A new agent's first message is queued and sent as its first turn, on the
// slot its start holds: no slot is taken, and no delivery recorded.
func TestAKickOffIsSentOnTheStartsSlot(t *testing.T) {
	t.Parallel()
	x := newDelivering(t, nil)

	out := x.d.kickOff(context.Background(), x.r, x.r.session(), "your ticket")

	assert.Equal(t, deliverySent, out.kind)
	assert.True(t, out.turn)
	assert.Empty(t, x.slots.taken)
	assert.Empty(t, x.events)
	require.Len(t, x.conv.sent, 1)
	assert.Equal(t, "[slop-bot] your ticket", x.conv.sent[0].Text)
	assert.Empty(t, x.pending(t), "marked delivered")
}

// A pointer marks what it points at, which the inbox then keeps showing the
// agent, and says how many there are without saying what they are.
func TestAPointerMarksWhatItPointsAt(t *testing.T) {
	t.Parallel()
	x := newDelivering(t, nil)
	x.d.cli = "/bin/slop-bot"
	x.queue(t, state.KindTell, "one")
	x.queue(t, state.KindTell, "two")
	msgs := x.pending(t)
	for _, msg := range msgs {
		require.NoError(t, x.r.mgr().opts.State.Messages.MarkDelivered(context.Background(), msg.ID, state.DeliveryTurn))
	}

	text := x.d.pointer([]*harness.Message{{IDs: []int64{msgs[0].ID, msgs[1].ID}}})

	assert.Equal(t, "[slop-bot] You have 2 new messages: run `/bin/slop-bot inbox` to read them, then carry on.", text)
	inbox, err := x.r.mgr().opts.State.Messages.AgentInbox(context.Background(), x.r.id)
	require.NoError(t, err)
	assert.Len(t, inbox, 2, "kept in the inbox the pointer sends it to")
	assert.Contains(t, x.d.pointer([]*harness.Message{{IDs: []int64{msgs[0].ID}}}), "a new message: run `/bin/slop-bot inbox` to read it,")
}

func TestDeliveryBoundsFileBatchBeforeClaim(t *testing.T) {
	t.Parallel()
	x := newDelivering(t, nil)
	store := x.r.mgr().opts.State.Messages
	for _, count := range []int{8, 1} {
		_, err := store.Enqueue(t.Context(), &state.NewMessage{
			From: state.UserParty, To: state.AgentParty(x.r.id), Kind: state.KindTell,
			Files: &state.MessageFiles{Ticket: "different", Refs: make([]harness.FileRef, count)},
		})
		require.NoError(t, err)
	}
	batch := x.pending(t)
	require.Len(t, batch, 1)
	out := x.d.deliver(t.Context(), x.r, x.r.session(), batch)
	require.ErrorIs(t, out.err, ErrNotYourTicket)
	assert.Empty(t, x.conv.sent)
	pending, err := store.Pending(t.Context(), state.AgentParty(x.r.id))
	require.NoError(t, err)
	require.Len(t, pending, 2)
	assert.Nil(t, pending[0].DeliveredAt)
}

func TestMissingWorkerFileLeavesMessageQueued(t *testing.T) {
	t.Parallel()
	x := newDelivering(t, nil)
	_, err := x.r.mgr().opts.State.Messages.Enqueue(t.Context(), &state.NewMessage{
		From: state.UserParty, To: state.AgentParty(x.r.id), Kind: state.KindTell,
		Files: &state.MessageFiles{Ticket: x.r.ticket, Refs: []harness.FileRef{{RevisionID: "11d0cf35-7388-4cbc-8ba4-84874791a006"}}},
	})
	require.NoError(t, err)
	out := x.d.deliver(t.Context(), x.r, x.r.session(), x.pending(t))
	require.Error(t, out.err)
	assert.Empty(t, x.conv.sent)
	assert.Len(t, x.pending(t), 1)
}
