package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
)

func jsonDecode(s string, v any) error { return json.Unmarshal([]byte(s), v) }

// agentRun is e.agent without the exit-code requirement, for calls that
// should fail.
func (e *e2e) agentRun(s *fake.Session, args ...string) *fake.Report {
	e.t.Helper()
	argv := append([]string{"/usr/bin/env", fakeReexec + "=", cliReexec + "=1", e.self}, args...)
	r, err := s.Do(e.ctx(), fake.Command{Cmd: fake.CmdRun, Argv: argv})
	require.NoError(e.t, err)
	return r
}

// started files an assigned ticket and returns its agent's session, mid-turn.
func (e *e2e) started(args ...string) (*fake.Session, api.Ticket) {
	e.t.Helper()
	tk := e.h.ticket(e.t, append([]string{"ticket", "create", "--title", "t", "--assign"}, args...)...)
	s, err := e.ctl.Next(e.ctx())
	require.NoError(e.t, err)
	_, err = s.Expect(e.ctx(), fake.RepUser)
	require.NoError(e.t, err)
	e.do(s, fake.CmdTurnStart)
	return s, tk
}

// signalWriter closes seen once what was written contains want, so a test
// can wait for a long-running command's output without polling.
type signalWriter struct {
	mu   sync.Mutex
	buf  bytes.Buffer
	want string
	seen chan struct{}
	once sync.Once
}

func newSignalWriter(want string) *signalWriter {
	return &signalWriter{want: want, seen: make(chan struct{})}
}

func (w *signalWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n, err := w.buf.Write(p)
	if strings.Contains(w.buf.String(), w.want) {
		w.once.Do(func() { close(w.seen) })
	}
	return n, err
}

