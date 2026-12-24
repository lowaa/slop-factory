package cli

import (
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
)

// inBothModes runs test on a daemon with the team workflow off and on: what a
// cancellation asks is the same.
func inBothModes(t *testing.T, test func(t *testing.T, e *e2e)) {
	t.Helper()
	for name, cfg := range map[string]string{
		"workflow=off": "user: ada\nharnesses: {claude-code: {}}\nworkflow: {enabled: false}\n",
		"workflow=on":  teamWorkflowCfg,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			test(t, newE2EWithConfig(t, cfg))
		})
	}
}

// file files an unassigned ticket, waiting on others.
func (e *e2e) file(title string, on ...string) string {
	e.t.Helper()
	args := []string{"ticket", "create", "--title", title}
	for _, id := range on {
		args = append(args, "--blocked-on", id)
	}
	return e.h.ticket(e.t, args...).ID
}

func (e *e2e) blockers(id string) []string {
	e.t.Helper()
	out := []string{}
	for _, b := range e.h.ticket(e.t, "ticket", "show", id).BlockedBy {
		out = append(out, b.ID)
	}
	return out
}

func (e *e2e) statusOf(id string) string {
	e.t.Helper()
	return e.h.ticket(e.t, "ticket", "show", id).Status
}

// spawned counts the agents started for a ticket so far.
func (e *e2e) spawned(id string) int {
	e.t.Helper()
	s := e.events(e.ctx(), 0, false)
	defer func() { _ = s.Close() }()
	n := 0
	for {
		ev, err := s.Next()
		if errors.Is(err, io.EOF) {
			return n
		}
		require.NoError(e.t, err)
		if ev.Type == "agent.spawned" && ev.Ticket == id {
			n++
		}
	}
}

func TestCancellingAPrerequisiteNeedsAChoice(t *testing.T) {
	t.Parallel()
	inBothModes(t, func(t *testing.T, e *e2e) {
		before := e.file("the prerequisite")
		waiting := e.file("the dependent", before)

		require.Equal(t, exitFailed, e.h.run(t, "ticket", "cancel", before))
		assert.Empty(t, e.h.out.String())
		for _, want := range []string{waiting + " \"the dependent\"", "waits on " + before, "--keep-blocked", "--unblock-dependents", "--replace-with <id>", "Nothing was changed"} {
			assert.Contains(t, e.h.err.String(), want)
		}

		// A script reads the same from stdout, by either command.
		for _, args := range [][]string{{"cancel", before}, {"set", before, "--status", "cancelled", "--title", "renamed"}} {
			require.Equal(t, exitFailed, e.h.run(t, append(append([]string{"ticket"}, args...), "-o", "json")...))
			var refused control.ErrorBody
			require.NoError(t, json.Unmarshal(e.h.out.Bytes(), &refused), e.h.out.String())
			assert.Equal(t, "needs_dependents_decision", refused.Code)
			require.NotNil(t, refused.Dependents)
			assert.Equal(t, before, refused.Dependents.Ticket)
			require.Len(t, refused.Dependents.Dependents, 1)
			assert.Equal(t, waiting, refused.Dependents.Dependents[0].Ticket.ID)
			assert.Equal(t, before, refused.Dependents.Dependents[0].WaitsOn)
			assert.Equal(t, []string{"keep_blocked", "unblock", "replace"}, refused.Dependents.Choices)
		}
		kept := e.h.ticket(t, "ticket", "show", before)
		assert.NotEqual(t, "cancelled", kept.Status)
		assert.Equal(t, "the prerequisite", kept.Title)
		assert.Equal(t, []string{before}, e.blockers(waiting))
	})
}

func TestAnInvalidChoiceAboutDependentsChangesNothing(t *testing.T) {
	t.Parallel()
	inBothModes(t, func(t *testing.T, e *e2e) {
		before := e.file("the prerequisite")
		waiting := e.file("the dependent", before)
		for _, tc := range []struct {
			code int
			args []string
		}{
			{exitUsage, []string{"cancel", before, "--keep-blocked", "--unblock-dependents"}},
			{exitUsage, []string{"cancel", before, "--keep-blocked", "--replace-with", waiting}},
			{exitDataErr, []string{"cancel", before, "--replace-with", ""}},
			{exitDataErr, []string{"cancel", before, "--replace-with", before}},
			{exitNoInput, []string{"cancel", before, "--replace-with", "999"}},
			{exitFailed, []string{"cancel", before, "--replace-with", waiting}},
			{exitDataErr, []string{"set", before, "--title", "renamed", "--keep-blocked"}},
		} {
			assert.Equal(t, tc.code, e.h.run(t, append([]string{"ticket"}, tc.args...)...), "%v: %s", tc.args, e.h.err.String())
		}
		kept := e.h.ticket(t, "ticket", "show", before)
		assert.NotEqual(t, "cancelled", kept.Status)
		assert.Equal(t, "the prerequisite", kept.Title)
		assert.Equal(t, []string{before}, e.blockers(waiting))
	})
}

