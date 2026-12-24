package cli

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"

	"github.com/lowaa/slop-factory/harness/fake"
	"github.com/lowaa/slop-factory/harness/testwait"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/state/statetest"
	"github.com/lowaa/slop-factory/slop-bot/internal/tickets/ticketservertest"
)

// fastClock runs its timers, and its time, faster than the wall's: a host's
// retries are seconds apart, and these tests go through several. Its tickers
// keep the wall's time: one listens for the heartbeats of a server whose
// clock is the wall's.
type fastClock struct{ from time.Time }

const speedUp = 20

func newFastClock() fastClock { return fastClock{from: time.Now()} }

func (c fastClock) Now() time.Time { return c.from.Add(time.Since(c.from) * speedUp) }

func (c fastClock) After(d time.Duration) <-chan time.Time { return clock.Real{}.After(d / speedUp) }

func (c fastClock) NewTicker(d time.Duration) clock.Ticker {
	return clock.Real{}.NewTicker(d)
}

// newFastE2E is newE2EFrom on a fastClock. An agent's start keeps the
// default start timeout in the wall's time: sped up, it would be seconds,
// which a busy machine running every suite at once can take to start one,
// and the start would be given up on.
func newFastE2E(t *testing.T, h *harness, cfg string) *e2e {
	t.Helper()
	h.startTimeout = agents.DefaultStartTimeout * speedUp
	return newE2EFrom(t, h, cfg, newFastClock())
}

// host is one machine's slop-bot, with a home, state and fakes of its own.
type host struct {
	*e2e
	name, machine string
}

// newHost starts a slop-bot called name on srv's tickets.
func newHost(t *testing.T, srv *ticketservertest.Server, name string, provides ...string) *host {
	t.Helper()
	h := newHarness(t)
	machine := machineID(t, h)
	cfg := serverConfig(name, srv.URL(), srv.TokenFile("ada", machine), provides...)
	return &host{e2e: newFastE2E(t, h, cfg), name: name, machine: machine}
}

func serverConfig(name, url, tokenFile string, provides ...string) string {
	return fmt.Sprintf("user: ada\nhost: {name: %s, provides: [%s]}\nconcurrency: {max_active: 10, max_live: 20}\n"+
		"ticketing: {system: slop-tickets, url: %q, token_file: %q}\n", name, strings.Join(provides, ", "), url, tokenFile)
}

// machineID makes h's machine id, as its daemon's first start would.
func machineID(t *testing.T, h *harness) string {
	t.Helper()
	path := filepath.Join(h.home, ".local", "state", "slop-bot", "state.db")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	statetest.SeedState(t, path)
	st, err := state.Open(t.Context(), &state.Options{Path: path, Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{}})
	require.NoError(t, err)
	id, err := st.Settings.MachineID(t.Context())
	require.NoError(t, err)
	require.NoError(t, st.Close())
	return string(id)
}

func (h *host) create(title string, args ...string) api.Ticket {
	h.t.Helper()
	return h.h.ticket(h.t, append([]string{"ticket", "create", "--title", title, "--assign"}, args...)...)
}

// works waits for h's agent for ticket id to start, and returns it in its
// first turn.
func (h *host) works(id string) (*fake.Session, string) {
	h.t.Helper()
	s, err := h.ctl.Next(h.ctx())
	require.NoError(h.t, err)
	_, err = s.Expect(h.ctx(), fake.RepUser)
	require.NoError(h.t, err)
	ev := h.await(api.EventSpawned, func(ev *api.Event) bool { return ev.Ticket == id })
	h.do(s, fake.CmdTurnStart)
	return s, ev.Agent
}

// fails runs a command h refuses, and returns what it said.
func (h *host) fails(args ...string) string {
	h.t.Helper()
	require.NotEqual(h.t, 0, h.h.run(h.t, args...), "slop-bot %v: %s", args, h.h.out)
	return h.h.err.String()
}

