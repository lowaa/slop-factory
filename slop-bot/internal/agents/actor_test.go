package agents_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Tests of what the per-agent actors (WP3) fixed: slow work for one agent
// holds up no other, and a slot a hand-back carries isn't lost.

// git making the worktree for one agent's new repo runs on that agent's
// actor, not the scheduler: another ticket is started meanwhile (CONC-4).
func TestANewReposWorktreeHoldsUpNoOtherTicket(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, tk, _ := f.startedAgent("slow", func(nt *tickets.NewTicket) { nt.Repos = nil })
	entered, release := make(chan struct{}), make(chan struct{})
	f.wts.mu.Lock()
	f.wts.beforeCreate = func(_ context.Context, ticket ident.TicketID) error {
		if ticket == tk.ID {
			close(entered)
			<-release
		}
		return nil
	}
	f.wts.mu.Unlock()
	repos := []string{"app"}
	_, err := f.tickets.Update(context.Background(), ident.UserPrincipal(), tk.ID, &tickets.TicketChange{Repos: &repos})
	require.NoError(t, err)
	<-entered

	other := f.file("other", nil)
	f.user(f.session())
	assert.Equal(t, other.ID, f.agentFor(other.ID).Ticket, "started while git held the first")
	close(release)
	assert.Contains(t, f.user(s).Text, "also touches these repos")
}

// A hand-back's delivery held for a person in the session keeps the slot
// the hand-back carried, for its retry: new work doesn't take it meanwhile
// (CONC-10).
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
	// The retry was armed before HandBack returned.
	resumed := f.session()
	f.clock.Advance(agents.HeldRetry)
	assert.Contains(t, f.user(resumed).Text, "A person worked with you directly")
}
