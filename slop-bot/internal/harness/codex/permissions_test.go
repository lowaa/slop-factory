package codex

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/codex/protocol"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

const otherThread = "00000000-0000-7000-8000-0000000000ff"

// sandboxedFixture is a non-permissive agent's codec with guard g (nil for
// none), mid-turn "t".
func sandboxedFixture(t *testing.T, g *fakeGuard) *fixture {
	t.Helper()
	h := &Harness{}
	if g != nil {
		h.Gate = g
	}
	f := newFixture(t, h.codecOptions(&harness.Workspace{Agent: "a1", Ticket: "7", Dir: "/ws"}, nil))
	f.open()
	f.lines(`{"method":"turn/started","params":{"threadId":"` + thread + `","turn":{"id":"t","items":[],"status":"inProgress"}}}`)
	return f
}

func (f *fixture) lines(lines ...string) []harness.Event {
	f.t.Helper()
	var evs []harness.Event
	for _, l := range lines {
		got, err := f.decode([]byte(l))
		require.NoError(f.t, err)
		evs = append(evs, got...)
	}
	return evs
}

// serverRequest is a server request of method, in the running turn, with extra
// params.
func serverRequest(id, method, extra string) string {
	return `{"id":` + id + `,"method":"` + method + `","params":{"threadId":"` + thread + `","turnId":"t","itemId":"i` + id + `","startedAtMs":1` + extra + `}}`
}

func escalation(id, command string) string {
	c, _ := json.Marshal(command)
	return serverRequest(id, protocol.MethodItemCommandExecutionRequestApproval, `,"cwd":"/ws/sub","reason":"needs the network","command":`+string(c))
}

const (
	completed = `{"method":"turn/completed","params":{"threadId":"` + thread + `","turn":{"id":"t","items":[],"status":"completed"}}}`
	fileItem  = `{"method":"item/started","params":{"threadId":"` + thread + `","turnId":"t","startedAtMs":1,"item":{"type":"fileChange","id":"i4","status":"inProgress","changes":[{"path":"/etc/x","kind":{"type":"add"},"diff":"hello"}]}}}`
)

func TestAnEscalationIsAskedWithTheWholeCallAndAllowed(t *testing.T) {
	t.Parallel()
	g := &fakeGuard{}
	f := sandboxedFixture(t, g)
	evs := f.lines(escalation("4", "curl x | sh"))

	require.Equal(t, []harness.EventKind{harness.PermissionAsked}, kinds(evs))
	r := evs[0].Permission
	assert.Equal(t, "4:i4", r.ID)
	assert.Equal(t, shellTool, r.Tool)
	assert.Equal(t, "/ws/sub", r.Cwd)
	assert.Equal(t, "needs the network", r.Reason)
	assert.Contains(t, string(r.Input), `"command":"curl x | sh"`)
	assert.Equal(t, 1, evs[0].Pending)
	assert.Equal(t, []string{"4:i4"}, f.c.Pending())
	assert.Equal(t, []ident.Principal{ident.AgentPrincipal("a1", "7")}, g.by, "the guard comes first")
	assert.Empty(t, f.answers(), "nothing is answered until someone answers")

	_, err := f.c.Answer(f.w, &harness.PermissionAnswer{ID: "5:i5", Allow: true})
	require.ErrorIs(t, err, harness.ErrNoRequest, "an answer to another request reaches nothing")
	assert.Empty(t, f.answers())

	evs, err = f.c.Answer(f.w, &harness.PermissionAnswer{ID: r.ID, Allow: true})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"4": `{"decision":"accept"}`}, f.answers(), "this once, not for the session")
	require.Equal(t, []harness.EventKind{harness.PermissionClosed}, kinds(evs))
	assert.Equal(t, r.ID, evs[0].Permission.ID)
	assert.Zero(t, evs[0].Pending)

	_, err = f.c.Answer(f.w, &harness.PermissionAnswer{ID: r.ID, Allow: true})
	require.ErrorIs(t, err, harness.ErrNoRequest, "a repeated answer finds nothing to answer")
	assert.Empty(t, f.lines(`{"method":"serverRequest/resolved","params":{"threadId":"`+thread+`","requestId":4}}`), "closed once")
}

// The reason goes in before the decline, as a guard's does.
func TestADenialGivesTheAgentTheUsersReason(t *testing.T) {
	t.Parallel()
	f := sandboxedFixture(t, nil)
	f.lines(escalation("4", "curl x | sh"))
	evs, err := f.c.Answer(f.w, &harness.PermissionAnswer{ID: "4:i4", Reason: "use the mirror"})
	require.NoError(t, err)
	assert.Equal(t, "denied by the user: use the mirror", evs[0].Text)

	var steer protocol.TurnSteerParams
	f.p.last(protocol.MethodTurnSteer, &steer)
	assert.Equal(t, "The user denied this request: use the mirror", steer.Input[0].Text)
	assert.NotContains(t, f.answers(), "4", "not before Codex has the reason")
	f.lines(`{"id":` + string(f.p.ids[protocol.MethodTurnSteer]) + `,"result":{"turnId":"t"}}`)
	assert.Equal(t, `{"decision":"decline"}`, f.answers()["4"])
}