// spawned counts the agents h has started for each ticket.
func (h *host) spawned() map[string]int {
	h.t.Helper()
	s := h.events(h.ctx(), 0, false)
	defer func() { _ = s.Close() }()
	n := map[string]int{}
	for {
		ev, err := s.Next()
		if err != nil {
			return n
		}
		if ev.Type == api.EventSpawned {
			n[ev.Ticket]++
		}
	}
}

// startedHere waits for h to have started an agent for ticket, however
// long ago, and leaves h's place in its events where it was.
func (h *host) startedHere(ticket string) {
	h.t.Helper()
	s := h.events(h.ctx(), 0, true)
	defer func() { _ = s.Close() }()
	for {
		ev, err := s.Next()
		require.NoError(h.t, err, "waiting for ticket %s's agent on %s", ticket, h.name)
		if ev.Type == api.EventSpawned && ev.Ticket == ticket {
			return
		}
	}
}

// worker is which of hosts holds ticket's claim, by the others' word for
// it, once its start has settled; nil if none does.
func worker(t *testing.T, ticket string, hosts ...*host) *host {
	t.Helper()
	for _, h := range hosts {
		on := h.h.ticket(t, "ticket", "show", ticket).WorkedOn
		for _, w := range hosts {
			if w.name == on {
				w.startedHere(ticket)
				return w
			}
		}
	}
	return nil
}

// fence starts a ticket only h may work, and waits for its agent: the pass
// that started it has been over every ticket filed before, and claimed
// those it took. Their agents may still be starting (worker waits for one).
func (h *host) fence() {
	h.t.Helper()
	tk := h.create("fence "+h.name, "--need", "host:"+h.name)
	h.await(api.EventSpawned, func(ev *api.Event) bool { return ev.Ticket == tk.ID })
}

func (h *host) restart() {
	h.t.Helper()
	h.stop()
	h.start()
}

// start starts h's daemon again. As in newE2EFrom, the fakes end first.
func (h *host) start() {
	h.t.Helper()
	h.stop = startDaemon(h.t, h.h)
	h.t.Cleanup(func() { _ = h.ctl.Close() })
}

func TestTwoHostsWorkEachTicketOnce(t *testing.T) {
	t.Parallel()
	srv := ticketservertest.New(t)
	den, attic := newHost(t, srv, "den"), newHost(t, srv, "attic")
	var ids []string
	for i := range 4 {
		ids = append(ids, den.create(fmt.Sprintf("from den %d", i)).ID, attic.create(fmt.Sprintf("from attic %d", i)).ID)
	}
	startedOnEither(t, ids, den, attic)

	onDen, onAttic := den.spawned(), attic.spawned()
	for _, id := range ids {
		assert.Equal(t, 1, onDen[id]+onAttic[id], "ticket %s: %d on den, %d on attic", id, onDen[id], onAttic[id])
		here, there := den, attic
		if onAttic[id] == 1 {
			here, there = attic, den
		}
		assert.Empty(t, here.h.ticket(t, "ticket", "show", id).WorkedOn)
		assert.Equal(t, here.name, there.h.ticket(t, "ticket", "show", id).WorkedOn)
	}
}

func TestATicketNeedingAGPURunsOnlyOnTheHostWithOne(t *testing.T) {
	t.Parallel()
	srv := ticketservertest.New(t)
	den, attic := newHost(t, srv, "den", "gpu"), newHost(t, srv, "attic")
	gpu := attic.create("Render the scan", "--need", "gpu")
	_, agent := den.works(gpu.ID)
	attic.fence()
	assert.Zero(t, attic.spawned()[gpu.ID])

	assert.Contains(t, attic.h.ok(t, "ticket", "show", gpu.ID), "- **worked on:** den, where its agent is")
	assert.Contains(t, attic.h.ok(t, "ticket", "list"), "on:den")
	assert.NotContains(t, attic.h.ok(t, "status"), agent)
	for _, args := range [][]string{
		{"tell", gpu.ID, "hurry"}, {"ticket", "move", gpu.ID, "--harness", "pi"}, {"transcript", gpu.ID},
		{"watch", gpu.ID}, {"ticket", "set", gpu.ID, "--model", "other"},
	} {
		assert.Contains(t, attic.fails(args...), "is on den: run this there", "%v", args)
	}
	// What isn't its agent's is anyone's to do.
	attic.h.ok(t, "ticket", "comment", gpu.ID, "The scan is in the usual place.")
	assert.Contains(t, den.h.ok(t, "ticket", "show", gpu.ID), "The scan is in the usual place.")
}

