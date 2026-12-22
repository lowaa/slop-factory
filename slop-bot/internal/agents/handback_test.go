package agents_test

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentstore"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// blockResumes makes every resume wait in the harness's start: entered is
// closed once the first has begun, and each returns once release is closed
// or its context ends, whichever is first, closing cancelled at the first of
// the latter. There may be several: a resumed agent's fake exits as the test
// is torn down, and the manager, not yet stopped, resumes it again.
func (f *fixture) blockResumes() (entered, release, cancelled chan struct{}) {
	entered, release, cancelled = make(chan struct{}), make(chan struct{}), make(chan struct{})
	var enteredOnce, cancelledOnce sync.Once
	f.hooks.set(func(h *harnessHooks) {
		h.start = func(ctx context.Context, _ *harness.Workspace, resume *harness.ConversationRef) error {
			if resume == nil {
				return nil
			}
			enteredOnce.Do(func() { close(entered) })
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				cancelledOnce.Do(func() { close(cancelled) })
				return ctx.Err()
			}
		}
	})
	return entered, release, cancelled
}

// A ticket cancelled while its agent is being handed back ends the agent:
// the conversation the hand-back started is stopped, not adopted for an
// agent that has ended.
func TestATicketCancelledDuringAHandBackLeavesNothingRunning(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, a := f.working("t")
	f.attached(s, a, &agents.AttachRequest{})
	entered, release, _ := f.blockResumes()
	out := make(chan agents.HandBackOutcome, 1)
	go func() {
		o, err := f.mgr.HandBack(f.ctx(), a.ID, holder, "the person quit the TUI")
		assert.NoError(t, err)
		out <- o
	}()
	<-entered
	f.setStatus(a.Ticket, tickets.StatusCancelled)
	f.await(agents.EventFinished, func(e *state.Event) bool { return e.Agent == a.ID })
	close(release)
	resumed := f.session()
	assert.Equal(t, agents.Ended, <-out)
	_, err := resumed.Await(f.ctx(), "never sent")
	assert.ErrorContains(t, err, "session ended", "the resumed conversation was stopped")
	f.noLiveAgent(a.Ticket)
}

// The worktrees of an agent that ends while its hand-back resumes are
// cleaned up only once the resume has landed and the conversation it
// brought up is stopped: until then the harness may be starting in them.
func TestAnEndDuringAHandBackCleansUpOnceTheResumeHasStopped(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, a := f.working("t")
	f.attached(s, a, &agents.AttachRequest{})
	entered, release, _ := f.blockResumes()
	cleaning := make(chan struct{})
	f.wts.mu.Lock()
	f.wts.beforeCleanup = func() { close(cleaning) }
	f.wts.mu.Unlock()
	go func() { _, _ = f.mgr.HandBack(f.ctx(), a.ID, holder, "the person quit the TUI") }()
	<-entered
	f.setStatus(a.Ticket, tickets.StatusCancelled)
	f.await(agents.EventFinished, func(e *state.Event) bool { return e.Agent == a.ID })
	select {
	case <-cleaning:
		require.FailNow(t, "cleaned up while the resume was still starting")
	default:
	}

	close(release)
	resumed := f.session()
	_, err := resumed.Await(f.ctx(), "never sent")
	assert.ErrorContains(t, err, "session ended", "the resumed conversation was stopped")
	<-cleaning
}

// A hand-back's resume is a start: Stop cancels a hung one and waits for
// it, rather than returning while it can still adopt a conversation.
func TestStopCancelsAHungHandBackAndWaitsForIt(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, a := f.working("t")
	f.attached(s, a, &agents.AttachRequest{})
	entered, _, cancelled := f.blockResumes()
	out := make(chan error, 1)
	go func() {
		_, err := f.mgr.HandBack(context.Background(), a.ID, holder, "the person quit the TUI")
		out <- err
	}()
	<-entered
	require.NoError(t, f.mgr.Stop(f.ctx()))
	select {
	case <-cancelled:
	default:
		t.Fatal("Stop returned before the hand-back's start was cancelled")
	}
	assert.Error(t, <-out)
}

