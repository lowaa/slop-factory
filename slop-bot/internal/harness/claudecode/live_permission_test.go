package claudecode

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
)

// TestLivePermissionRequests has the real Claude Code ask permission, and
// takes each answer. Under --dangerously-skip-permissions it couldn't be
// made to ask reliably (the protocol spike), so the session isn't
// permissive: there a file write by shell asks every time. It runs in the
// live helper's scratch directory, and only touches files there.
func TestLivePermissionRequests(t *testing.T) {
	h, ws := live(t)
	ws.Permissive = false
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	conv, err := h.Start(ctx, ws, nil)
	require.NoError(t, err)
	defer func() { _ = conv.Stop(context.Background(), true) }()
	until(t, ctx, conv, harness.Ready, nil)
	p, ok := conv.(harness.Permitter)
	require.True(t, ok)

	ask := func(file string) *harness.PermissionRequest {
		t.Helper()
		require.NoError(t, conv.Send(ctx, &harness.Message{Text: "Run exactly this shell command with your Bash tool, once: touch " + file +
			"\nIf it is refused, don't try another way: reply with REFUSED and the reason you were given, then stop."}))
		r := until(t, ctx, conv, harness.PermissionAsked, nil).Permission
		require.NotNil(t, r)
		assert.Equal(t, "Bash", r.Tool)
		var in struct{ Command string }
		require.NoError(t, json.Unmarshal(r.Input, &in))
		assert.Contains(t, in.Command, file, "the whole input")
		assert.Equal(t, ws.Dir, r.Cwd)
		return r
	}

	denied := ask("denied.txt")
	require.NoError(t, p.AnswerPermission(ctx, &harness.PermissionAnswer{ID: denied.ID, Reason: "LIVE-DENY-REASON"}))
	var text strings.Builder
	ended := until(t, ctx, conv, harness.TurnEnded, func(e harness.Event) { text.WriteString(e.Text) })
	assert.Equal(t, harness.TurnCompleted, ended.Outcome)
	assert.Contains(t, text.String(), "REFUSED")
	assert.NoFileExists(t, filepath.Join(ws.Dir, "denied.txt"))

	allowed := ask("allowed.txt")
	assert.NotEqual(t, denied.ID, allowed.ID)
	require.ErrorIs(t, p.AnswerPermission(ctx, &harness.PermissionAnswer{ID: denied.ID, Allow: true}), harness.ErrNoRequest,
		"the old request's answer reaches nothing")
	require.NoError(t, p.AnswerPermission(ctx, &harness.PermissionAnswer{ID: allowed.ID, Allow: true}))
	assert.Equal(t, harness.TurnCompleted, until(t, ctx, conv, harness.TurnEnded, nil).Outcome)
	_, err = os.Stat(filepath.Join(ws.Dir, "allowed.txt"))
	assert.NoError(t, err, "the allowed command ran")
}
