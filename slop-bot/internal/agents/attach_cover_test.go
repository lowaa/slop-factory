package agents_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Tests of attach and hand-back paths the agents redesign (WP3) moves into
// an actor's state machine, through the manager's public surface.

// countResumes counts the harness starts that resume a conversation.
func (f *fixture) countResumes() *atomic.Int32 {
	var n atomic.Int32
	f.hooks.set(func(h *harnessHooks) {
		h.start = func(_ context.Context, _ *harness.Workspace, resume *harness.ConversationRef) error {
			if resume != nil {
				n.Add(1)
			}
			return nil
		}
	})
	return &n
}

// An attach to a parked agent can't take over a process that isn't there:
// it is refused, saying so, and the agent is queued to be resumed (with no
// message, which would answer its asks), so attaching again works.
func TestAttachingAParkedAgentResumesItForTheNextAttach(t *testing.T) {
	t.Parallel()
	f := newFixture(t, twoLive)
	s1, a1 := f.waitingAgent("first", nil)
	f.clock.Advance(time.Minute) // a1 has waited longest
	f.waitingAgent("second", nil)
	f.file("third", nil)
	f.await(agents.EventParked, of(a1.Agent))
	s3 := f.session()
	f.user(s3)

	target, err := f.mgr.Terminal(f.ctx(), a1.Agent)
	require.NoError(t, err)
	assert.Empty(t, target.Mode)
	_, err = f.mgr.Attach(f.ctx(), &agents.AttachRequest{Terminal: target, Holder: holder})
	require.ErrorIs(t, err, agents.ErrNoLiveAgent)

	_, err = f.mgr.Attach(f.ctx(), &agents.AttachRequest{Target: string(a1.Agent), Holder: holder})
	require.ErrorIs(t, err, agents.ErrNoLiveAgent)
	assert.Contains(t, err.Error(), "parked")
	// The third waits on the user too, freeing the slot and a process.
	a3 := f.agentFor(f.ticketTitled("third"))
	f.turn(s3, func() { f.ask(ident.AgentPrincipal(a3.ID, a3.Ticket)) })
	resumed := f.session()
	assert.Equal(t, s1.ID, resumed.ID)
	f.await(agents.EventResumed, of(a1.Agent))
	assert.Equal(t, 1, f.openAsks(a1.Agent), "its question still waits on the user")

	_, err = f.mgr.Attach(f.ctx(), &agents.AttachRequest{Target: string(a1.Agent), Holder: holder})
	require.NoError(t, err)
}

// A hand-back that lands while its agent is being ended (its ticket was
// cancelled during the attach) ends with it: nothing is resumed for it.
func TestAHandBackRacingTheAgentsEndResumesNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, a := f.working("t")
	f.attached(s, a, &agents.AttachRequest{})
	resumes := f.countResumes()
	inCleanup, release := make(chan struct{}), make(chan struct{})
	f.wts.mu.Lock()
	f.wts.beforeCleanup = func() { close(inCleanup); <-release }
	f.wts.mu.Unlock()
	f.setStatus(a.Ticket, tickets.StatusCancelled)
	<-inCleanup // the agent is ending, its end's work not yet done

	out, err := f.mgr.HandBack(f.ctx(), a.ID, holder, "the person quit the TUI")
	require.NoError(t, err)
	assert.Equal(t, agents.Ended, out)
	assert.Zero(t, resumes.Load(), "no conversation was resumed for it")
	close(release)
	f.await(agents.EventFinished, of(a.ID))
	f.noLiveAgent(a.Ticket)

	// And once it has gone, a hand-back finds nothing to run.
	out, err = f.mgr.HandBack(f.ctx(), a.ID, holder, "again")
	if err == nil {
		assert.Equal(t, agents.Ended, out)
	} else {
		assert.ErrorIs(t, err, agents.ErrNotAttached)
	}
	assert.Zero(t, resumes.Load())
}

// A harness whose protocol reports the conversation's id can hand back a
// different one: the next restart resumes the one that was running, not
// the one the attach started from.
func TestAConversationIDChangedByAnAttachIsWhatARestartResumes(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, a := f.working("t")
	f.attached(s, a, &agents.AttachRequest{})
	f.hooks.set(func(h *harnessHooks) {
		h.start = func(_ context.Context, _ *harness.Workspace, resume *harness.ConversationRef) error {
			if resume != nil && resume.ID == s.ID {
				resume.ID = "conv-after-attach"
			}
			return nil
		}
	})
	out, err := f.mgr.HandBack(f.ctx(), a.ID, holder, "the person quit the TUI")
	require.NoError(t, err)
	require.Equal(t, agents.Resumed, out)
	back := f.session()
	require.Equal(t, "conv-after-attach", back.ID)
	f.user(back)
	handed := f.await(agents.EventHandedBack, of(a.ID))
	assert.Contains(t, string(handed.Payload), `"conversation_was":"`+s.ID+`"`)
	// Its turn ends waiting on the user, so the restart's drain has none to
	// wait for.
	f.turn(back, func() { f.ask(ident.AgentPrincipal(a.ID, a.Ticket)) })
	f.await(agents.EventState, func(e *state.Event) bool { return e.Agent == a.ID && toState(state.StateWaitingUser)(e) })

	f.hooks.set(func(h *harnessHooks) { h.start = nil })
	f.restartWith(nil)
	resumed := f.session()
	assert.Equal(t, "conv-after-attach", resumed.ID)
	rec, err := f.state.Agents.Get(f.ctx(), a.ID)
	require.NoError(t, err)
	assert.Equal(t, state.ModeProgrammatic, rec.Mode)
}