// A hand-back's delivery goes on the slot the attach kept, even with
// another agent queued for one ahead of it: the slot was the agent's all
// along.
func TestAHandBackDeliversOnItsCarriedSlotAheadOfTheQueue(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSlot)
	_, b := f.waitingAgent("waiting", nil)
	s, a := f.working("worked")
	f.attached(s, a, &agents.AttachRequest{})
	f.tell(b.Agent, "CSV")
	require.Equal(t, []ident.TicketID{b.Ticket}, f.queuedTickets(state.PoolNormal), "queued: the attach holds the slot")

	_, err := f.mgr.HandBack(f.ctx(), a.ID, holder, "the person quit the TUI")
	require.NoError(t, err)
	assert.Contains(t, f.user(f.session()).Text, "A person worked with you directly")
	assert.Equal(t, 1, f.pending(b.Agent), "the queued agent still waits")
}

// A hand-back whose notice can't be queued has nothing to deliver: the slot
// it carried for it goes back, to the agent queued for one, rather than
// held by an agent with nothing to do; and the notice, queued once state.db
// takes it, is delivered after all.
func TestAHandBackWhoseNoticeCantBeQueuedGivesItsSlotBack(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSlot)
	sB, b := f.waitingAgent("waiting", nil)
	s, a := f.working("worked")
	f.attached(s, a, &agents.AttachRequest{})
	f.tell(b.Agent, "CSV")
	require.Equal(t, []ident.TicketID{b.Ticket}, f.queuedTickets(state.PoolNormal), "queued: the attach holds the slot")
	f.failOn("BEFORE INSERT ON messages WHEN NEW.kind = 'system'")

	_, err := f.mgr.HandBack(f.ctx(), a.ID, holder, "the person quit the TUI")
	require.NoError(t, err)
	resumed := f.session()
	assert.Contains(t, f.user(sB).Text, "CSV", "the carried slot went back")

	<-f.logs.seen("queueing a notice; tried again later")
	// Taken after the failure, and its retry armed; it waits for the slot,
	// which b's turn, ending on a question, gives it.
	f.tell(a.ID, "carry on")
	f.turn(sB, func() { f.ask(b) })
	assert.Contains(t, f.user(resumed).Text, "carry on")
	f.turn(resumed, func() { f.ask(ident.AgentPrincipal(a.ID, a.Ticket)) })

	f.dropFailure()
	f.clock.Advance(agentstore.DefaultBackoff.First)
	assert.Contains(t, f.user(resumed).Text, "A person worked with you directly", "queued late, and delivered")
}

// A hand-back's lease is let go of by the machine's step that takes it: one
// that can't be written is owed, tried again until it lands, and the
// hand-back goes ahead.
func TestAHandBackWhoseReleaseFailsGoesAheadAndOwesTheRelease(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, a := f.working("t")
	f.attached(s, a, &agents.AttachRequest{})
	f.failOn("BEFORE UPDATE OF lease_holder ON agents")

	out, err := f.mgr.HandBack(f.ctx(), a.ID, holder, "the person quit the TUI")
	require.NoError(t, err)
	assert.Equal(t, agents.Resumed, out)
	<-f.logs.seen("releasing an attach lease; tried again later")
	got, err := f.state.Agents.Get(f.ctx(), a.ID)
	require.NoError(t, err)
	assert.NotNil(t, got.Lease, "held while its release can't be written")
	f.dropFailure()
}

