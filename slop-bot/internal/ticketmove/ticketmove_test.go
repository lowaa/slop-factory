package ticketmove_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/ticketmove"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/memory"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

var user = ident.UserPrincipal()

// filled is a store with the same three tickets each time.
func filled(t *testing.T, zone *time.Location) *memory.System {
	t.Helper()
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	s := memory.NewStore(&tickets.Config{}, func() time.Time { return at.In(zone) }).Open()
	for _, title := range []string{"one", "two", "three"} {
		_, err := s.Create(t.Context(), user, &tickets.NewTicket{Title: title})
		require.NoError(t, err)
	}
	_, err := s.Comment(t.Context(), user, "1", "said")
	require.NoError(t, err)
	_, err = s.AddBlocker(t.Context(), user, "2", "1")
	require.NoError(t, err)
	_, err = s.Claim(t.Context(), user, "1", &tickets.Machine{ID: "m1", Provides: []string{"host:den"}})
	require.NoError(t, err)
	return s
}

func compare(t *testing.T, change func(s *memory.System)) *ticketmove.Report {
	t.Helper()
	is := filled(t, time.FixedZone("far", 8*3600))
	change(is)
	r, err := ticketmove.Compare(t.Context(), filled(t, time.UTC), is)
	require.NoError(t, err)
	return r
}

func TestCompareFindsEachDifference(t *testing.T) {
	t.Parallel()
	assert.Equal(t, &ticketmove.Report{Tickets: 3, Comments: 2, Blockers: 1, Claims: 1, Differences: []string{}},
		compare(t, func(*memory.System) {}), "the same moment in another zone is the same")
	for name, tc := range map[string]struct {
		change func(s *memory.System) error
		want   []string
	}{
		"a comment": {func(s *memory.System) error { _, err := s.Comment(t.Context(), user, "3", "new"); return err },
			[]string{"ticket 3 differs in Comments"}},
		"a claim": {func(s *memory.System) error { _, err := s.Release(t.Context(), user, "1", "m1"); return err },
			[]string{"ticket 1 differs in ClaimedBy, ClaimedHost"}},
		"a ticket more": {func(s *memory.System) error {
			_, err := s.Create(t.Context(), user, &tickets.NewTicket{Title: "four"})
			return err
		}, []string{"ticket 4 is only on the server"}},
		"a blocker": {func(s *memory.System) error { _, err := s.AddBlocker(t.Context(), user, "3", "2"); return err },
			[]string{"ticket 3's blockers differ in BlockedBy", "ticket 2's blockers differ in Blocks"}},
	} {
		got := compare(t, func(s *memory.System) { require.NoError(t, tc.change(s)) }).Differences
		assert.Subset(t, got, tc.want, name)
	}
}

func TestCompareFindsATicketThatDidntArrive(t *testing.T) {
	t.Parallel()
	empty := memory.NewStore(&tickets.Config{}, time.Now).Open()
	r, err := ticketmove.Compare(t.Context(), filled(t, time.UTC), empty)
	require.NoError(t, err)
	assert.Equal(t, []string{"ticket 1 is only in the file", "ticket 2 is only in the file", "ticket 3 is only in the file"}, r.Differences)
}

func TestCheckAgentsWantsEachAgentsTicketFreeOrThisHosts(t *testing.T) {
	t.Parallel()
	live := []*state.Agent{{ID: "a", Ticket: "1"}, {ID: "b", Ticket: "2"}, {ID: "c", Ticket: "9"}}
	s := filled(t, time.UTC)
	r := &ticketmove.Report{}
	require.NoError(t, r.CheckAgents(t.Context(), live, s, "m1"))
	assert.Equal(t, 3, r.Agents)
	assert.Equal(t, []string{"agent c's ticket 9 isn't on the server"}, r.Differences)

	r = &ticketmove.Report{}
	require.NoError(t, r.CheckAgents(t.Context(), live[:2], s, "m2"))
	assert.Equal(t, []string{"agent a's ticket 1 is claimed by den"}, r.Differences)
	require.NoError(t, (&ticketmove.Report{}).CheckAgents(t.Context(), nil, s, "m2"), "no agents, nothing to ask")
}