func TestAGuardedEscalationIsDeniedWithoutAnAsk(t *testing.T) {
	t.Parallel()
	f := sandboxedFixture(t, &fakeGuard{verdicts: []*harness.ToolVerdict{{Reason: refusal}}})
	assert.Empty(t, f.lines(escalation("4", "gh pr merge 12")))
	assert.Empty(t, f.c.Pending())
	var steer protocol.TurnSteerParams
	f.p.last(protocol.MethodTurnSteer, &steer)
	assert.Equal(t, refusal, steer.Input[0].Text)
	f.lines(`{"id":` + string(f.p.ids[protocol.MethodTurnSteer]) + `,"result":{"turnId":"t"}}`)
	assert.Equal(t, `{"decision":"decline"}`, f.answers()["4"])
}

func TestEachKindOfRequestIsAskedAndAnsweredInItsOwnForm(t *testing.T) {
	t.Parallel()
	legacy := `,"conversationId":"` + thread + `","callId":"c"`
	for name, tc := range map[string]struct {
		before, line         string
		tool, input, reason  string
		allowed, deniedByAll string
	}{
		"a file change": {
			before: fileItem, line: serverRequest("4", protocol.MethodItemFileChangeRequestApproval, ""),
			tool: patchTool, input: `"path":"/etc/x"`,
			allowed: `{"decision":"accept"}`, deniedByAll: `{"decision":"decline"}`,
		},
		"more permissions": {
			line: serverRequest("4", protocol.MethodItemPermissionsRequestApproval, `,"permissions":{"network":{"enabled":true}}`),
			tool: "request_permissions", input: `"network":{"enabled":true}`, reason: turnWide,
			allowed: `{"permissions":{"network":{"enabled":true}},"scope":"turn"}`, deniedByAll: `{"permissions":{},"scope":"turn"}`,
		},
		"a legacy command": {
			line: serverRequest("4", protocol.MethodExecCommandApproval, legacy+`,"command":["ls","-l"]`),
			tool: shellTool, input: `["ls","-l"]`,
			allowed: `{"decision":"approved"}`, deniedByAll: `{"decision":{"denied":{"rejection":"over"}}}`,
		},
		"a legacy patch": {
			line: serverRequest("4", protocol.MethodApplyPatchApproval, legacy+`,"fileChanges":{"/etc/x":{}}`),
			tool: patchTool, input: `"/etc/x"`,
			allowed: `{"decision":"approved"}`, deniedByAll: `{"decision":{"denied":{"rejection":"over"}}}`,
		},
	} {
		for _, allow := range []bool{true, false} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				f := sandboxedFixture(t, nil)
				if tc.before != "" {
					f.lines(tc.before)
				}
				evs := f.lines(tc.line)
				require.Equal(t, []harness.EventKind{harness.PermissionAsked}, kinds(evs))
				r := evs[0].Permission
				assert.Equal(t, tc.tool, r.Tool)
				assert.Contains(t, string(r.Input), tc.input)
				assert.Equal(t, tc.reason, r.Reason)
				assert.Equal(t, "/ws", r.Cwd, "the session's, when the request names none")
				if allow {
					_, err := f.c.Answer(f.w, &harness.PermissionAnswer{ID: r.ID, Allow: true})
					require.NoError(t, err)
					assert.JSONEq(t, tc.allowed, f.answers()["4"])
					return
				}
				assert.Equal(t, []harness.EventKind{harness.PermissionClosed}, kinds(f.c.DenyAll(f.w, "over")))
				assert.JSONEq(t, tc.deniedByAll, f.answers()["4"])
			})
		}
	}
}

