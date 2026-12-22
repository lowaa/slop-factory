package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/daemon"
	sbharness "github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake/faketest"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/registry"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/rpchost/rpchosttest"
	"github.com/lowaa/slop-factory/slop-bot/internal/testwait"
	"github.com/lowaa/slop-factory/slop-bot/internal/tickets/ticketservertest"
)

// The test binary is also the fake harness and, run from it as an agent's
// tool call would, the slop-bot CLI: the whole path from an agent's shell
// to the daemon is real.
const (
	fakeReexec = faketest.ReexecEnv
	cliReexec  = "SLOP_BOT_CLI_REEXEC"
)

func TestMain(m *testing.M) {
	// The daemon starts rpc-host with only the wrapper's own environment,
	// so dispatch it by its actual command line.
	if os.Getenv(cliReexec) == "1" || (len(os.Args) == 3 && os.Args[1] == "rpc-host") {
		deps, err := FromOS()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(Execute(context.Background(), deps, os.Args[1:]))
	}
	faketest.ExecIfFake()
	rpchosttest.ExecIfWrapper()
	code := m.Run()
	ticketservertest.Remove()
	os.Exit(code)
}

// e2eEnv is what an agent's process gets: the fake, and the test's home and
// runtime dir, so its slop-bot calls reach this daemon. The harness types
// below embed the concrete fake rather than wrap it: the daemon looks for
// optional interfaces (transcripts, adoption) on what it is given.
func (h *harness) e2eEnv(env map[string]string) {
	faketest.FakeEnv(env)
	env["HOME"] = h.home
	env["XDG_RUNTIME_DIR"] = h.runtime
}

type e2eHarness struct {
	*fake.Harness
	h *harness
}

func (e *e2eHarness) Start(ctx context.Context, ws *sbharness.Workspace, resume *sbharness.ConversationRef) (sbharness.Conversation, error) {
	e.h.e2eEnv(ws.Env)
	return e.Harness.Start(ctx, ws, resume)
}

type e2e struct {
	t    *testing.T
	h    *harness
	ctl  *fake.Controller
	self string
	seq  int64
	// stop stops the daemon, waiting for it to exit.
	stop func()
	// transcripts is where the fakes keep theirs.
	transcripts string
	// timeout bounds each step, for a real harness; 0 is testwait's limit.
	timeout time.Duration
	// terms are the attach terminals the test opened, which a failed step
	// shows: the TUI it scripts runs in one of them.
	terms []*terminal
}

func newE2E(t *testing.T) *e2e {
	t.Helper()
	return newE2EWithConfig(t, "")
}

// newE2EWithConfig is newE2E with the config file replaced, when given.
func newE2EWithConfig(t *testing.T, cfg string) *e2e {
	t.Helper()
	return newE2EOn(t, cfg, nil)
}

// newE2EOn is newE2EWithConfig with the daemon on clk, when given.
func newE2EOn(t *testing.T, cfg string, clk clock.Clock) *e2e {
	t.Helper()
	return newE2EFrom(t, newHarness(t), cfg, clk)
}

// newE2EFrom is newE2EOn with h's other deps as the test set them.
func newE2EFrom(t *testing.T, h *harness, cfg string, clk clock.Clock) *e2e {
	t.Helper()
	h.clock = clk
	if cfg != "" {
		require.NoError(t, os.WriteFile(h.config, []byte(cfg), 0o600))
	}
	ctl, err := fake.NewController()
	require.NoError(t, err)
	self, err := os.Executable()
	require.NoError(t, err)
	transcripts := filepath.Join(h.home, "fake-transcripts")
	require.NoError(t, os.MkdirAll(transcripts, 0o700))
	names := h.fakes
	if names == nil {
		names = []string{"claude-code"}
	}
	for _, name := range names {
		h.builders[name] = &registry.Driver{Build: func(d *registry.Deps) sbharness.AIHarness {
			return &e2eHarness{
				Harness: &fake.Harness{
					Binary: self, Control: ctl.Socket(), TranscriptDir: transcripts, Host: d.RPC,
					Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{},
				},
				h: h,
			}
		}}
	}
	stop := startDaemon(t, h)
	// Closing the controller first makes the fakes exit, so the daemon's
	// drain doesn't wait on turns the test left open.
	t.Cleanup(func() { _ = ctl.Close() })
	return &e2e{t: t, h: h, ctl: ctl, self: self, stop: stop, transcripts: transcripts}
}