func TestAnOutageLeavesAgentsWorkingAndLosesNothing(t *testing.T) {
	t.Parallel()
	srv := ticketservertest.New(t)
	den := newHost(t, srv, "den")
	tk := den.create("Add export")
	s, agent := den.works(tk.ID)

	srv.Kill()
	refused := den.refusedAsAgent(s, "ticket", "comment", tk.ID, "Decided: CSV")
	assert.Contains(t, refused.Stderr, "can't be reached")
	assert.Contains(t, den.refusedAsAgent(s, "done", "--summary", "Too soon.").Stderr, "can't be reached")
	status := den.h.ok(t, "status")
	assert.Contains(t, status, "tickets unreachable since ")
	assert.Contains(t, status, agent)
	den.awaitFeedLost()
	den.h.ok(t, "health")
	assert.Contains(t, den.h.err.String(), "the tickets can't be read since ")
	assert.Contains(t, den.fails("ticket", "create", "--title", "lost?", "--assign"), "can't be reached")
	den.h.ok(t, "tell", agent, "use CSV")
	told, err := s.Expect(den.ctx(), fake.RepUser)
	require.NoError(t, err)
	assert.Contains(t, told.Text, "use CSV", "it carries on")

	srv.Start()
	next := den.create("After the outage")
	den.works(next.ID)
	den.agent(s, "done", "--summary", "Exported as CSV.")
	srv.Kill()
	den.do(s, fake.CmdTurnEnd) // it finishes with no server to say so to
	srv.Start()
	den.await(api.EventFinished, func(ev *api.Event) bool { return ev.Agent == agent })
	assert.Equal(t, "done", den.h.ticket(t, "ticket", "show", tk.ID).Status)
	said := strings.Join(den.comments(tk.ID), "\n")
	assert.Equal(t, 1, strings.Count(said, "Exported as CSV."), said)
	assert.NotContains(t, said, "Decided: CSV", "it was told that this wasn't saved")
	assert.NotContains(t, said, "Too soon.")
	den.awaitFeedBack()
	assert.NotContains(t, den.h.ok(t, "status"), "tickets unreachable")
	assert.NotContains(t, den.h.ok(t, "ticket", "list"), "lost?")
}

// awaitFeedLost waits for h's daemon to find that its ticket feed is gone,
// which a call the server doesn't answer can come before.
func (h *host) awaitFeedLost() {
	h.t.Helper()
	testwait.Until(h.t, "the ticket feed to be lost", func() bool { return h.feedProblem() != nil })
}

// awaitFeedBack waits for h's ticket feed to be open again. The server
// answers calls before that: the feed looks for it on a backoff of its own,
// and status says the tickets are away until the feed has found it.
func (h *host) awaitFeedBack() {
	h.t.Helper()
	testwait.Until(h.t, "the ticket feed to be back", func() bool { return h.feedProblem() == nil })
}

// feedProblem is health's, the feed's own: status has one for a failed read
// too.
func (h *host) feedProblem() *api.FeedProblem {
	h.t.Helper()
	var got api.Health
	require.NoError(h.t, jsonDecode(h.h.ok(h.t, "health", "--json"), &got))
	return got.TicketFeed
}

func (h *host) comments(ticket string) []string {
	h.t.Helper()
	var said []string
	for _, c := range h.h.ticket(h.t, "ticket", "show", ticket).Comments {
		said = append(said, c.Body)
	}
	return said
}

