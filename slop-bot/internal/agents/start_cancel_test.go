package agents_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// A ticket cancelled while its new agent's kick-off is still to be sent
// stops the conversation first, so the kick-off is refused. That is the
// agent's end, not a failed start: it finishes as any cancelled agent does.
func TestATicketCancelledBeforeItsAgentsKickOffEndsTheAgent(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	sending, release, stopping := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var stopped sync.Once
	f.hooks.set(func(h *harnessHooks) {
		h.send = func(context.Context, ident.AgentID, *harness.Message) error {
			close(sending)
			<-release
			// What a driver answers once its stop has begun.
			return harness.ErrStopping
		}
		h.stop = func(ident.AgentID) { stopped.Do(func() { close(stopping) }) }
	})
	tk := f.file("t", nil)
	<-sending
	f.setStatus(tk.ID, tickets.StatusCancelled)
	<-stopping
	close(release)

	f.endedByCancel(tk.ID)
	assert.Zero(t, f.count(ofType("", agents.EventSpawnFailed)), "the start didn't fail")
}

// A start that fails on a ticket cancelled meanwhile has nothing to park:
// its agent, which has no machine yet to be given the end, ends all the same.
func TestAFailedStartOfACancelledTicketEndsTheAgent(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	starting, release := make(chan struct{}), make(chan struct{})
	f.hooks.set(func(h *harnessHooks) {
		h.start = func(context.Context, *harness.Workspace, *harness.ConversationRef) error {
			close(starting)
			<-release
			return errors.New("no such binary")
		}
	})
	tk := f.file("t", nil)
	<-starting
	f.setStatus(tk.ID, tickets.StatusCancelled)
	close(release)

	f.endedByCancel(tk.ID)
}

// endedByCancel waits for the agent of a cancelled ticket to finish, and
// checks the user has nothing to do about it.
func (f *fixture) endedByCancel(ticket ident.TicketID) {
	f.t.Helper()
	finished := f.awaitExcept(agents.EventFinished, func(e *state.Event) bool { return e.Ticket == ticket },
		ofType("", agents.EventReleased, agents.EventMisconfigure))
	assert.Equal(f.t, agentfsm.EndCancelled, reason(finished))
	f.mgr.WaitStarts()
	f.noLiveAgent(ticket)
	assert.Equal(f.t, []ident.TicketID{ticket}, f.wts.cleanups, "cleaned up once")
	assert.Zero(f.t, f.count(ofType("", agents.EventUserTold)), "nothing for the user to fix")
	assert.Equal(f.t, tickets.StatusCancelled, f.ticket(ticket).Status)
}