func (e *e2e) ctx() context.Context {
	if e.timeout == 0 {
		return testwait.Step(e.t, "the end-to-end step")
	}
	ctx, cancel := context.WithTimeout(context.Background(), e.timeout)
	e.t.Cleanup(cancel)
	return ctx
}

// agent runs slop-bot as the agent would: from the fake, as a tool call,
// with the agent's own environment (its token).
func (e *e2e) agent(s *fake.Session, args ...string) *fake.Report {
	e.t.Helper()
	argv := append([]string{"/usr/bin/env", fakeReexec + "=", cliReexec + "=1", e.self}, args...)
	r, err := s.Do(e.ctx(), fake.Command{Cmd: fake.CmdRun, Argv: argv})
	require.NoError(e.t, err, e.terminals())
	require.Equal(e.t, 0, r.Code, "slop-bot %v: %s%s", args, r.Stdout, r.Stderr)
	return r
}

func (e *e2e) do(s *fake.Session, cmd string) {
	e.t.Helper()
	_, err := s.Do(e.ctx(), fake.Command{Cmd: cmd})
	require.NoError(e.t, err, e.terminals())
}

// terminals is the state of each attach terminal, for a failure message.
func (e *e2e) terminals() string {
	states := make([]string, len(e.terms))
	for i, term := range e.terms {
		states[i] = term.state()
	}
	return strings.Join(states, "\n\n")
}

// client talks to e's daemon as the user.
func (e *e2e) client() *control.Client {
	return control.NewClient(e.h.runtime+"/slop-bot/slop-bot.sock", "", control.WithErrors(daemon.ErrorCodes()))
}

// events streams the daemon's event log after seq, following it with follow.
func (e *e2e) events(ctx context.Context, seq int64, follow bool) *control.StreamReader[api.Event] {
	e.t.Helper()
	q := url.Values{"after": {strconv.FormatInt(seq, 10)}}
	if follow {
		q.Set("follow", "")
	}
	s, err := control.OpenStream(ctx, e.client(), api.EventsRoute, nil, control.Query(q))
	require.NoError(e.t, err)
	return s
}

// await reads the daemon's event log until an event of typ arrives.
func (e *e2e) await(typ api.EventType, match func(*api.Event) bool) *api.Event {
	e.t.Helper()
	return e.awaitExcept(typ, match, nil)
}

// awaitExcept is await that fails at once on an event matching unexpected,
// rather than waiting out the step's deadline for one that can't come.
func (e *e2e) awaitExcept(typ api.EventType, match, unexpected func(*api.Event) bool) *api.Event {
	e.t.Helper()
	s := e.events(e.ctx(), e.seq, true)
	defer func() { _ = s.Close() }()
	for {
		ev, err := s.Next()
		if err != nil {
			require.FailNow(e.t, "event stream ended", "waiting for %s: %v", typ, err)
		}
		e.seq = ev.Seq
		if ev.Type == typ && (match == nil || match(ev)) {
			return ev
		}
		if unexpected != nil && unexpected(ev) {
			require.FailNow(e.t, "unexpected event", "waiting for %s, got %s %s %s", typ, ev.Type, ev.Agent, ev.Payload)
		}
	}
}

// awaitAll reads the daemon's event log until an event of each type in want
// (matching its func, when given) has arrived, in any order, failing at
// once on one matching unexpected. It returns the events, by type.
func (e *e2e) awaitAll(want map[api.EventType]func(*api.Event) bool, unexpected func(*api.Event) bool) map[api.EventType]*api.Event {
	e.t.Helper()
	s := e.events(e.ctx(), e.seq, true)
	defer func() { _ = s.Close() }()
	got := map[api.EventType]*api.Event{}
	for len(got) < len(want) {
		ev, err := s.Next()
		if err != nil {
			require.FailNow(e.t, "event stream ended", "waiting for %v: %v", want, err)
		}
		e.seq = ev.Seq
		if match, ok := want[ev.Type]; ok && got[ev.Type] == nil && (match == nil || match(ev)) {
			got[ev.Type] = ev
			continue
		}
		if unexpected != nil && unexpected(ev) {
			require.FailNow(e.t, "unexpected event", "got %s %s %s", ev.Type, ev.Agent, ev.Payload)
		}
	}
	return got
}

