package claudecode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/rpcdriver"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// canUseToolLine is a request as Claude Code 2.1.347 sent it (the protocol
// spike), with its id parameterised.
func canUseToolLine(id, command string) string {
	input, _ := json.Marshal(map[string]string{"command": command, "description": "Create empty file"})
	return `{"type":"control_request","request_id":"` + id + `","request":{"subtype":"can_use_tool","tool_name":"Bash",` +
		`"display_name":"Bash","input":` + string(input) + `,"description":"Create empty file",` +
		`"permission_suggestions":[{"type":"setMode","mode":"acceptEdits","destination":"session"}],` +
		`"blocked_path":"/work/f.txt","tool_use_id":"toolu_1"}}`
}

const (
	initLine    = `{"type":"system","subtype":"init","claude_code_version":"2.1.347"}`
	successLine = `{"type":"result","subtype":"success","is_error":false,"result":"ok"}`
)

// recordingGate is a ToolGate that answers what it is given and records
// the calls it was asked about.
type recordingGate struct {
	verdict *harness.ToolVerdict
	calls   []*harness.Call
	by      []ident.Principal
}

func (g *recordingGate) Check(_ context.Context, by ident.Principal, call *harness.Call) *harness.ToolVerdict {
	g.calls, g.by = append(g.calls, call), append(g.by, by)
	return g.verdict
}

type permCodec struct {
	c   *codec
	out *bytes.Buffer
	w   *rpcdriver.Wire
}

func newPermCodec(gate harness.ToolGate) *permCodec {
	out := &bytes.Buffer{}
	c := &codec{permissions: permissions{
		gate: gate, by: ident.AgentPrincipal("t1-a", "t1"), call: Descriptor.Call, cwd: "/work",
	}}
	// Each test's turn is one slop-bot asked for: its init opens it.
	c.sent.Store(true)
	return &permCodec{c: c, out: out, w: rpcdriver.NewWire(out)}
}

func (p *permCodec) decode(t *testing.T, lines ...string) []harness.Event {
	t.Helper()
	var evs []harness.Event
	for _, l := range lines {
		got, err := p.c.Decode([]byte(l), p.w)
		require.NoError(t, err)
		evs = append(evs, got...)
	}
	return evs
}

// written are the control responses written so far, and clears them.
func (p *permCodec) written(t *testing.T) []controlResponse {
	t.Helper()
	var out []controlResponse
	for _, l := range strings.Split(strings.TrimSpace(p.out.String()), "\n") {
		if l == "" {
			continue
		}
		var r controlResponse
		require.NoError(t, json.Unmarshal([]byte(l), &r))
		out = append(out, r)
	}
	p.out.Reset()
	return out
}

func TestAPermissionRequestIsAskedWithTheWholeCall(t *testing.T) {
	t.Parallel()
	p := newPermCodec(nil)
	command := `python3 - <<'EOF'` + "\nprint(\"$x $$\")\nEOF\n | grep -v x"
	evs := p.decode(t, initLine, canUseToolLine("req-1", command))
	require.Equal(t, []harness.EventKind{harness.TurnStarted, harness.PermissionAsked}, kinds(evs))
	r := evs[1].Permission
	require.NotNil(t, r)
	assert.Equal(t, "req-1", r.ID)
	assert.Equal(t, "Bash", r.Tool)
	assert.JSONEq(t, `{"command":`+mustJSON(t, command)+`,"description":"Create empty file"}`, string(r.Input), "the input exactly as sent")
	assert.Equal(t, "/work", r.Cwd)
	assert.Equal(t, "Create empty file; it needs approval for /work/f.txt", r.Reason)
	assert.Equal(t, 1, evs[1].Pending)
	assert.Empty(t, p.written(t), "nothing is answered until someone answers")
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return string(b)
}

func TestAnAllowRunsTheCallAsAsked(t *testing.T) {
	t.Parallel()
	p := newPermCodec(nil)
	evs := p.decode(t, initLine, canUseToolLine("req-1", "touch f.txt"))
	input := evs[1].Permission.Input

	closed, err := p.c.Answer(p.w, &harness.PermissionAnswer{ID: "req-1", Allow: true})
	require.NoError(t, err)
	got := p.written(t)
	require.Len(t, got, 1)
	assert.Equal(t, "control_response", got[0].Type)
	assert.Equal(t, "success", got[0].Response.Subtype)
	assert.Equal(t, "req-1", got[0].Response.RequestID, "the answer names the request it answers")
	assert.Equal(t, behaviorAllow, got[0].Response.Response.Behavior)
	assert.JSONEq(t, string(input), string(got[0].Response.Response.UpdatedInput), "the call runs unchanged")
	require.Len(t, closed, 1)
	assert.Equal(t, harness.PermissionClosed, closed[0].Kind)
	assert.Equal(t, "req-1", closed[0].Permission.ID)
	assert.Equal(t, "allowed by the user", closed[0].Text)
	assert.Zero(t, closed[0].Pending)

	_, err = p.c.Answer(p.w, &harness.PermissionAnswer{ID: "req-1", Allow: true})
	require.ErrorIs(t, err, harness.ErrNoRequest, "a repeated answer finds nothing to answer")
	assert.Empty(t, p.written(t))
}

