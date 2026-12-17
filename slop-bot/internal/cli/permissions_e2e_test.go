package cli

import (
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
)

// asking has a working agent's harness ask permission for command, and
// returns its session, the agent and the ask's id as `asks` shows it.
func (e *e2e) asking(command string) (*fake.Session, string, string) {
	e.t.Helper()
	s, agent := e.working("t")
	_, err := s.Do(e.ctx(), fake.Command{Cmd: fake.CmdPermission, Request: "req-1", Tool: "Bash", Text: `{"command":` + strconv.Quote(command) + `}`})
	require.NoError(e.t, err)
	e.await("agent.state", toState("waiting_user"))
	asks := e.h.ok(e.t, "asks")
	_, rest, ok := strings.Cut(asks, "asks permission (ask ")
	require.True(e.t, ok, asks)
	id, _, _ := strings.Cut(rest, ",")
	return s, agent, id
}

func TestAPermissionAskIsShownAndDenied(t *testing.T) {
	t.Parallel()
	e := newE2E(t)
	s, agent, id := e.asking("rm -rf build")

	asks := e.h.ok(t, "asks")
	assert.Contains(t, asks, agent+" asks permission (ask "+id)
	assert.Contains(t, asks, "Tool: Bash")
	assert.Contains(t, asks, "rm -rf build")
	assert.Contains(t, asks, "slop-bot deny "+id)
	assert.Contains(t, e.h.ok(t, "inbox"), "slop-bot allow "+id, "the inbox shows it too")

	r := e.agentRun(s, "allow", id)
	assert.Equal(t, exitNoPerm, r.Code, "an agent can't approve itself")

	assert.Contains(t, e.h.ok(t, "deny", id, "use make clean"), "denied: ask "+id)
	got, err := s.Expect(e.ctx(), fake.RepPermission)
	require.NoError(t, err)
	assert.Equal(t, "req-1", got.ID)
	assert.False(t, got.Allow)
	assert.Equal(t, "use make clean", got.Text)

	assert.Equal(t, exitFailed, e.h.run(t, "allow", id), "answered already")
	assert.Contains(t, e.h.err.String(), "closed")
	assert.Equal(t, exitNoInput, e.h.run(t, "allow", "999999"))
	assert.Equal(t, exitDataErr, e.h.run(t, "allow", "nope"))
}

func TestAPermissionAskIsAllowed(t *testing.T) {
	t.Parallel()
	e := newE2E(t)
	s, _, id := e.asking("touch x")
	assert.Contains(t, e.h.ok(t, "allow", id), "allowed: ask "+id)
	got, err := s.Expect(e.ctx(), fake.RepPermission)
	require.NoError(t, err)
	assert.True(t, got.Allow)
	e.await("agent.state", toState("refining"))
	assert.NotContains(t, e.h.ok(t, "asks"), "asks permission")
}

// An agent waiting on a permission ask is recorded waiting_user, but is
// mid-turn: a restart would cut its turn short, so upgrade waits for it.
func TestUpgradeBuildWaitsForAnAgentAskingPermission(t *testing.T) {
	t.Parallel()
	e := newE2E(t)
	u := newUpgradeFixture(t, e.h)
	u.installed(t)
	_, agent, _ := e.asking("touch x")

	assert.Equal(t, exitFailed, u.upgrade(t))
	assert.Contains(t, e.h.err.String(), "a restart would interrupt agent "+agent+" (ticket ")
	assert.Contains(t, e.h.err.String(), "waiting_user")
	u.assertUntouched(t)
}