func TestCancellingWithNothingWaitingAsksNothing(t *testing.T) {
	t.Parallel()
	inBothModes(t, func(t *testing.T, e *e2e) {
		free := e.file("free")
		assert.Equal(t, free+" cancelled\n", e.h.ok(t, "ticket", "cancel", free))
		other := e.file("other")
		assert.Equal(t, "cancelled", e.h.ticket(t, "ticket", "cancel", other).Status)
	})
}

// A ticket held by a cancelled one starts once, when its last blocker goes.
func TestADependentLeftWaitingStartsOnceWhenItIsUnblocked(t *testing.T) {
	t.Parallel()
	inBothModes(t, func(t *testing.T, e *e2e) {
		first, second := e.file("first"), e.file("second")
		waiting := e.h.ticket(t, "ticket", "create", "--title", "held work", "--status", "open", "--assign", "--blocked-on", first, "--blocked-on", second).ID

		e.h.ok(t, "ticket", "cancel", first, "--keep-blocked")
		assert.ElementsMatch(t, []string{first, second}, e.blockers(waiting))

		// Decided later, for the ticket cancelled already.
		e.h.ok(t, "ticket", "cancel", first, "--unblock-dependents")
		assert.Equal(t, []string{second}, e.blockers(waiting))
		assert.Zero(t, e.spawned(waiting), "another blocker remains")

		e.h.ok(t, "ticket", "cancel", second, "--unblock-dependents")
		assert.Empty(t, e.blockers(waiting))
		e.next(waiting)
		e.h.ok(t, "ticket", "cancel", second, "--unblock-dependents")
		assert.Equal(t, 1, e.spawned(waiting))
	})
}

// heldUp is the items of `status` that ask for the user, by the cancelled
// ticket they are about.
func (e *e2e) heldUp() map[string][]string {
	e.t.Helper()
	var st api.Status
	require.NoError(e.t, json.Unmarshal([]byte(e.h.ok(e.t, "status", "-o", "json")), &st))
	out := map[string][]string{}
	for _, it := range st.Attention.Items {
		if it.Kind == "cancelled_blocker" {
			out[it.Ticket] = it.Dependents
		}
	}
	return out
}

func TestACancelledPrerequisiteNeedsAttentionUntilSettled(t *testing.T) {
	t.Parallel()
	inBothModes(t, func(t *testing.T, e *e2e) {
		first, second := e.file("first prerequisite"), e.file("second prerequisite")
		one, two := e.file("one", first, second), e.file("two", first)
		assert.Empty(t, e.heldUp())

		e.h.ok(t, "ticket", "cancel", first, "--keep-blocked")
		e.h.ok(t, "ticket", "cancel", second, "--keep-blocked")
		want := map[string][]string{first: {one, two}, second: {one}}
		assert.Equal(t, want, e.heldUp())
		text := e.h.ok(t, "status")
		assert.Contains(t, text, "ticket "+first+" holds up "+one+", "+two+": first prerequisite")
		assert.Contains(t, text, "--unblock-dependents")

		// It is read from the tickets, so a restart loses none of it.
		e.stop()
		startDaemon(t, e.h)
		assert.Equal(t, want, e.heldUp())

		e.h.ok(t, "ticket", "cancel", two)
		assert.Equal(t, map[string][]string{first: {one}, second: {one}}, e.heldUp(), "a ticket that ended waits for nothing")
		e.h.ok(t, "ticket", "unblock", one, "--on", first)
		assert.Equal(t, map[string][]string{second: {one}}, e.heldUp())
		e.h.ok(t, "ticket", "cancel", second, "--unblock-dependents")
		assert.Empty(t, e.heldUp())
	})
}

func TestADependentMovedToAReplacementWaitsForIt(t *testing.T) {
	t.Parallel()
	inBothModes(t, func(t *testing.T, e *e2e) {
		before, instead := e.file("superseded"), e.file("its replacement")
		waiting := e.h.ticket(t, "ticket", "create", "--title", "held work", "--status", "open", "--assign", "--blocked-on", before).ID

		e.h.ok(t, "ticket", "set", before, "--status", "cancelled", "--replace-with", instead)
		assert.Equal(t, "cancelled", e.statusOf(before))
		assert.Equal(t, []string{instead}, e.blockers(waiting))
		assert.Zero(t, e.spawned(waiting))

		e.h.ok(t, "ticket", "unblock", waiting, "--on", instead)
		e.next(waiting)
		assert.Equal(t, 1, e.spawned(waiting))
	})
}

