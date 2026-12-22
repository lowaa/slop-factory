package hosts_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	_ "github.com/lowaa/slop-factory/slop-bot/internal/harness/builtin"
	"github.com/lowaa/slop-factory/slop-bot/internal/hosts"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func TestOtherIsTheHostThatHoldsTheClaim(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		ticket tickets.Ticket
		want   string
	}{
		{name: "nobody"},
		{name: "this one", ticket: tickets.Ticket{ClaimedBy: "me", ClaimedHost: "den"}},
		{name: "another", ticket: tickets.Ticket{ClaimedBy: "m2", ClaimedHost: "attic"}, want: "attic"},
		{name: "another that gave no name", ticket: tickets.Ticket{ClaimedBy: "m2"}, want: "m2"},
	} {
		tc.ticket.ID = "7"
		assert.Equal(t, tc.want, hosts.Other(&tc.ticket, "me"), tc.name)
		err := hosts.Elsewhere(&tc.ticket, "me")
		if tc.want == "" {
			require.NoError(t, err, tc.name)
			continue
		}
		require.ErrorIs(t, err, hosts.ErrElsewhere, tc.name)
		assert.ErrorContains(t, err, "ticket 7 is on "+tc.want+": run this there", tc.name)
	}
}

func TestLacks(t *testing.T) {
	t.Parallel()
	const own = "host: {name: den, provides: [gpu]}\nrepos: [{name: app, path: /app}]\nharnesses: {claude-code: {}, codex: {}}\n"
	const shared = own + "ticketing: {system: slop-tickets, url: 'http://127.0.0.1:1', token_file: /t}\n"
	for _, tc := range []struct {
		name, cfg string
		ticket    tickets.Ticket
		want      string
	}{
		{name: "nothing", cfg: shared, ticket: tickets.Ticket{Needs: []string{"gpu", "host:den"}, Repos: []string{"app"}}},
		{name: "a label", cfg: own, ticket: tickets.Ticket{Needs: []string{"tpu"}}, want: "needs tpu; this host provides gpu, host:den"},
		{name: "repos", cfg: shared, ticket: tickets.Ticket{Repos: []string{"app", "lib", "web", "lib"}}, want: "this host doesn't have lib, web"},
		{name: "the harness", cfg: shared, ticket: tickets.Ticket{Agent: tickets.AgentSpec{Harness: "pi"}}, want: "this host doesn't run pi"},
		{name: "a harness that didn't load", cfg: shared, ticket: tickets.Ticket{Agent: tickets.AgentSpec{Harness: "codex"}}, want: "this host doesn't run codex"},
		{name: "all of it", cfg: shared, ticket: tickets.Ticket{Needs: []string{"tpu"}, Repos: []string{"lib"}, Agent: tickets.AgentSpec{Harness: "pi"}},
			want: "needs tpu; this host provides gpu, host:den; this host doesn't have lib; this host doesn't run pi"},
		// Alone, a repo or harness it lacks is a mistake to report, not
		// another host's work.
		{name: "alone", cfg: own, ticket: tickets.Ticket{Repos: []string{"lib"}, Agent: tickets.AgentSpec{Harness: "pi"}}},
	} {
		cfg, err := config.Parse([]byte(tc.cfg), "/c", "/h")
		require.NoError(t, err, tc.name)
		assert.Equal(t, tc.want, hosts.Lacks(&tc.ticket, cfg, func(name string) bool { return name != "codex" }), tc.name)
	}
}
