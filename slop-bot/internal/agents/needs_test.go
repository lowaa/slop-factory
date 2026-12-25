package agents_test

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func needing(labels ...string) func(*tickets.NewTicket) {
	return func(nt *tickets.NewTicket) { nt.Needs = labels }
}

// setNeeds has the user replace ticket's needs.
func (f *fixture) setNeeds(ticket ident.TicketID, labels ...string) {
	f.t.Helper()
	_, err := f.tickets.Update(f.ctx(), ident.UserPrincipal(), ticket, &tickets.TicketChange{Needs: &labels})
	require.NoError(f.t, err)
	f.mgr.Kick()
}

// countClaims counts every claim from now on.
func (f *fixture) countClaims() *atomic.Int32 {
	f.racing.mu.Lock()
	defer f.racing.mu.Unlock()
	f.racing.claimsMade = &atomic.Int32{}
	return f.racing.claimsMade
}

// A ticket that needs what this host lacks is left alone, not tried and
// refused, and holds up nothing behind it. It starts once it needs nothing
// more.
func TestATicketWaitsForAHostThatProvidesWhatItNeeds(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "host: {name: attic, provides: [blender]}\n")
	claims := f.countClaims()
	gpu := f.file("render", needing("blender", "gpu"))
	pinned := f.file("elsewhere", needing("host:den"))
	plain := f.file("ordinary", nil)
	// The pass that starts the newest has seen the two before it.
	assert.Equal(t, plain.ID, f.await(agents.EventSpawned, nil).Ticket)
	f.mgr.WaitStarts()
	f.noLiveAgent(gpu.ID)
	f.noLiveAgent(pinned.ID)
	assert.Equal(t, int32(1), claims.Load(), "no claim was made for the system to refuse")

	f.setNeeds(gpu.ID, "blender")
	assert.Equal(t, gpu.ID, f.await(agents.EventSpawned, nil).Ticket)
}

// The claim says what the host provides, its own name among it: the system
// refuses one that doesn't cover the ticket's needs.
func TestAHostStartsWhatItProvidesFor(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "host: {name: den, provides: [gpu]}\n")
	tk := f.file("render here", needing("gpu", "host:den"))
	assert.Equal(t, tk.ID, f.await(agents.EventSpawned, nil).Ticket)
	assert.Equal(t, machine, f.ticket(tk.ID).ClaimedBy)
}

// Within a priority, tickets that need something this host provides start
// before those that can run anywhere, oldest first in each; background work
// stays last, whatever it needs.
func TestTicketsThatNeedThisHostStartFirst(t *testing.T) {
	t.Parallel()
	f := newSteppedFixture(t, "host: {name: den, provides: [gpu]}\nconcurrency: {max_active: 1, max_live: 12}\n")
	first, _, p := f.startedAgent("in the slot", nil)
	f.await(agents.EventSpawned, heldFor(p.Ticket))
	f.turnBegun(first, p)

	backgroundGPU := f.file("background gpu", func(nt *tickets.NewTicket) { nt.Background, nt.Needs = true, []string{"gpu"} })
	backgroundPlain := f.file("background", background)
	plain := f.file("plain", nil)
	gpu := f.file("gpu", needing("gpu"))
	plain2 := f.file("plain 2", nil)
	pinned := f.file("pinned", needing("host:den"))
	f.file("unmet", needing("tpu"))
	urgent := f.file("urgent", func(nt *tickets.NewTicket) { nt.Urgent = true })
	// One pass sees them all. Filed under a scheduler running by itself, a
	// slot could free part way through a pass, which then gives it to a
	// ticket behind the ones it has refused.
	f.pass()
	require.Equal(t, urgent.ID, f.await(agents.EventSpawned, nil).Ticket, "urgent work has its own pool, whatever waits for this one")
	f.user(f.session())
	f.startsOver()

	var got []ident.TicketID
	s, by := first, p
	for range 6 {
		// Asking frees the slot for the next.
		f.ask(by)
		f.do(s, fake.Command{Cmd: fake.CmdTurnEnd})
		f.await(agents.EventState, func(e *state.Event) bool { return e.Agent == by.Agent && toState(state.StateWaitingUser)(e) })
		f.pass()
		ev := f.await(agents.EventSpawned, nil)
		got = append(got, ev.Ticket)
		s, by = f.session(), ident.AgentPrincipal(ev.Agent, ev.Ticket)
		f.user(s)
		f.startsOver()
		f.turnBegun(s, by)
	}
	assert.Equal(t, []ident.TicketID{gpu.ID, pinned.ID, plain.ID, plain2.ID, backgroundGPU.ID, backgroundPlain.ID}, got)
}

// Needs gate taking a ticket up. An agent already on it carries on, and so
// does the one a move hands it to: its work is in worktrees on this host.
func TestAStartedTicketStaysWhenItsNeedsChange(t *testing.T) {
	t.Parallel()
	f := newFixtureFor(t, moveCfg+"host: {name: attic}\n", bothHarnesses)
	s, tk, agent := f.startedAgent("Add export", nil)
	f.setNeeds(tk.ID, "gpu")
	f.turn(s, func() { f.ask(agent) })
	f.await(agents.EventState, toState(state.StateWaitingUser))
	assert.Equal(t, agent.Agent, f.agentFor(tk.ID).ID)
	assert.Equal(t, machine, f.ticket(tk.ID).ClaimedBy)

	_, err := f.moveTo(tk.ID, "codex")
	require.NoError(t, err)
	f.awaitMoved(agent.Agent, tk.ID, "codex")
	assert.Equal(t, machine, f.ticket(tk.ID).ClaimedBy)
}

// A claim with no agent behind it (its start waited, say) on a ticket that
// has come to need another host is let go, or no host could ever start it.
func TestAClaimThisHostCantUseIsReleased(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "host: {name: attic}\n")
	ctx := context.Background()
	stranded := f.file("render", func(nt *tickets.NewTicket) { nt.Assignee = "" })
	_, err := f.tickets.Claim(ctx, ident.UserPrincipal(), stranded.ID, &tickets.Machine{ID: machine})
	require.NoError(t, err)
	f.setNeeds(stranded.ID, "gpu")
	_, err = f.tickets.Assign(ctx, ident.UserPrincipal(), stranded.ID, "ada")
	require.NoError(t, err)
	// The pass that starts the newer has dealt with the older.
	plain := f.file("ordinary", nil)
	assert.Equal(t, plain.ID, f.await(agents.EventSpawned, nil).Ticket)
	assert.Empty(t, f.ticket(stranded.ID).ClaimedBy)
	f.noLiveAgent(stranded.ID)
}

// A reload that adds a capability starts what waited for it.
func TestAReloadedCapabilityStartsWaitingTickets(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "host: {name: den}\n")
	tk := f.file("render", needing("gpu"))
	plain := f.file("ordinary", nil)
	assert.Equal(t, plain.ID, f.await(agents.EventSpawned, nil).Ticket)

	dir := filepath.Dir(f.cfg.Repos[0].Path)
	next, err := config.Parse([]byte("host: {name: den, provides: [gpu]}\nrepos: [{name: app, path: "+f.cfg.Repos[0].Path+"}]\n"), dir, dir)
	require.NoError(t, err)
	_, err = f.limits.Reload(f.ctx(), ident.UserPrincipal(), next, func(*config.Reload) error { return nil })
	require.NoError(t, err)
	f.mgr.Kick()
	assert.Equal(t, tk.ID, f.await(agents.EventSpawned, nil).Ticket)
}
