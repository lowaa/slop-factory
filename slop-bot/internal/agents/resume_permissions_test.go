package agents_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// A parked agent resumes on the briefing it started with, which keeps the
// model's cache: a change to its AutoMerge meanwhile reaches it as a
// message instead, with its answer.
func TestAResumedAgentIsToldOfAChangedAutoMerge(t *testing.T) {
	t.Parallel()
	f := newFixture(t, twoLive)
	s1, a1 := f.waitingAgent("first", nil)
	briefing := filepath.Join(f.paths.AgentDir(string(a1.Agent)), "briefing.md")
	briefed, err := os.ReadFile(briefing)
	require.NoError(t, err)
	f.clock.Advance(time.Minute)
	_, a2 := f.waitingAgent("second", nil)
	f.file("third", nil)
	f.await(agents.EventParked, of(a1.Agent))
	s3 := f.session()
	f.user(s3)

	on := true
	_, err = f.tickets.Update(f.ctx(), ident.UserPrincipal(), a1.Ticket, &tickets.TicketChange{AutoMerge: &on})
	require.NoError(t, err)
	f.do(s3, fake.Command{Cmd: fake.CmdTurnStart})
	f.tell(a1.Agent, "CSV")
	f.clock.Advance(time.Minute)
	a3 := f.agentFor(f.ticketTitled("third"))
	f.ask(ident.AgentPrincipal(a3.ID, a3.Ticket))
	f.do(s3, fake.Command{Cmd: fake.CmdTurnEnd})
	f.await(agents.EventParked, of(a2.Agent))

	resumed := f.session()
	require.Equal(t, s1.ID, resumed.ID)
	now, err := os.ReadFile(briefing)
	require.NoError(t, err)
	assert.Equal(t, string(briefed), string(now), "the briefing's bytes are the ones it started with")
	assert.Contains(t, string(now), "does **not** have AutoMerge")
	got := f.user(resumed).Text
	assert.Contains(t, got, "Ticket "+string(a1.Ticket)+" has **AutoMerge**: once your checks pass, merge it yourself")
	assert.Contains(t, got, "CSV")
	assert.NotContains(t, got, "Autonomy is", "only what changed")
}