// A daemon that starts with no server keeps its agents, and goes on by
// itself once there is one.
func TestADaemonStartedInAnOutageKeepsItsAgents(t *testing.T) {
	t.Parallel()
	srv := ticketservertest.New(t)
	den := newHost(t, srv, "den")
	tk := den.create("Add export")
	s, agent := den.works(tk.ID)
	den.agent(s, "ask", "CSV or XLSX?")
	den.do(s, fake.CmdTurnEnd)
	den.await(api.EventState, toState("waiting_user"))
	srv.Kill()
	den.restart()
	status := den.h.ok(t, "status")
	assert.Contains(t, status, "tickets unreachable since ")
	assert.Contains(t, status, agent)

	srv.Start()
	den.h.ok(t, "tell", agent, "CSV")
	s, err := den.ctl.Next(den.ctx())
	require.NoError(t, err)
	told, err := s.Expect(den.ctx(), fake.RepUser)
	require.NoError(t, err)
	assert.Contains(t, told.Text, "CSV")
	den.do(s, fake.CmdTurnStart)
	den.agent(s, "done", "--summary", "Exported.")
	den.do(s, fake.CmdTurnEnd)
	den.await(api.EventFinished, func(ev *api.Event) bool { return ev.Agent == agent })
	assert.Equal(t, 1, den.spawned()[tk.ID], "the same agent throughout")
}

func (h *host) refusedAsAgent(s *fake.Session, args ...string) *fake.Report {
	h.t.Helper()
	argv := append([]string{"/usr/bin/env", fakeReexec + "=", cliReexec + "=1", h.self}, args...)
	r, err := s.Do(h.ctx(), fake.Command{Cmd: fake.CmdRun, Argv: argv})
	require.NoError(h.t, err)
	require.NotEqual(h.t, 0, r.Code, "slop-bot %v: %s", args, r.Stdout)
	return r
}

// A ticket filed while this host couldn't hear of it starts once it can.
func TestTicketsFiledElsewhereInAnOutageStartAfterIt(t *testing.T) {
	t.Parallel()
	srv := ticketservertest.New(t)
	den, attic := newHost(t, srv, "den"), newHost(t, srv, "attic")
	den.stop()
	tk := attic.create("For den", "--need", "host:den")
	srv.Stop()
	den.start()
	assert.Contains(t, den.h.ok(t, "status"), "tickets unreachable since ")
	srv.Start()
	den.works(tk.ID)
}

func TestADeadHostKeepsItsTicketUntilItIsReleased(t *testing.T) {
	t.Parallel()
	srv := ticketservertest.New(t)
	den, attic := newHost(t, srv, "den"), newHost(t, srv, "attic")
	tk := den.create("Add export", "--need", "gpu")
	require.NoError(t, os.WriteFile(den.h.config, []byte(strings.Replace(den.config(), "provides: []", "provides: [gpu]", 1)), 0o600))
	den.h.ok(t, "config", "reload")
	s, agent := den.works(tk.ID)
	den.h.ok(t, "ticket", "set", tk.ID, "--need", "")
	den.agent(s, "ask", "CSV or XLSX?")
	den.do(s, fake.CmdTurnEnd)
	den.await(api.EventState, toState("waiting_user"))
	den.stop()

	attic.fence()
	assert.Zero(t, attic.spawned()[tk.ID], "it is den's still")
	assert.Equal(t, "den", attic.h.ticket(t, "ticket", "show", tk.ID).WorkedOn)

	srv.Run("claim", "release", "--machine", den.machine, tk.ID)
	attic.h.ok(t, "ticket", "set", tk.ID, "--status", "open")
	attic.works(tk.ID)

	// den comes back: the ticket isn't its any more.
	den.start()
	den.await(api.EventUserTold, toldContaining("ticket "+tk.ID+" is worked on attic now, so its agent "+agent+" here was stopped"))
	assert.Equal(t, "attic", den.h.ticket(t, "ticket", "show", tk.ID).WorkedOn)
	assert.Empty(t, attic.h.ticket(t, "ticket", "show", tk.ID).WorkedOn)
}