func toState(s string) func(*api.Event) bool {
	return func(e *api.Event) bool {
		p, ok := decodePayload[api.StatePayload](e)
		return ok && p.To == s
	}
}

// decodePayload reads an event's payload as the type api/events.go documents
// for its event type, so a test matches on a field, not on the encoding.
func decodePayload[T any](e *api.Event) (T, bool) {
	var p T
	return p, json.Unmarshal(e.Payload, &p) == nil
}

// toldContaining matches a user.told event whose body contains text.
func toldContaining(text string) func(*api.Event) bool {
	return func(e *api.Event) bool {
		p, ok := decodePayload[api.UserToldPayload](e)
		return ok && strings.Contains(p.Body, text)
	}
}

func TestAnAgentWorksATicketThroughTheCLI(t *testing.T) {
	t.Parallel()
	e := newE2E(t)
	tk := e.h.ticket(t, "ticket", "create", "--title", "Add export", "--assign")
	s, err := e.ctl.Next(e.ctx())
	require.NoError(t, err)
	kick, err := s.Expect(e.ctx(), fake.RepUser)
	require.NoError(t, err)
	assert.Contains(t, kick.Text, "Add export")

	// Refining: the agent sets its note and asks the user.
	e.do(s, fake.CmdTurnStart)
	e.agent(s, "status", "set", "reading the code")
	asked := e.agent(s, "ask", "CSV or XLSX?", "--option", "CSV", "--option", "XLSX", "--recommend", "CSV")
	assert.Contains(t, asked.Stdout, "asked")
	e.do(s, fake.CmdTurnEnd)
	ev := e.await("agent.state", toState("waiting_user"))
	agent := ev.Agent

	assert.Contains(t, e.h.ok(t, "asks"), "CSV or XLSX?")
	status := e.h.ok(t, "status")
	assert.Contains(t, status, "waiting_user")
	assert.Contains(t, status, "reading the code")

	// The user answers with tell.
	e.h.ok(t, "tell", agent, "CSV")
	answer, err := s.Expect(e.ctx(), fake.RepUser)
	require.NoError(t, err)
	assert.Contains(t, answer.Text, "CSV")
	assert.NotContains(t, e.h.ok(t, "asks"), "CSV or XLSX?", "answered")

	// Working, then done: the agent's tool calls carry its token.
	e.do(s, fake.CmdTurnStart)
	e.agent(s, "ticket", "comment", tk.ID, "Decided: CSV only")
	e.agent(s, "done", "--summary", "Exported as CSV.")
	e.do(s, fake.CmdTurnEnd)
	e.await("agent.finished", nil)
	shown := e.h.ticket(t, "ticket", "show", tk.ID)
	assert.Equal(t, "done", shown.Status)
	var comments []string
	for _, c := range shown.Comments {
		comments = append(comments, c.Author.Kind+": "+c.Body)
	}
	assert.Contains(t, comments, "agent: Decided: CSV only")
	assert.Contains(t, strings.Join(comments, "\n"), "Exported as CSV.")
}

func TestAnAgentCantActAsTheUser(t *testing.T) {
	t.Parallel()
	e := newE2E(t)
	tk := e.h.ticket(t, "ticket", "create", "--title", "t", "--assign")
	s, err := e.ctl.Next(e.ctx())
	require.NoError(t, err)
	_, err = s.Expect(e.ctx(), fake.RepUser)
	require.NoError(t, err)
	e.do(s, fake.CmdTurnStart)
	argv := []string{"/usr/bin/env", fakeReexec + "=", cliReexec + "=1", e.self, "ticket", "set", tk.ID, "--auto-merge"}
	r, err := s.Do(e.ctx(), fake.Command{Cmd: fake.CmdRun, Argv: argv})
	require.NoError(t, err)
	assert.Equal(t, exitNoPerm, r.Code)
	assert.Contains(t, r.Stderr, "only the user may set AutoMerge")

	for _, userOnly := range [][]string{{"autonomy", "on"}, {"concurrency", "set", "max_active=9"}, {"concurrency", "reset"}} {
		argv = append([]string{"/usr/bin/env", fakeReexec + "=", cliReexec + "=1", e.self}, userOnly...)
		r, err = s.Do(e.ctx(), fake.Command{Cmd: fake.CmdRun, Argv: argv})
		require.NoError(t, err)
		assert.Equal(t, exitNoPerm, r.Code, "%v", userOnly)
	}
}