// An agent gets the refusal and makes the choice as the user does, for a
// ticket it may cancel.
func TestAnAgentChoosesForWhatWaitsOnItsTicket(t *testing.T) {
	t.Parallel()
	inBothModes(t, func(t *testing.T, e *e2e) {
		e.h.ticket(t, "ticket", "create", "--title", "the agent's ticket", "--assign")
		s := e.next("the agent's ticket")
		e.do(s, fake.CmdTurnStart)
		before := e.agentTicket(s, "ticket", "create", "--title", "the prerequisite").ID
		waiting := e.agentTicket(s, "ticket", "create", "--title", "the dependent", "--blocked-on", before).ID
		users := e.file("the user's, waiting too", before)

		refused := e.tryAgent(s, "ticket", "cancel", before)
		assert.Equal(t, exitFailed, refused.Code)
		assert.Contains(t, refused.Stderr, waiting+" \"the dependent\"")
		assert.Contains(t, refused.Stderr, "--keep-blocked")
		assert.NotContains(t, refused.Stderr, "--unblock-dependents", "not offered: the user added one of the blockers")

		// The user's own blocker isn't the agent's to lift, so none is.
		assert.Equal(t, exitNoPerm, e.tryAgent(s, "ticket", "cancel", before, "--unblock-dependents").Code)
		assert.NotEqual(t, "cancelled", e.statusOf(before))
		assert.Equal(t, []string{before}, e.blockers(waiting))

		e.h.ok(t, "ticket", "unblock", users, "--on", before)
		assert.Equal(t, 0, e.tryAgent(s, "ticket", "cancel", before, "--unblock-dependents").Code)
		assert.Equal(t, "cancelled", e.statusOf(before))
		assert.Empty(t, e.blockers(waiting))
	})
}

func (e *e2e) tryAgent(s *fake.Session, args ...string) *fake.Report {
	e.t.Helper()
	argv := append([]string{"/usr/bin/env", fakeReexec + "=", cliReexec + "=1", e.self}, args...)
	r, err := s.Do(e.ctx(), fake.Command{Cmd: fake.CmdRun, Argv: argv})
	require.NoError(e.t, err)
	return r
}

// mcpCall calls one MCP tool as the user.
func (e *e2e) mcpCall(tool, arguments string) *mcpToolResult {
	e.t.Helper()
	e.h.deps.Stdin = strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + tool + `","arguments":` + arguments + "}}\n")
	var answer struct {
		Result mcpToolResult `json:"result"`
	}
	require.NoError(e.t, json.Unmarshal([]byte(e.h.ok(e.t, "mcp")), &answer))
	require.Len(e.t, answer.Result.Content, 1)
	return &answer.Result
}

func TestTheMCPToolsOfferTheSameChoices(t *testing.T) {
	t.Parallel()
	inBothModes(t, func(t *testing.T, e *e2e) {
		before, instead := e.file("superseded"), e.file("its replacement")
		waiting := e.file("the dependent", before)
		for tool, args := range map[string]string{
			"ticket_cancel": `{"id":"` + before + `"}`, "ticket_update": `{"id":"` + before + `","status":"cancelled"}`,
		} {
			res := e.mcpCall(tool, args)
			require.True(t, res.IsError, tool)
			var refused control.ErrorBody
			require.NoError(t, json.Unmarshal([]byte(res.Content[0].Text), &refused), res.Content[0].Text)
			require.NotNil(t, refused.Dependents)
			assert.Equal(t, waiting, refused.Dependents.Dependents[0].Ticket.ID)
		}
		assert.NotEqual(t, "cancelled", e.statusOf(before))

		// Decided for no one it was shown, so refused afresh.
		assert.True(t, e.mcpCall("ticket_cancel", `{"id":"`+before+`","dependents":{"choice":"unblock","expect":["`+instead+`"]}}`).IsError)

		res := e.mcpCall("ticket_cancel", `{"id":"`+before+`","dependents":{"choice":"replace","replace_with":"`+instead+`","expect":["`+waiting+`"]}}`)
		require.False(t, res.IsError, res.Content[0].Text)
		var tk api.Ticket
		require.NoError(t, json.Unmarshal([]byte(res.Content[0].Text), &tk))
		assert.Equal(t, "cancelled", tk.Status)
		assert.Equal(t, []string{instead}, e.blockers(waiting))

		held := e.file("held on purpose", instead)
		assert.False(t, e.mcpCall("ticket_update", `{"id":"`+instead+`","status":"cancelled","dependents":{"choice":"keep_blocked"}}`).IsError)
		assert.Equal(t, []string{instead}, e.blockers(held))
	})
}