func (w *signalWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

// runUntilSeen runs args until its output contains want, then cancels it
// and returns its exit code and output.
func (e *e2e) runUntilSeen(want string, args ...string) (int, string) {
	e.t.Helper()
	out := newSignalWriter(want)
	deps := *e.h.deps
	deps.Stdout, deps.Stderr = out, &bytes.Buffer{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan int, 1)
	go func() { done <- Execute(ctx, &deps, args) }()
	select {
	case <-out.seen:
		cancel()
		return <-done, out.String()
	case code := <-done:
		require.FailNow(e.t, "exited before printing", "%q: code %d: %s", want, code, out.String())
	case <-e.ctx().Done():
		require.FailNow(e.t, "timed out waiting for output", "%q", want)
	}
	return 0, ""
}

func TestDiscussionsThroughTheCLI(t *testing.T) {
	t.Parallel()
	e := newE2E(t)
	assert.Contains(t, e.h.ok(t, "discussions"), "nothing waiting for review")
	s, tk := e.started()

	e.agent(s, "discuss", "Drop the column?", "--option", "drop", "--option", "keep", "--recommend", "keep")
	e.do(s, fake.CmdTurnEnd)
	e.await("agent.state", toState("discussion"))

	listed := e.h.ok(t, "discussions")
	assert.Contains(t, listed, "# "+tk.ID+": t")
	assert.Contains(t, listed, "Drop the column?")
	assert.Contains(t, listed, "Recommendation: keep")
	assert.Contains(t, listed, "slop-bot discussions resolve "+tk.ID)

	got, err := control.Call(context.Background(), e.client(), api.DiscussionsRoute, nil)
	require.NoError(t, err)
	require.Len(t, *got, 1)
	assert.Equal(t, tk.ID, (*got)[0].ID)
	assert.Contains(t, (*got)[0].Decision, "Drop the column?")
	assert.Contains(t, (*got)[0].Decision, "Recommendation: keep")

	assert.Contains(t, e.h.ok(t, "discussions", "resolve", tk.ID, "keep it"), "resolved "+tk.ID)
	answer, err := s.Expect(e.ctx(), fake.RepUser)
	require.NoError(t, err)
	assert.Contains(t, answer.Text, "Your discussion is resolved: keep it")
	assert.Contains(t, e.h.ok(t, "discussions"), "nothing waiting for review")

	assert.Equal(t, 1, e.h.run(t, "discussions", "resolve", tk.ID, "again"), "it isn't in discussion any more")
	assert.Contains(t, e.h.err.String(), "isn't in discussion")
	assert.Equal(t, exitNoInput, e.h.run(t, "discussions", "resolve", "9999", "x"))

	r := e.agentRun(s, "discussions", "resolve", tk.ID, "x")
	assert.Equal(t, exitNoPerm, r.Code, "an agent can't resolve")
}

func TestReadyToMergeReachesTheUsersInbox(t *testing.T) {
	t.Parallel()
	e := newE2E(t)
	s, _ := e.started()

	e.agent(s, "ready-to-merge", "--pr", "https://example.test/pr/7")
	e.await("user.told", toldContaining("ready to merge"))

	inbox := e.h.ok(t, "inbox")
	assert.Contains(t, inbox, "is ready to merge (https://example.test/pr/7)")
	assert.Contains(t, e.h.ok(t, "inbox"), "no new messages", "reading marks the messages read")

	var msgs []api.Message
	require.NoError(t, jsonDecode(e.h.ok(t, "inbox", "--log", "--json"), &msgs))
	require.NotEmpty(t, msgs)
	agentID := msgs[len(msgs)-1].From
	assert.Contains(t, msgs[len(msgs)-1].Body, "ready to merge")

	assert.Contains(t, e.h.ok(t, "inbox", "--log", "--target", agentID), "ready to merge")
	assert.NotContains(t, e.h.ok(t, "inbox", "--log", "--target", "t0-nobody"), "ready to merge")

	r := e.agentRun(s, "inbox", "--log")
	assert.Equal(t, exitNoPerm, r.Code)
	assert.Contains(t, r.Stderr, "only the user")
	assert.Contains(t, e.agent(s, "inbox").Stdout, "no new messages")
}

func TestReadyToMergeIsRefusedForAnAutoMergeTicket(t *testing.T) {
	t.Parallel()
	e := newE2E(t)
	s, _ := e.started("--auto-merge")
	r := e.agentRun(s, "ready-to-merge")
	assert.Equal(t, 1, r.Code)
	assert.Contains(t, r.Stderr, "AutoMerge")
}

func TestTellAllAndTellingTheUser(t *testing.T) {
	t.Parallel()
	e := newE2E(t)
	s, _ := e.started()

	assert.Contains(t, e.h.ok(t, "tell", "--all", "main is red"), "told 1")
	got, err := s.Expect(e.ctx(), fake.RepUser)
	require.NoError(t, err)
	assert.Contains(t, got.Text, "main is red")

	e.agent(s, "tell", "user", "FYI: halfway")
	assert.Contains(t, e.h.ok(t, "inbox"), "FYI: halfway")

	assert.Equal(t, exitNoInput, e.h.run(t, "tell", "nobody", "hi"))
	assert.Contains(t, e.h.err.String(), "no such agent")
	r := e.agentRun(s, "tell", "user", "stop", "--interrupt")
	assert.Equal(t, exitNoPerm, r.Code, "only the user interrupts")
}

func TestAsksShowOptionsAndTheRecommendation(t *testing.T) {
	t.Parallel()
	e := newE2E(t)
	s, _ := e.started()
	e.agent(s, "ask", "CSV or XLSX?", "--option", "CSV", "--option", "XLSX", "--option", "both, CSV first", "--recommend", "CSV")
	e.do(s, fake.CmdTurnEnd)
	e.await("agent.state", toState("waiting_user"))
	asks := e.h.ok(t, "asks")
	assert.Contains(t, asks, "asks (")
	assert.Contains(t, asks, "1. CSV")
	assert.Contains(t, asks, "2. XLSX")
	assert.Contains(t, asks, "3. both, CSV first", "an option's comma isn't a separator")
	assert.Contains(t, asks, "recommends: CSV")
	assert.Contains(t, asks, "answer: slop-bot tell ")
}

func TestAutonomyStatusAndBadArguments(t *testing.T) {
	t.Parallel()
	e := newE2E(t)
	assert.Contains(t, e.h.ok(t, "autonomy"), "autonomy off")
	assert.Contains(t, e.h.ok(t, "autonomy", "on"), "autonomy on")
	assert.Contains(t, e.h.ok(t, "autonomy", "status"), "autonomy on")
	assert.Contains(t, e.h.ok(t, "autonomy", "off"), "autonomy off")
	assert.Equal(t, exitUsage, e.h.run(t, "autonomy", "maybe"))
	assert.Contains(t, e.h.err.String(), `"maybe" isn't on, off or status`)
}

// The user changes the limits while the daemon runs; each change is in
// status --settings and the event log.
func TestConcurrencyIsShownSetAndReset(t *testing.T) {
	t.Parallel()
	e := newE2E(t)
	assert.Regexp(t, `concurrency\.max_active +4 +default`, e.h.ok(t, "concurrency", "show"))
	set := e.h.ok(t, "concurrency", "set", "max_active=2", "max_live=5")
	assert.Regexp(t, `concurrency\.max_active +2 +override`, set)
	assert.Regexp(t, `concurrency\.max_live +5 +override`, set)
	urgent := e.h.ok(t, "concurrency", "set", "--urgent", "max_active=3", "max_live=8")
	assert.Regexp(t, `concurrency\.urgent\.max_active +3 +override`, urgent)
	assert.Regexp(t, `concurrency\.max_live +8 +override`, urgent, "--urgent is max_active's alone")
	assert.Regexp(t, `concurrency\.max_active +2 +override`, urgent)
	assert.Regexp(t, `concurrency\.max_active +2 +override`, e.h.ok(t, "status", "--settings"))
	assert.Contains(t, e.h.ok(t, "status"), "pool 0/2")

	assert.Equal(t, exitDataErr, e.h.run(t, "concurrency", "set", "max_live=1"))
	assert.Contains(t, e.h.err.String(), "concurrency.max_live: 1 is below max_active + urgent.max_active (5)")
	for _, bad := range [][]string{{"set", "max_active"}, {"set", "max_active=x"}, {"set", "max_idle=2"}, {"reset", "max_idle"}} {
		assert.Equal(t, exitUsage, e.h.run(t, append([]string{"concurrency"}, bad...)...), "%v", bad)
	}

	assert.Regexp(t, `concurrency\.urgent\.max_active +1 +default`, e.h.ok(t, "concurrency", "reset", "--urgent"))
	reset := e.h.ok(t, "concurrency", "reset", "max_live")
	assert.Regexp(t, `concurrency\.max_live +6 +derived`, reset)
	assert.Regexp(t, `concurrency\.max_active +2 +override`, reset, "the other override stays")
	assert.Regexp(t, `concurrency\.max_active +4 +default`, e.h.ok(t, "concurrency", "reset"))

	events := e.h.ok(t, "events")
	assert.Contains(t, events, `"type":"concurrency.changed"`)
	assert.Contains(t, events, `"payload":{"by":"user","key":"concurrency.max_active","old":4,"new":2,"source":"override"}`)
}

func TestStatusListsAgentsAndTheirNotes(t *testing.T) {
	t.Parallel()
	e := newE2E(t)
	s, tk := e.started()
	e.agent(s, "status", "set", "reading")

	var st api.Status
	require.NoError(t, jsonDecode(e.h.ok(t, "status", "--json"), &st))
	require.Len(t, st.Agents, 1)
	assert.Equal(t, tk.ID, st.Agents[0].Ticket)
	assert.Equal(t, "reading", st.Agents[0].Note)
	assert.Contains(t, e.h.ok(t, "status"), "autonomy off, agent-filed 0/")
}

// status shows what the API has about each agent, and when it last did
// anything and with which tool, so a silent agent reads as silent.
func TestStatusShowsEachAgentsTicketAndLastActivity(t *testing.T) {
	t.Parallel()
	e := newE2E(t)
	s, tk := e.started()
	e.do(s, fake.CmdTurnStart)
	_, err := s.Do(e.ctx(), fake.Command{Cmd: fake.CmdToolStart, Tool: "Bash"})
	require.NoError(t, err)
	e.await("harness.tool_started", nil)

	var st api.Status
	require.NoError(t, jsonDecode(e.h.ok(t, "status", "-o", "json"), &st))
	require.Len(t, st.Agents, 1)
	a := st.Agents[0]
	assert.Equal(t, "Bash", a.LastTool)
	require.NotNil(t, a.LastEventAt)
	assert.NotEmpty(t, st.Settings, "the daemon's settings")

	out := e.h.ok(t, "status")
	for _, want := range []string{"TICKET", "AGENT", "TITLE", "STATUS", "LAST", "MODEL", "POOL", "BLOCKERS",
		a.ID, tk.Title, a.TicketStatus, "Bash", "pool 1/"} {
		assert.Contains(t, out, want)
	}
	assert.NotContains(t, out, "settings:")
	withSettings := e.h.ok(t, "status", "--settings")
	assert.Contains(t, withSettings, "settings:")
	assert.Regexp(t, `concurrency\.max_live +\d+ +derived +3 × max_active`, withSettings)
}

// Every command that prints data prints JSON under -o json (or --json),
// for a script to read.
func TestEveryDataCommandPrintsJSONOnRequest(t *testing.T) {
	t.Parallel()
	e := newE2E(t)
	tk := e.h.ticket(t, "ticket", "create", "--title", "t")
	for _, args := range [][]string{
		{"status"}, {"asks"}, {"discussions"}, {"autonomy"}, {"concurrency", "show"}, {"ticket", "list"}, {"ticket", "show", tk.ID},
		{"worktrees"}, {"health"}, {"version"}, {"paths"}, {"inbox"}, {"events"}, {"inbox", "--log"},
	} {
		for _, flag := range [][]string{{"-o", "json"}, {"--json"}} {
			out := strings.TrimSpace(e.h.ok(t, append(append([]string{}, args...), flag...)...))
			if args[0] == "events" && out == "" {
				continue // a stream with nothing in it yet
			}
			assert.True(t, json.Valid([]byte(out)) || jsonLines(out), "%v %v: %q", args, flag, out)
		}
	}
	assert.Equal(t, exitUsage, e.h.run(t, "status", "-o", "yaml"))
}

// jsonLines reports whether every line of s is a JSON value: a stream's
// output.
func jsonLines(s string) bool {
	for _, l := range strings.Split(s, "\n") {
		if !json.Valid([]byte(l)) {
			return false
		}
	}
	return true
}

// An agent parked to free a process past max_live shows as parked, beside
// what it waits on.
func TestStatusShowsAParkedAgent(t *testing.T) {
	t.Parallel()
	e := newE2EWithConfig(t, "concurrency: {max_active: 1, max_live: 2}\n")
	for range 2 {
		s, _ := e.started()
		e.agent(s, "ask", "CSV or XLSX?")
		e.do(s, fake.CmdTurnEnd)
	}
	e.started() // its start parks the agent that has waited longest

	var st api.Status
	require.NoError(t, jsonDecode(e.h.ok(t, "status", "--json"), &st))
	var parked []api.AgentStatus
	for _, a := range st.Agents {
		if a.ParkedAt != nil {
			parked = append(parked, a)
		}
	}
	require.Len(t, parked, 1)
	assert.Equal(t, "waiting_user", parked[0].State, "it still waits on the user")
	assert.Contains(t, e.h.ok(t, "status"), "waiting_user (parked)")
}

func TestEventsPrintsTheLogAndFollowsIt(t *testing.T) {
	t.Parallel()
	e := newE2E(t)
	e.started()

	events := e.h.ok(t, "events")
	assert.Contains(t, events, `"type":"agent.spawned"`)
	assert.NotContains(t, e.h.ok(t, "events", "--after", "1000000"), "agent.spawned")

	// Following from the start replays the log, so the output to wait for
	// already exists.
	code, out := e.runUntilSeen(`"type":"agent.spawned"`, "events", "--follow", "--after", "0")
	assert.Equal(t, 0, code, "cancelling a follow is not an error")
	assert.Contains(t, out, "agent.spawned")
}

func TestInboxFollowPrintsWhatIsWaitingThenStopsWhenCancelled(t *testing.T) {
	t.Parallel()
	e := newE2E(t)
	s, _ := e.started()
	e.agent(s, "tell", "user", "waiting for you")
	code, out := e.runUntilSeen("waiting for you", "inbox", "--follow")
	assert.Equal(t, 0, code)
	assert.Contains(t, out, "waiting for you")
}

// A daemon whose stop runs out of time kills the agent it was waiting on,
// rather than exiting with its harness left running, and says so with its
// exit code; the next daemon resumes the agent, told its turn may have been
// cut short. The bound is so short the deadline has passed before the
// drain reaches the agents.
func TestADaemonStopPastItsDeadlineKillsTheAgentItWaitsOn(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.stopTimeout, h.wantExit = time.Nanosecond, exitTempFail
	e := newE2EFrom(t, h, "", nil)
	s, _ := e.started()
	e.stop()
	_, err := s.Await(e.ctx(), "never sent")
	require.ErrorContains(t, err, "session ended", "the agent stuck mid-turn was killed")

	h.stopTimeout, h.wantExit = 0, 0
	e.restart()
	resumed, err := e.ctl.Next(e.ctx())
	require.NoError(t, err)
	assert.Equal(t, s.ID, resumed.ID)
	msg, err := resumed.Expect(e.ctx(), fake.RepUser)
	require.NoError(t, err)
	assert.Contains(t, msg.Text, "slop-bot restarted")
}

// A ticket taken off the user stops its agent mid-turn, and `status` and
// `ticket show` say so and why; assigned back, it carries on and says
// nothing of it.
func TestStatusAndTicketShowSayAnUnassignedTicketsAgentIsStopped(t *testing.T) {
	t.Parallel()
	e := newE2E(t)
	s, tk := e.started()
	for _, who := range []string{"", "grace"} {
		e.h.ok(t, "ticket", "assign", tk.ID, who)
		if who == "" {
			// Given on to grace, it stays stopped: no new event.
			e.await(api.EventUnassigned, nil)
		}
		label := "(stopped: unassigned)"
		if who != "" {
			label = "(stopped: assigned to " + who + ")"
		}
		assert.Contains(t, e.h.ok(t, "status"), label)
		shown := e.h.ok(t, "ticket", "show", tk.ID)
		assert.Contains(t, shown, "- **agent stopped:** ")
		assert.Contains(t, shown, "`slop-bot ticket assign "+tk.ID+"` carries on")
	}
	e.h.ok(t, "ticket", "assign", tk.ID)
	e.await(api.EventReassigned, nil)
	assert.NotContains(t, e.h.ok(t, "status"), "stopped")
	assert.NotContains(t, e.h.ok(t, "ticket", "show", tk.ID), "agent stopped")
	resumed, err := e.ctl.Next(e.ctx())
	require.NoError(t, err)
	assert.Equal(t, s.ID, resumed.ID, "in its own conversation")
	told, err := resumed.Expect(e.ctx(), fake.RepUser)
	require.NoError(t, err)
	assert.Contains(t, told.Text, "cut short", "it carries on")
}