func TestADenyGivesTheAgentTheReason(t *testing.T) {
	t.Parallel()
	p := newPermCodec(nil)
	p.decode(t, initLine, canUseToolLine("req-1", "rm -rf build"))
	closed, err := p.c.Answer(p.w, &harness.PermissionAnswer{ID: "req-1", Reason: "use make clean"})
	require.NoError(t, err)
	got := p.written(t)
	require.Len(t, got, 1)
	assert.Equal(t, "req-1", got[0].Response.RequestID)
	assert.Equal(t, behaviorDeny, got[0].Response.Response.Behavior)
	assert.Equal(t, "The user denied this tool call: use make clean", got[0].Response.Response.Message)
	assert.Empty(t, got[0].Response.Response.UpdatedInput)
	assert.Equal(t, "denied by the user: use make clean", closed[0].Text)
}

func TestAnAnswerToAnotherRequestReachesNothing(t *testing.T) {
	t.Parallel()
	p := newPermCodec(nil)
	evs := p.decode(t, initLine, canUseToolLine("req-1", "touch a"), canUseToolLine("req-2", "touch b"))
	assert.Equal(t, 2, evs[len(evs)-1].Pending)

	_, err := p.c.Answer(p.w, &harness.PermissionAnswer{ID: "req-9", Allow: true})
	require.ErrorIs(t, err, harness.ErrNoRequest)
	assert.Empty(t, p.written(t), "an unknown id is never answered")

	closed, err := p.c.Answer(p.w, &harness.PermissionAnswer{ID: "req-2", Allow: true})
	require.NoError(t, err)
	assert.Equal(t, "req-2", p.written(t)[0].Response.RequestID)
	assert.Equal(t, 1, closed[0].Pending, "req-1 still waits")
}

func TestAWithdrawnRequestCanNoLongerBeAnswered(t *testing.T) {
	t.Parallel()
	p := newPermCodec(nil)
	p.decode(t, initLine, canUseToolLine("req-1", "touch a"))
	evs := p.decode(t, `{"type":"control_cancel_request","request_id":"req-1"}`)
	require.Equal(t, []harness.EventKind{harness.PermissionClosed}, kinds(evs))
	assert.Equal(t, withdrawn, evs[0].Text)

	_, err := p.c.Answer(p.w, &harness.PermissionAnswer{ID: "req-1", Allow: true})
	require.ErrorIs(t, err, harness.ErrNoRequest, "nothing approves late")
	assert.Empty(t, p.written(t))
}

func TestAWithdrawalAfterTheTurnStartsNoTurn(t *testing.T) {
	t.Parallel()
	p := newPermCodec(nil)
	evs := p.decode(t, initLine, successLine, `{"type":"control_cancel_request","request_id":"req-1"}`)
	assert.Equal(t, []harness.EventKind{harness.TurnStarted, harness.UsageReport, harness.TurnEnded}, kinds(evs))
}

func TestARequestPendingAtTheTurnsEndIsDeniedFirst(t *testing.T) {
	t.Parallel()
	p := newPermCodec(nil)
	p.decode(t, initLine, canUseToolLine("req-1", "touch a"))
	evs := p.decode(t, successLine)
	require.Equal(t, []harness.EventKind{harness.PermissionClosed, harness.UsageReport, harness.TurnEnded}, kinds(evs))
	assert.Equal(t, turnEndedUnanswered, evs[0].Text)
	got := p.written(t)
	require.Len(t, got, 1)
	assert.Equal(t, behaviorDeny, got[0].Response.Response.Behavior)
	_, err := p.c.Answer(p.w, &harness.PermissionAnswer{ID: "req-1", Allow: true})
	require.ErrorIs(t, err, harness.ErrNoRequest)
}

