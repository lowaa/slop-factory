package agents_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Blockers gate the work. An open ticket that has one is neither claimed nor
// started, holds up nothing behind it, and starts once the blocker is gone.
func TestABlockedOpenTicketWaitsWithoutAClaim(t *testing.T) {
	t.Parallel()
	f := newSteppedFixture(t, "")
	claims := f.countClaims()
	blocker := f.unassigned("blocker")
	blocked := f.file("blocked", func(nt *tickets.NewTicket) {
		nt.Status, nt.BlockedOn = tickets.StatusOpen, []ident.TicketID{blocker.ID}
	})
	plain := f.file("plain", nil)
	f.pass()
	assert.Equal(t, plain.ID, f.await(agents.EventSpawned, nil).Ticket)
	f.startsOver()
	f.noLiveAgent(blocked.ID)
	assert.Equal(t, int32(1), claims.Load(), "no claim was made on the blocked one")

	_, err := f.tickets.RemoveBlocker(f.ctx(), ident.UserPrincipal(), blocked.ID, blocker.ID)
	require.NoError(t, err)
	f.pass()
	assert.Equal(t, blocked.ID, f.await(agents.EventSpawned, nil).Ticket)
}

// A ticket another host holds is that host's: this one neither tries to claim
// it nor lets its claim go, even where it needs what this host lacks. It
// starts here once the other lets it go.
func TestATicketAnotherHostHoldsIsLeftToIt(t *testing.T) {
	t.Parallel()
	f := newSteppedFixture(t, "host: {name: attic}\n")
	ctx, user := f.ctx(), ident.UserPrincipal()
	den := &tickets.Machine{ID: "den", Provides: []string{"gpu"}}
	var held []ident.TicketID
	for _, needs := range [][]string{nil, {"gpu"}} {
		tk := f.file("held", func(nt *tickets.NewTicket) { nt.Assignee, nt.Needs = "", needs })
		_, err := f.tickets.Claim(ctx, user, tk.ID, den)
		require.NoError(t, err)
		_, err = f.tickets.Assign(ctx, user, tk.ID, "ada")
		require.NoError(t, err)
		held = append(held, tk.ID)
	}
	claims := f.countClaims()
	plain := f.file("plain", nil)
	f.pass()
	assert.Equal(t, plain.ID, f.await(agents.EventSpawned, nil).Ticket)
	f.startsOver()
	assert.Equal(t, int32(1), claims.Load(), "no claim was made for the system to refuse")
	for _, id := range held {
		f.noLiveAgent(id)
		assert.Equal(t, den.ID, f.ticket(id).ClaimedBy)
	}

	_, err := f.tickets.Release(ctx, user, held[0], den.ID)
	require.NoError(t, err)
	f.pass()
	assert.Equal(t, held[0], f.await(agents.EventSpawned, nil).Ticket)
}

// A ticket can come to need another host between its claim and its agent.
// The start under way has it, so a pass doesn't let the claim go: another
// host could take the ticket and both would work it.
func TestAPassKeepsTheClaimOfAStartInFlight(t *testing.T) {
	t.Parallel()
	f := newSteppedFixture(t, "host: {name: attic}\n")
	claimed, carryOn := make(chan struct{}), make(chan struct{})
	f.wts.mu.Lock()
	f.wts.beforeCreate = func(ctx context.Context) error {
		close(claimed)
		select {
		case <-carryOn:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	f.wts.mu.Unlock()
	tk := f.file("render", nil)
	f.pass()
	select {
	case <-claimed:
	case <-f.ctx().Done():
		require.FailNow(t, "the start never made its worktree")
	}
	f.setNeeds(tk.ID, "gpu")
	f.pass()
	assert.Equal(t, machine, f.ticket(tk.ID).ClaimedBy)

	close(carryOn)
	assert.Equal(t, tk.ID, f.await(agents.EventSpawned, nil).Ticket)
}
