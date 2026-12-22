package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/ticketmove"
	"github.com/lowaa/slop-factory/slop-bot/internal/tickets/ticketservertest"
)

// usedTickets fills a host's own tickets with what a while's use leaves:
// tickets in every status, comments, blockers, one an agent filed, and an
// agent at work that has asked something. It returns the agent's ticket.
func (h *host) usedTickets() (id, agent string, s *fake.Session) {
	h.t.Helper()
	ok := func(args ...string) { h.t.Helper(); h.h.ok(h.t, args...) }
	id = h.create("Add export", "--body", "Support CSV.\nUTF-8: é 🙂").ID
	s, agent = h.works(id)
	h.agent(s, "ticket", "comment", id, "Decided: CSV only")
	h.agent(s, "ticket", "create", "--title", "Tidy the exporter")
	h.agent(s, "ask", "Header row?", "--option", "yes", "--option", "no")
	h.do(s, fake.CmdTurnEnd)
	h.await(api.EventState, toState("waiting_user"))
	var ids []string
	for i := range 12 {
		tk := h.h.ticket(h.t, "ticket", "create", "--title", fmt.Sprintf("Old work %d", i), "--status", "open")
		ok("ticket", "comment", tk.ID, "Looked at this.")
		ids = append(ids, tk.ID)
	}
	ok("ticket", "set", ids[0], "--status", "in_progress")
	ok("ticket", "set", ids[0], "--status", "done")
	ok("ticket", "cancel", ids[1])
	ok("ticket", "set", ids[2], "--urgent")
	ok("ticket", "set", ids[3], "--background", "--need", "gpu")
	ok("ticket", "set", ids[4], "--auto-merge", "--model", "other")
	for _, on := range []string{ids[0], ids[1], ids[5], id} {
		ok("ticket", "block", ids[6], "--on", on)
	}
	return id, agent, s
}

func (h *host) ticketsDB() string {
	return filepath.Join(h.h.home, ".local", "share", "slop-bot", "tickets.db")
}

// checkMove runs `ticketing check` and returns its report and exit code.
func (h *host) checkMove(args ...string) (*ticketmove.Report, int) {
	h.t.Helper()
	code := h.h.run(h.t, append([]string{"--config", h.h.config, "ticketing", "check", "--json"}, args...)...)
	var r ticketmove.Report
	require.NoError(h.t, json.Unmarshal(h.h.out.Bytes(), &r), "%s%s", h.h.out, h.h.err)
	return &r, code
}

func (h *host) same(args ...string) *ticketmove.Report {
	h.t.Helper()
	r, code := h.checkMove(args...)
	assert.Empty(h.t, r.Differences)
	assert.Zero(h.t, code, h.h.err)
	return r
}

// restored is a server not yet started, over a copy of h's tickets, and
// h's token for it.
func (h *host) restored() (srv *ticketservertest.Server, tokenFile string) {
	h.t.Helper()
	srv = ticketservertest.NewAt(h.t, filepath.Join(h.t.TempDir(), "tickets.db"))
	srv.Run("restore", h.ticketsDB())
	return srv, srv.TokenFile("ada", h.machine)
}