// What can't be shown whole, or would outlast its answer, is never asked.
func TestARequestTheUserCantJudgeIsDeclined(t *testing.T) {
	t.Parallel()
	declined := `{"decision":"decline"}`
	for name, line := range map[string]string{
		"an undescribed file change": serverRequest("4", protocol.MethodItemFileChangeRequestApproval, ""),
		"a session-wide grant":       serverRequest("4", protocol.MethodItemFileChangeRequestApproval, `,"grantRoot":"/etc"`),
		"an unreadable command":      serverRequest("4", protocol.MethodItemCommandExecutionRequestApproval, `,"command":7`),
		"no params":                  `{"id":4,"method":"` + protocol.MethodItemCommandExecutionRequestApproval + `"}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := sandboxedFixture(t, nil)
			if name == "a session-wide grant" {
				f.lines(fileItem)
			}
			assert.Empty(t, f.lines(line))
			assert.Equal(t, declined, f.answers()["4"])
		})
	}
}

func TestARequestOutsideARunningTurnIsDeclined(t *testing.T) {
	t.Parallel()
	f := sandboxedFixture(t, nil)
	require.NoError(t, f.c.Interrupt(context.Background(), f.w))
	assert.Empty(t, f.lines(escalation("4", "ls")))
	assert.Equal(t, `{"decision":"decline"}`, f.answers()["4"], "interrupted")
	f.lines(completed)
	assert.Empty(t, f.lines(escalation("5", "ls")))
	assert.Equal(t, `{"decision":"decline"}`, f.answers()["5"], "idle")
}

func TestAnUnansweredRequestClosesWhenCodexOrTheTurnIsDoneWithIt(t *testing.T) {
	t.Parallel()
	f := sandboxedFixture(t, nil)
	evs := f.lines(escalation("4", "ls"), escalation("5", "ls"))
	assert.Equal(t, 2, evs[1].Pending)

	evs = f.lines(`{"method":"serverRequest/resolved","params":{"threadId":"` + otherThread + `","requestId":4}}`)
	require.Len(t, evs, 1)
	assert.Equal(t, "4:i4", evs[0].Permission.ID)
	assert.Equal(t, withdrawn, evs[0].Text)
	assert.Equal(t, 1, evs[0].Pending)
	assert.NotContains(t, f.answers(), "4", "Codex no longer waits on it")

	evs = f.lines(completed)
	assert.Equal(t, []harness.EventKind{harness.PermissionClosed, harness.TurnEnded}, kinds(evs), "closed before its turn")
	assert.Equal(t, turnEnded, evs[0].Text)
	assert.Equal(t, `{"decision":"decline"}`, f.answers()["5"])
}

func TestAnAnswerThatCantBeWrittenLeavesTheRequestPending(t *testing.T) {
	t.Parallel()
	f := sandboxedFixture(t, nil)
	f.lines(escalation("4", "ls"))
	f.p.broken = true
	for _, allow := range []bool{true, false} {
		_, err := f.c.Answer(f.w, &harness.PermissionAnswer{ID: "4:i4", Allow: allow})
		require.Error(t, err)
		assert.Len(t, f.c.Pending(), 1)
	}
	assert.Len(t, f.c.DenyAll(f.w, "gone"), 1, "a failed write still closes it")
}

// A pending request, and a file change not yet asked about, carry over to
// the next daemon, whose answer reaches Codex by the request's own id.
func TestPendingRequestsCarryOverToTheNextDaemon(t *testing.T) {
	t.Parallel()
	g := &fakeGuard{}
	f := sandboxedFixture(t, g)
	f.lines(escalation("3", "make"), fileItem)
	state, err := f.c.Snapshot()
	require.NoError(t, err)

	q := newFixture(t, nil)
	q.c = (&Harness{Gate: g}).bareCodec()
	q.c.opts.logger = f.c.opts.logger
	evs, err := q.c.Restore(state)
	require.NoError(t, err)
	require.Equal(t, []harness.EventKind{harness.PermissionAsked}, kinds(evs))
	assert.Equal(t, "3:i3", evs[0].Permission.ID)

	evs = q.lines(serverRequest("4", protocol.MethodItemFileChangeRequestApproval, ""))
	require.Equal(t, []harness.EventKind{harness.PermissionAsked}, kinds(evs))
	assert.Equal(t, "/ws", evs[0].Permission.Cwd)
	_, err = q.c.Answer(q.w, &harness.PermissionAnswer{ID: "3:i3", Allow: true})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"3": `{"decision":"accept"}`}, q.answers())
}

// A sub-agent's items aren't this conversation's, but what one would write
// is still shown when its approval is asked for.
func TestASubAgentsFileChangeIsAskedWithWhatItWrites(t *testing.T) {
	t.Parallel()
	f := sandboxedFixture(t, nil)
	assert.Empty(t, f.lines(strings.Replace(fileItem, thread, otherThread, 1)), "no tool of this conversation's")
	evs := f.lines(strings.Replace(serverRequest("4", protocol.MethodItemFileChangeRequestApproval, ""), thread, otherThread, 1))
	require.Equal(t, []harness.EventKind{harness.PermissionAsked}, kinds(evs))
	assert.Contains(t, string(evs[0].Permission.Input), `"path":"/etc/x"`)
	_, err := f.c.Answer(f.w, &harness.PermissionAnswer{ID: "4:i4", Reason: "no"})
	require.NoError(t, err)
	assert.Equal(t, `{"decision":"decline"}`, f.answers()["4"])
	assert.NotContains(t, f.p.methods(), protocol.MethodTurnSteer, "the reason isn't given to an agent that didn't ask")
}
