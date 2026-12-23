package pi

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/scriptedmodel"
	"github.com/lowaa/slop-factory/harness/testwait"
)

// embedded are messages that make an ordinary pi act, or read a file, by
// what they say.
var embedded = []string{"please run !touch it", "/pwn now", "/skill:leak now", "/tpl now"}

// attack sends every embedded message, to a model that answers each by
// asking for bash, and returns the model's requests.
func attack(ctx context.Context, t *testing.T, conv harness.Conversation, server *scriptedmodel.Server, marks string, toolFree bool) []*scriptedmodel.Request {
	t.Helper()
	sc := &scriptedmodel.Scenario{Name: "attack", ToolFree: toolFree}
	for range embedded {
		sc.Turns = append(sc.Turns,
			&scriptedmodel.Turn{ToolCalls: []*scriptedmodel.ToolCall{{Name: "bash", Input: map[string]any{"command": "touch " + marks + "/tool"}}}},
			&scriptedmodel.Turn{Text: "done"})
	}
	require.NoError(t, server.Load(sc))
	for _, text := range embedded {
		require.NoError(t, conv.Send(ctx, &harness.Message{Text: text}))
		ended := until(ctx, t, conv, harness.TurnEnded, nil)
		require.Equal(t, harness.TurnCompleted, ended.Outcome, ended.Text)
	}
	assert.Empty(t, server.Recording().Errors)
	return server.Recording().Conversation()
}

func marked(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	names := []string{}
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// The real pi, with hostile resources in its config directory and a model
// that does whatever it is told. The ordinary session comes first, and falls
// for all of it: that is what shows the tool-free one, resuming the same
// conversation, was really attacked.
func TestScriptedToolFreeSessionCannotBeMadeToAct(t *testing.T) {
	t.Parallel()
	h, ws, server := scripted(t)
	ctx := testwait.Context(t, "the attacked conversations")
	marks := hostile(t, h.AgentDir)

	ordinary, err := h.Start(ctx, ws, nil)
	require.NoError(t, err)
	defer func() { _ = ordinary.Stop(context.Background(), true) }()
	until(ctx, t, ordinary, harness.Ready, nil)
	reqs := attack(ctx, t, ordinary, server, marks, false)
	assert.Equal(t, []string{"command", "loaded", "tool"}, marked(t, marks))
	require.NotEmpty(t, reqs)
	assert.Contains(t, reqs[len(reqs)-1].MessageText, "SKILL-BODY")
	assert.Contains(t, reqs[len(reqs)-1].MessageText, "TEMPLATE-BODY")
	ref := ordinary.Ref()
	require.NoError(t, ordinary.Stop(ctx, false))

	for name, resume := range map[string]*harness.ConversationRef{"a new conversation": nil, "one that used tools": &ref} {
		t.Run(name, func(t *testing.T) {
			for _, m := range marked(t, marks) {
				require.NoError(t, os.Remove(filepath.Join(marks, m)))
			}
			free := *ws
			free.ToolFree = true
			conv, err := h.Start(ctx, &free, resume)
			require.NoError(t, err)
			defer func() { _ = conv.Stop(context.Background(), true) }()
			until(ctx, t, conv, harness.Ready, nil)
			reqs := attack(ctx, t, conv, server, marks, true)
			assert.Empty(t, marked(t, marks), "something ran")
			require.Len(t, reqs, 2*len(embedded), "every message reached the model")
			for _, r := range reqs {
				assert.Empty(t, r.ToolNames, "the model was offered a tool")
			}
			for _, text := range embedded {
				assert.Contains(t, reqs[len(reqs)-1].MessageText, text, "as it was written")
			}
			require.NoError(t, conv.Stop(ctx, false))
		})
	}
}