func TestTheMergeGuardDeniesARefusedCallWithoutAnAsk(t *testing.T) {
	t.Parallel()
	gate := &recordingGate{verdict: &harness.ToolVerdict{Reason: "merges go through the PR"}}
	p := newPermCodec(gate)
	evs := p.decode(t, initLine, canUseToolLine("req-1", "gh pr merge 3"))
	assert.Equal(t, []harness.EventKind{harness.TurnStarted}, kinds(evs), "nobody is asked")
	got := p.written(t)
	require.Len(t, got, 1)
	assert.Equal(t, "req-1", got[0].Response.RequestID)
	assert.Equal(t, behaviorDeny, got[0].Response.Response.Behavior)
	assert.Equal(t, "merges go through the PR", got[0].Response.Response.Message)
	require.Len(t, gate.calls, 1)
	assert.Equal(t, &harness.Call{Kind: harness.CallShell, Tool: "Bash", Command: "gh pr merge 3", Cwd: "/work"}, gate.calls[0])
	assert.Equal(t, ident.AgentPrincipal("t1-a", "t1"), gate.by[0])
}

func TestACallTheGuardAllowsIsAsked(t *testing.T) {
	t.Parallel()
	gate := &recordingGate{verdict: &harness.ToolVerdict{Allow: true}}
	p := newPermCodec(gate)
	evs := p.decode(t, initLine, canUseToolLine("req-1", "touch a"))
	assert.Equal(t, []harness.EventKind{harness.TurnStarted, harness.PermissionAsked}, kinds(evs))
	assert.Empty(t, p.written(t))
}

func TestOtherControlRequestsAreNotAsked(t *testing.T) {
	t.Parallel()
	p := newPermCodec(nil)
	evs := p.decode(t, initLine, `{"type":"control_request","request_id":"x","request":{"subtype":"hook_callback"}}`)
	assert.Equal(t, []harness.EventKind{harness.TurnStarted}, kinds(evs))
}

func TestDenyAllClosesEveryPendingRequest(t *testing.T) {
	t.Parallel()
	p := newPermCodec(nil)
	p.decode(t, initLine, canUseToolLine("req-1", "touch a"), canUseToolLine("req-2", "touch b"))
	evs := p.c.DenyAll(p.w, "stopping")
	require.Len(t, evs, 2)
	assert.Equal(t, []string{"req-1", "req-2"}, []string{evs[0].Permission.ID, evs[1].Permission.ID})
	assert.Equal(t, []int{1, 0}, []int{evs[0].Pending, evs[1].Pending})
	got := p.written(t)
	require.Len(t, got, 2)
	assert.Equal(t, "stopping", got[1].Response.Response.Message)
}

// brokenPipe is a Claude Code whose stdin is gone.
type brokenPipe struct{}

func (brokenPipe) Write([]byte) (int, error) { return 0, errors.New("broken pipe") }

// An answer that can't be written leaves its request pending, to answer
// again; a denial the driver makes still closes its request, since a
// session that can't be written to is ending.
func TestAnAnswerThatCantBeWrittenLeavesTheRequestPending(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	p := newPermCodec(nil)
	p.c.logger = slog.New(slog.NewTextHandler(&logs, nil))
	p.decode(t, initLine, canUseToolLine("req-1", "touch f.txt"))
	broken := rpcdriver.NewWire(brokenPipe{})

	_, err := p.c.Answer(broken, &harness.PermissionAnswer{ID: "req-1", Allow: true})
	require.Error(t, err)
	assert.Len(t, p.c.pending, 1, "still pending")

	closed := p.c.DenyAll(broken, "stopping")
	require.Len(t, closed, 1)
	assert.Empty(t, p.c.pending)
	assert.Contains(t, logs.String(), "denying an unanswered permission request")
}

func TestAGuardDenialThatCantBeWrittenIsLogged(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	p := newPermCodec(&recordingGate{verdict: &harness.ToolVerdict{Reason: "refused"}})
	p.c.logger = slog.New(slog.NewTextHandler(&logs, nil))
	_, err := p.c.Decode([]byte(initLine), p.w)
	require.NoError(t, err)

	evs, err := p.c.Decode([]byte(canUseToolLine("req-1", "gh pr merge 1")), rpcdriver.NewWire(brokenPipe{}))
	require.NoError(t, err)
	assert.Empty(t, evs, "never asked")
	assert.Contains(t, logs.String(), "denying a guarded permission request")
}

// A tool called with no input is asked with an empty object, which is
// what an allow hands back as its updatedInput.
func TestARequestWithNoInputIsAskedWithAnEmptyOne(t *testing.T) {
	t.Parallel()
	p := newPermCodec(nil)
	line := `{"type":"control_request","request_id":"req-1","request":{"subtype":"can_use_tool","tool_name":"ExitPlanMode"}}`
	evs := p.decode(t, initLine, line)
	require.Len(t, evs, 2)
	assert.JSONEq(t, `{}`, string(evs[1].Permission.Input))
	assert.Empty(t, evs[1].Permission.Reason)
}
