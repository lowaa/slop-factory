package harnesstest

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/conformance/scripted"
	"github.com/lowaa/slop-factory/slop-bot/internal/scriptedmodel"
	"github.com/lowaa/slop-factory/slop-bot/internal/testwait"
)

// codexAsking is a non-permissive Codex, guarded as the daemon guards it,
// told to play turns.
type codexAsking struct {
	t      *testing.T
	ctx    context.Context
	conv   harness.Conversation
	server *scriptedmodel.Server
}

func startCodexAsking(t *testing.T, turns ...*scriptedmodel.Turn) *codexAsking {
	t.Helper()
	scripted.OptIn(t)
	bin := scripted.Binary(t, "codex")
	server, err := scriptedmodel.New(nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = server.Close() })
	require.NoError(t, server.Load(&scriptedmodel.Scenario{Name: "permissions", Turns: turns}))
	ws, _ := guardWorkspace(t)
	ws.Permissive = false
	tg := scripted.Codex(t, &scripted.TargetOptions{Binary: bin, ServerURL: server.URL(), Guard: realGuard(t)})
	tg.Workspace(ws)
	ctx := testwait.Context(t, "the scripted conversation")
	conv, err := tg.Harness.Start(ctx, ws, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conv.Stop(context.Background(), true) })
	require.NoError(t, conv.Send(ctx, &harness.Message{Text: "go"}))
	return &codexAsking{t: t, ctx: ctx, conv: conv, server: server}
}

// until is the next event of kind; a request asked meanwhile fails the test.
func (c *codexAsking) until(kind harness.EventKind) harness.Event {
	c.t.Helper()
	for {
		select {
		case ev, ok := <-c.conv.Events():
			require.True(c.t, ok, "the session ended")
			if ev.Kind == kind {
				return ev
			}
			require.NotEqual(c.t, harness.PermissionAsked, ev.Kind, "an unexpected request")
		case <-c.ctx.Done():
			require.FailNow(c.t, "never saw "+string(kind))
		}
	}
}

func (c *codexAsking) answer(r *harness.PermissionRequest, allow bool, reason string) {
	c.t.Helper()
	p, ok := c.conv.(harness.Permitter)
	require.True(c.t, ok)
	require.NoError(c.t, p.AnswerPermission(c.ctx, &harness.PermissionAnswer{ID: r.ID, Allow: allow, Reason: reason}))
}

func codexRuns(command, justification string) *scriptedmodel.Turn {
	in := scripted.CodexShell.Input(command)
	if justification != "" {
		in["sandbox_permissions"], in["justification"] = "require_escalated", justification
	}
	return &scriptedmodel.Turn{ToolCalls: []*scriptedmodel.ToolCall{{Name: scripted.CodexShell.Tool, Input: in}}}
}

// TestCodexAsksToLeaveItsSandbox: a non-permissive Codex runs what its
// sandbox allows unasked, and puts each request to leave it to the user:
// allowed, it runs; denied, it doesn't, and the model reads why; a merge
// is refused without asking.
func TestCodexAsksToLeaveItsSandbox(t *testing.T) {
	t.Parallel()
	c := startCodexAsking(t,
		codexRuns("true", ""),
		codexRuns("echo ALLOWED-$((40+2))", "Need A?"),
		codexRuns("echo DENIED-$((40+2))", "Need B?"),
		codexRuns("gh pr merge 12; echo MERGED-$((40+2))", "Need C?"),
		&scriptedmodel.Turn{Text: "done"},
	)
	r := c.until(harness.PermissionAsked).Permission
	assert.Contains(t, string(r.Input), "echo ALLOWED-$((40+2))")
	assert.Equal(t, "Need A?", r.Reason)
	c.answer(r, true, "")
	assert.Equal(t, harness.PermissionClosed, c.until(harness.PermissionClosed).Kind)

	r = c.until(harness.PermissionAsked).Permission
	assert.Equal(t, "Need B?", r.Reason)
	c.answer(r, false, "use the mirror")
	assert.Equal(t, harness.TurnCompleted, c.until(harness.TurnEnded).Outcome, "and the merge was never asked about")

	var text, results []string
	for _, q := range c.server.Recording().Conversation() {
		text, results = append(text, q.MessageText), append(results, q.ToolResults...)
	}
	all := strings.Join(results, "\n")
	assert.Contains(t, all, "ALLOWED-42")
	assert.NotContains(t, all, "DENIED-42")
	assert.NotContains(t, all, "MERGED-42")
	assert.Contains(t, strings.Join(text, "\n"), "use the mirror")
	assert.Contains(t, strings.Join(text, "\n"), "merge guard refused this")
	assert.Zero(t, c.server.Remaining())
}

func TestAnInterruptWithdrawsCodexsRequest(t *testing.T) {
	t.Parallel()
	c := startCodexAsking(t, codexRuns("echo x", "Need it?"))
	r := c.until(harness.PermissionAsked).Permission
	require.NoError(t, c.conv.Interrupt(c.ctx))
	assert.Equal(t, r.ID, c.until(harness.PermissionClosed).Permission.ID)
	assert.Equal(t, harness.TurnInterrupted, c.until(harness.TurnEnded).Outcome)
	assert.Empty(t, c.conv.(harness.Permitter).PendingPermissions())
}