func TestTicketsMoveToAServerAndBackWithTheirAgents(t *testing.T) {
	t.Parallel()
	local := "user: ada\nhost: {name: den}\nconcurrency: {max_active: 10, max_live: 20}\n"
	h := newHarness(t)
	den := &host{name: "den", machine: machineID(t, h), e2e: newE2EFrom(t, h, local, newFastClock())}
	id, agent, _ := den.usedTickets()

	// A dry run, on a copy, while the daemon goes on.
	scratch, scratchToken := den.restored()
	scratch.Start()
	r := den.same("--url", scratch.URL(), "--token-file", scratchToken)
	assert.Equal(t, 14, r.Tickets)
	assert.GreaterOrEqual(t, r.Comments, 13)
	assert.Equal(t, 4, r.Blockers)
	assert.Equal(t, 1, r.Claims)
	assert.Equal(t, 1, r.Agents)
	scratch.Stop()

	// There.
	before := den.h.ok(t, "ticket", "show", id, "--json")
	den.stop()
	srv, token := den.restored()
	srv.Start()
	den.same("--url", srv.URL(), "--token-file", token)
	require.NoError(t, os.WriteFile(den.h.config, []byte(serverConfig("den", srv.URL(), token)), 0o600))
	den.start()
	assert.JSONEq(t, before, den.h.ok(t, "ticket", "show", id, "--json"))
	assert.Contains(t, den.h.ok(t, "status"), agent)
	den.h.ok(t, "tell", agent, "yes")
	s := den.resumed("yes")
	den.agent(s, "ticket", "comment", id, "On the server now")
	den.agent(s, "ask", "And a footer?")
	den.do(s, fake.CmdTurnEnd)
	den.await(api.EventState, toState("waiting_user"))
	assert.Equal(t, "15", den.h.ticket(t, "ticket", "create", "--title", "Filed on the server").ID)

	// The file that was left behind is told from the server's tickets.
	r, code := den.checkMove("--file", den.ticketsDB())
	assert.NotZero(t, code)
	assert.Contains(t, r.Differences, "ticket 15 is only on the server")
	assert.Contains(t, r.Differences, "ticket "+id+" differs in Comments")

	// And back.
	den.stop()
	aside := den.ticketsDB() + ".before-the-move"
	require.NoError(t, os.Rename(den.ticketsDB(), aside))
	srv.Run("backup", den.ticketsDB())
	den.same()
	srv.Stop()
	require.NoError(t, os.WriteFile(den.h.config, []byte(local), 0o600))
	den.start()
	assert.Equal(t, []string{"Decided: CSV only", "On the server now"}, den.comments(id))
	den.h.ok(t, "tell", agent, "no footer")
	s = den.resumed("no footer")
	den.agent(s, "done", "--summary", "Exported.")
	den.do(s, fake.CmdTurnEnd)
	den.await(api.EventFinished, func(ev *api.Event) bool { return ev.Agent == agent })
	assert.Equal(t, "done", den.h.ticket(t, "ticket", "show", id).Status)
	assert.Equal(t, "16", den.h.ticket(t, "ticket", "create", "--title", "Filed at home again").ID)
	assert.Equal(t, 1, den.spawned()[id], "the same agent throughout")
}

func TestCheckingAMoveSaysWhatItNeedsAndWhatItFound(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	check := func(args ...string) (string, int) {
		t.Helper()
		code := h.run(t, append([]string{"--config", h.config, "ticketing", "check"}, args...)...)
		return h.out.String() + h.err.String(), code
	}
	said, code := check()
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, said, "give --url and --token-file")
	at := []string{"--url", "http://127.0.0.1:1", "--token-file", filepath.Join(h.home, "none")}
	said, code = check(at...)
	assert.NotZero(t, code)
	assert.Contains(t, said, "has no id yet")

	den := &host{name: "den", machine: machineID(t, h), e2e: newE2EFrom(t, h, "user: ada\nhost: {name: den}\n", newFastClock())}
	h.ticket(t, "ticket", "create", "--title", "one")
	said, code = check(at...)
	assert.NotZero(t, code)
	assert.Contains(t, said, "none: no such file", "there is no token")
	_, code = check(append(at, "--file", filepath.Join(h.home, "no.db"))...)
	assert.NotZero(t, code)

	srv, token := den.restored()
	srv.Start()
	at = []string{"--url", srv.URL(), "--token-file", token}
	said, code = check(at...)
	assert.Zero(t, code, said)
	assert.Contains(t, said, "compared 1 tickets, 0 comments, 0 blockers, 0 claims and 0 agents on this host\neverything is the same\n")
	h.ticket(t, "ticket", "create", "--title", "two")
	said, code = check(at...)
	assert.NotZero(t, code)
	assert.Contains(t, said, "- ticket 2 is only in the file\n")

	h.deps.Token = "an-agents"
	_, code = check(at...)
	assert.Equal(t, exitNoPerm, code, "it reads the user's token")
}

// resumed waits for the agent to start again with what it was told, and
// begins its turn.
func (h *host) resumed(told string) *fake.Session {
	h.t.Helper()
	s, err := h.ctl.Next(h.ctx())
	require.NoError(h.t, err)
	got, err := s.Expect(h.ctx(), fake.RepUser)
	require.NoError(h.t, err)
	assert.Contains(h.t, got.Text, told)
	h.do(s, fake.CmdTurnStart)
	return s
}