// A restart that finds a hand-back interrupted (attached, its lease let go)
// resumes the agent even if recording that fails: it is never left with no
// machine and its ticket taken.
func TestARestartResumesAnInterruptedHandBackItCantRecord(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, a := f.working("t")
	f.attached(s, a, &agents.AttachRequest{})
	f.restartWith(func() {
		require.NoError(t, f.state.Agents.ReleaseLease(f.ctx(), a.ID, holder))
		f.failOn("BEFORE UPDATE OF state ON agents")
	})

	resumed := f.session()
	assert.True(t, resumed.Resumed, "resumed by id, not left stranded")
	assert.Equal(t, s.ID, resumed.ID)
	f.dropFailure()
}

// A hand-back has delivered what was held by the time it returns: a person
// who detaches and goes straight on (ends the turn, attaches again) can't
// overtake it.
func TestAHandBackHasDeliveredWhenItReturns(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, a := f.working("t")
	f.attached(s, a, &agents.AttachRequest{})

	_, err := f.mgr.HandBack(f.ctx(), a.ID, holder, "the person quit the TUI")
	require.NoError(t, err)

	evs, err := f.state.Events.ReadAfter(f.ctx(), 0, 1000)
	require.NoError(t, err)
	delivered := false
	for i := range evs {
		delivered = delivered || (evs[i].Agent == a.ID && string(evs[i].Type) == agents.EventDelivered)
	}
	assert.True(t, delivered, "the hand-back's note went before HandBack returned")
}

// A hand-back's delivery held for a person in the session keeps the slot
// the hand-back carried, for its retry: new work doesn't take it meanwhile.
func TestAHeldHandBackDeliveryKeepsItsCarriedSlot(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSlot)
	s, a := f.working("t")
	f.attached(s, a, &agents.AttachRequest{})
	f.failFirstSend(a.ID, harness.ErrAttached)

	out, err := f.mgr.HandBack(f.ctx(), a.ID, holder, "the person quit the TUI")
	require.NoError(t, err)
	require.Equal(t, agents.Resumed, out)
	f.await(agents.EventState, withReason(state.StateIdle, "a person is in its session"))

	assert.Equal(t, 1, f.mgr.PoolUsage()[0].Active, "it holds the slot it was handed back with")
	// The retry is due a HeldRetry after the hold, whenever it is armed.
	resumed := f.session()
	f.clock.Advance(agents.HeldRetry)
	assert.Contains(t, f.user(resumed).Text, "A person worked with you directly")
}

// A turn the person in the session drives, before the held delivery's
// retry, spends the slot the hand-back carried: the turn holds a slot by
// itself. Here the agent reads its messages and asks, so no delivery is
// left to take the slot; still carried, it would be held by a waiting agent
// for good.
func TestATurnAPersonDrivesSpendsAHeldHandBacksSlot(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSlot)
	s, a := f.working("t")
	f.attached(s, a, &agents.AttachRequest{})
	f.failFirstSend(a.ID, harness.ErrAttached)
	_, err := f.mgr.HandBack(f.ctx(), a.ID, holder, "the person quit the TUI")
	require.NoError(t, err)
	f.await(agents.EventState, withReason(state.StateIdle, "a person is in its session"))
	resumed := f.session()

	f.do(resumed, fake.Command{Cmd: fake.CmdTurnStart})
	f.await(agents.EventState, withReason(state.StateRefining, "turn started"))
	unread, err := f.state.Messages.Unread(f.ctx(), state.AgentParty(a.ID))
	require.NoError(t, err)
	require.NotEmpty(t, unread)
	ids := make([]int64, len(unread))
	for i, msg := range unread {
		ids[i] = msg.ID
	}
	_, err = f.state.Messages.MarkRead(f.ctx(), state.AgentParty(a.ID), ids)
	require.NoError(t, err)
	_, err = f.mgr.Ask(f.ctx(), ident.AgentPrincipal(a.ID, a.Ticket), "CSV or XLSX?", nil, "")
	require.NoError(t, err)
	f.do(resumed, fake.Command{Cmd: fake.CmdTurnEnd})
	f.await(agents.EventState, toState(state.StateWaitingUser))

	assert.Zero(t, f.mgr.PoolUsage()[0].Active, "the slot is free for other work")
}
