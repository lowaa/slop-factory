package cli

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	sbharness "github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
)

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

func (e *e2e) status() *api.Status {
	e.t.Helper()
	var st api.Status
	require.NoError(e.t, jsonDecode(e.h.ok(e.t, "status", "--json"), &st))
	return &st
}

// inTurn waits until s's agent, which has started a turn, counts as in one.
// The log says so first, and a drain goes by what the agent publishes just
// after. What the harness says next is logged only once that is done.
func (e *e2e) inTurn(s *fake.Session) {
	e.t.Helper()
	_, err := s.Do(e.ctx(), fake.Command{Cmd: fake.CmdText, Text: "on it"})
	require.NoError(e.t, err)
	e.await(api.HarnessEvent(string(sbharness.Text)), nil)
}

// The whole of a host's maintenance: drained while an agent works, switched
// off, brought back drained, and put back in service.
func TestAHostIsDrainedSwitchedOffAndPutBack(t *testing.T) {
	t.Parallel()
	e := newE2E(t)
	s, tk := e.started()
	e.await(api.EventState, toState("refining"))
	e.inTurn(s)

	out := e.h.ok(t, "drain")
	assert.Regexp(t, `^draining since \d\d:\d\d: 1 of 1 agents still in a turn \(slop-bot uncordon\)\n  agent \S+ \(ticket 1\): in a turn for \d+s`, out)
	out = e.h.ok(t, "status")
	assert.Contains(t, firstLine(out), "draining since ")
	assert.Contains(t, out, "refining (finishing its turn)")
	assert.Contains(t, e.h.ok(t, "health"), "host draining since ")
	assert.Contains(t, e.h.ok(t, "cordon"), "the drain stays in place")

	agent := e.status().Agents[0].ID
	e.h.ok(t, "tell", agent, "use CSV")
	wait := e.background("drain", "--wait")
	e.awaitOutput(wait.err, "agent "+agent+" (ticket "+tk.ID+"): in a turn")
	e.agent(s, "ask", "CSV or XLSX?")
	e.do(s, fake.CmdTurnEnd)
	e.awaitOutput(wait.out, "safe to switch off")
	assert.Equal(t, 0, <-wait.done)
	wait.done <- 0
	e.await(api.EventHostDrained, nil)

	e.stop()
	e.restart()
	st := e.status()
	require.NotNil(t, st.Host)
	assert.Equal(t, api.HostDrained, st.Host.State)
	assert.Empty(t, st.Host.Left)
	assert.Equal(t, api.DrainPaused, st.Agents[0].Drain)
	out = e.h.ok(t, "status")
	assert.Regexp(t, `^drained since \d\d:\d\d: safe to switch off \(slop-bot uncordon\)\nNeeds attention`, out)
	assert.Contains(t, out, "idle (paused)", "it has a message to act on")

	assert.Equal(t, "this host is back in service\n", e.h.ok(t, "uncordon"))
	assert.Equal(t, "this host is in service already\n", e.h.ok(t, "uncordon"))
	resumed, err := e.ctl.Next(e.ctx())
	require.NoError(t, err)
	assert.Equal(t, s.ID, resumed.ID)
	got, err := resumed.Expect(e.ctx(), fake.RepUser)
	require.NoError(t, err)
	assert.Contains(t, got.Text, "use CSV")
	assert.True(t, strings.HasPrefix(e.h.ok(t, "status"), "Needs attention"))
}

func TestADrainsTimeoutInterruptsTheTurn(t *testing.T) {
	t.Parallel()
	e := newE2E(t)
	s, _ := e.started()
	e.await(api.EventState, toState("refining"))
	assert.Equal(t, exitUsage, e.h.run(t, "drain", "--timeout", "0s"))
	out := e.h.ok(t, "drain", "--timeout", "1ms", "--wait")
	assert.Contains(t, out, "drained since ")
	_, err := s.Expect(e.ctx(), fake.RepInterrupt)
	require.NoError(t, err)
}

func TestAWaitForADrainEndsWhenTheDrainIsLifted(t *testing.T) {
	t.Parallel()
	e := newE2E(t)
	s, _ := e.started()
	e.await(api.EventState, toState("refining"))
	e.inTurn(s)
	wait := e.background("drain", "--wait")
	e.awaitOutput(wait.err, "in a turn")
	e.h.ok(t, "uncordon")
	e.awaitOutput(wait.err, "the drain was lifted")
	code := <-wait.done
	wait.done <- code
	assert.NotEqual(t, 0, code)
}

func TestACordonShowsFirstInStatus(t *testing.T) {
	t.Parallel()
	e := newE2E(t)
	assert.Regexp(t, `^cordoned since \d\d:\d\d: no new tickets start \(slop-bot uncordon\)\n$`, e.h.ok(t, "cordon"))
	assert.Contains(t, firstLine(e.h.ok(t, "status")), "cordoned since ")
	assert.Equal(t, api.HostCordoned, e.status().Host.State)
	e.h.ticket(t, "ticket", "create", "--title", "t", "--assign")
	e.h.ok(t, "uncordon")
	e.awaitExcept(api.EventHostUncordoned, nil, func(ev *api.Event) bool { return ev.Type == api.EventSpawned })
	e.await(api.EventSpawned, nil)
}

// A session that outlives the daemon goes on with its turn through a
// restart: the drain waits for it still, and pauses it when it ends.
func TestADrainUnderWayIsKeptThroughARestartOfAHostedAgent(t *testing.T) {
	t.Parallel()
	e := newHostedE2E(t)
	s, agent := e.working("Add export")
	e.h.ok(t, "drain")
	e.restart(agent, func() {})
	e.inTurn(s)
	st := e.status()
	require.NotNil(t, st.Host)
	assert.Equal(t, api.HostDraining, st.Host.State)
	require.Len(t, st.Host.Left, 1)
	assert.Equal(t, api.DoingTurn, st.Host.Left[0].Doing)

	e.agent(s, "ask", "CSV or XLSX?")
	e.do(s, fake.CmdTurnEnd)
	e.await(api.EventHostDrained, nil)
	assert.Empty(t, e.sessions(), "its session is stopped")
}