// A dead host's claim let go is all the feed says, and every host hears it
// at once: one of them takes the ticket, and the rest leave it be.
func TestADeadHostsTicketLetGoIsTakenByOneOfTheHostsThatHearOfIt(t *testing.T) {
	t.Parallel()
	srv := ticketservertest.New(t)
	den := newHost(t, srv, "den")
	tk := den.create("Add export")
	s, _ := den.works(tk.ID)
	den.agent(s, "ask", "CSV or XLSX?")
	den.do(s, fake.CmdTurnEnd)
	den.await(api.EventState, toState("waiting_user"))
	den.stop()

	attic, loft := newHost(t, srv, "attic"), newHost(t, srv, "loft")
	attic.fence()
	loft.fence()
	require.Zero(t, attic.spawned()[tk.ID]+loft.spawned()[tk.ID], "it is den's still")
	srv.Run("claim", "release", "--machine", den.machine, tk.ID)
	var took *host
	testwait.Until(t, "a host to take the ticket", func() bool {
		took = worker(t, tk.ID, attic, loft)
		return took != nil
	})
	attic.fence()
	loft.fence()
	assert.Equal(t, 1, attic.spawned()[tk.ID]+loft.spawned()[tk.ID], "taken by %s, once", took.name)
	for _, h := range []*host{attic, loft} {
		if h != took {
			assert.Equal(t, took.name, h.h.ticket(t, "ticket", "show", tk.ID).WorkedOn, "%s left it be", h.name)
		}
	}
}

func (h *host) config() string {
	h.t.Helper()
	b, err := os.ReadFile(h.h.config)
	require.NoError(h.t, err)
	return string(b)
}

func TestADiscussionResolvedOnAnotherHostReachesTheAgent(t *testing.T) {
	t.Parallel()
	srv := ticketservertest.New(t)
	den, attic := newHost(t, srv, "den", "gpu"), newHost(t, srv, "attic")
	tk := attic.create("Drop the old table", "--need", "gpu")
	s, _ := den.works(tk.ID)
	den.agent(s, "discuss", "Drop it now, or after the release?")
	den.do(s, fake.CmdTurnEnd)

	assert.Contains(t, attic.h.ok(t, "discussions"), "Drop it now, or after the release?")
	attic.h.ok(t, "discussions", "resolve", tk.ID, "After the release.")
	told, err := s.Expect(den.ctx(), fake.RepUser)
	require.NoError(t, err)
	assert.Contains(t, told.Text, "After the release.")
}

// An agent's environment has its own daemon's token, and nothing of the
// server's.
func TestAnAgentNeverSeesTheServersToken(t *testing.T) {
	t.Parallel()
	srv := ticketservertest.New(t)
	den := newHost(t, srv, "den")
	s, _ := den.works(den.create("t").ID)
	r, err := s.Do(den.ctx(), fake.Command{Cmd: fake.CmdRun, Argv: []string{"/usr/bin/env"}})
	require.NoError(t, err)
	_, rest, _ := strings.Cut(den.config(), `token_file: "`)
	path, _, _ := strings.Cut(rest, `"`)
	token, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NotEmpty(t, token)
	assert.NotContains(t, r.Stdout, strings.TrimSpace(string(token)))
	assert.NotContains(t, r.Stdout, path)
	assert.NotContains(t, r.Stdout, srv.Addr)
}

// startedOnEither waits until each ticket of ids has had an agent started
// on one of hosts. A start claims its ticket on a goroutine of its own, so
// nothing else a host says orders after the claim: only its agent's spawn.
func startedOnEither(t *testing.T, ids []string, hosts ...*host) {
	t.Helper()
	ctx := testwait.Context(t, "each ticket's agent to start on some host")
	spawned := make(chan string)
	for _, h := range hosts {
		s := h.events(ctx, 0, true)
		t.Cleanup(func() { _ = s.Close() })
		go func() {
			for {
				ev, err := s.Next()
				if err != nil {
					return
				}
				if ev.Type != api.EventSpawned {
					continue
				}
				select {
				case spawned <- ev.Ticket:
				case <-ctx.Done():
					return
				}
			}
		}()
	}
	left := map[string]bool{}
	for _, id := range ids {
		left[id] = true
	}
	for len(left) > 0 {
		select {
		case id := <-spawned:
			delete(left, id)
		case <-ctx.Done():
			require.FailNow(t, "tickets no host started", "%v: %v", left, ctx.Err())
		}
	}
}