func TestTheBriefingListsTheAgentCommands(t *testing.T) {
	t.Parallel()
	ref := AgentReference((&app{deps: &Deps{Stdout: os.Stdout, Stderr: os.Stderr}}).root()).All
	for _, want := range []string{"slop-bot ask <question>", "slop-bot tell <agent|ticket|user> <text>", "slop-bot done --summary <text>",
		"slop-bot ticket create --title <title>", "slop-bot status set <note>", "slop-bot ready-to-merge", "slop-bot discuss <decision>", "slop-bot inbox"} {
		assert.Contains(t, ref, "`"+want+"`")
	}
	for _, userOnly := range []string{"slop-bot daemon", "slop-bot autonomy", "slop-bot concurrency", "slop-bot harness", "slop-bot config", "slop-bot asks", "slop-bot discussions", "slop-bot service"} {
		assert.NotContains(t, ref, "`"+userOnly, "agents don't run %s", userOnly)
	}
}

// fileAsAgent has the agent working s file a ticket, returning the result.
func (e *e2e) fileAsAgent(s *fake.Session, title string) *fake.Report {
	e.t.Helper()
	argv := []string{"/usr/bin/env", fakeReexec + "=", cliReexec + "=1", e.self, "ticket", "create", "--title", title, "--json"}
	r, err := s.Do(e.ctx(), fake.Command{Cmd: fake.CmdRun, Argv: argv})
	require.NoError(e.t, err)
	return r
}

func TestAutonomyDecidesWhetherAgentFiledTicketsAreWorked(t *testing.T) {
	t.Parallel()
	e := newE2E(t)
	e.h.ticket(t, "ticket", "create", "--title", "parent", "--assign")
	s, err := e.ctl.Next(e.ctx())
	require.NoError(t, err)
	_, err = s.Expect(e.ctx(), fake.RepUser)
	require.NoError(t, err)
	e.do(s, fake.CmdTurnStart)

	// Off (the default): the follow-up waits, unassigned, for the user.
	r := e.fileAsAgent(s, "follow-up while off")
	require.Equal(t, 0, r.Code, r.Stderr)
	var off api.Ticket
	require.NoError(t, json.Unmarshal([]byte(r.Stdout), &off))
	assert.Empty(t, off.Assignee)
	assert.Equal(t, "agent", off.CreatedBy.Kind)

	// On: it's assigned, so an agent picks it up.
	e.h.ok(t, "autonomy", "on")
	r = e.fileAsAgent(s, "follow-up while on")
	require.Equal(t, 0, r.Code, r.Stderr)
	var on api.Ticket
	require.NoError(t, json.Unmarshal([]byte(r.Stdout), &on))
	assert.Equal(t, "ada", on.Assignee)
	e.await("agent.spawned", func(ev *api.Event) bool { return ev.Ticket == on.ID })
}

func TestTheAutonomyBudgetScalesWithTheSlots(t *testing.T) {
	t.Parallel()
	e := newE2EWithConfig(t, "user: ada\nconcurrency: {max_active: 1, max_live: 4, urgent: {max_active: 1}}\nautonomy: {tickets_per_agent: 1}\n")
	e.h.ticket(t, "ticket", "create", "--title", "parent", "--assign")
	s, err := e.ctl.Next(e.ctx())
	require.NoError(t, err)
	_, err = s.Expect(e.ctx(), fake.RepUser)
	require.NoError(t, err)
	e.do(s, fake.CmdTurnStart)
	// 1 per slot × (1 + 1) slots = 2 outstanding agent-filed tickets.
	for _, title := range []string{"one", "two"} {
		r := e.fileAsAgent(s, title)
		require.Equal(t, 0, r.Code, r.Stderr)
	}
	r := e.fileAsAgent(s, "three")
	assert.Equal(t, 1, r.Code)
	assert.Contains(t, r.Stderr, "budget")
	e.await("user.told", toldContaining("budget"))
	// The user's own tickets never count.
	e.h.ticket(t, "ticket", "create", "--title", "mine")
}
