package codex

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/codex/protocol"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/registry"
	"github.com/lowaa/slop-factory/slop-bot/internal/testexec"
	"github.com/lowaa/slop-factory/slop-bot/internal/testwait"
)

// appServer is a codex that only takes a conversation up: it answers
// initialize and the thread's start or resume, recording what it was sent
// and its arguments, then reads on until its input closes.
const appServer = `#!/bin/sh
printf '%s\n' "$@" > "$CODEX_HOME/args"
answer() {
  read -r line
  printf '%s\n' "$line" >> "$CODEX_HOME/sent"
  id=${line#*'"id":'}
  printf '{"id":%s,"result":%s}\n' "${id%%[,\}]*}" "$1"
}
answer '{"userAgent":"codex/0.172.0"}'
read -r initialized
answer '{"thread":{"id":"0199a213-81c0-7800-8aa1-bbab2a035a53"}}'
cat > /dev/null
`

// The descriptor's driver starts codex's app-server for a workspace, as the
// daemon has it: under the client's version, the workspace's flags and a
// thread of its own, which the attach plan resumes in Codex's TUI.
func TestTheDescriptorsDriverStartsAConversation(t *testing.T) {
	t.Parallel()
	const threadID = "0199a213-81c0-7800-8aa1-bbab2a035a53"
	for name, resume := range map[string]*harness.ConversationRef{
		"new": nil, "resumed": {Harness: Name, Driver: Driver, ID: threadID},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			bin := filepath.Join(home, "codex")
			testexec.WriteScript(t, bin, appServer)
			h, ok := Descriptor.Drivers[0].Build(&registry.Deps{Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{}, ClientVersion: "9.8.7"}).(*Harness)
			require.True(t, ok)
			h.Binary = bin
			h.Environ = func() []string { return []string{"PATH=" + os.Getenv("PATH"), "CODEX_HOME=" + home} }
			ctx := testwait.Context(t, "the conversation")
			ws := &harness.Workspace{Dir: t.TempDir(), Model: "gpt-x", Permissive: true}
			conv, err := h.Start(ctx, ws, resume)
			require.NoError(t, err)
			defer func() { _ = conv.Stop(context.Background(), true) }()
			assert.Equal(t, harness.ConversationRef{Harness: Name, Driver: Driver, ID: threadID}, conv.Ref())

			args, err := os.ReadFile(filepath.Join(home, "args")) // #nosec G304 -- the test's own file
			require.NoError(t, err)
			assert.Equal(t, "app-server\n-c\nmodel=\"gpt-x\"\n", string(args))
			sent := readLines(t, filepath.Join(home, "sent"))
			require.Len(t, sent, 2)
			var init struct {
				Params protocol.InitializeParams `json:"params"`
			}
			require.NoError(t, json.Unmarshal(sent[0], &init))
			assert.Equal(t, "9.8.7", init.Params.ClientInfo.Version)
			method := protocol.MethodThreadStart
			if resume != nil {
				method = protocol.MethodThreadResume
				assert.Contains(t, string(sent[1]), threadID)
			}
			assert.Contains(t, string(sent[1]), `"`+method+`"`)

			plan, err := conv.AttachPlan(ctx)
			require.NoError(t, err)
			assert.Equal(t, harness.HandOver, plan.Kind)
			assert.Equal(t, bin, plan.Command.Path)
			assert.Equal(t, []string{"resume", threadID}, plan.Command.Args[:2])
		})
	}
}

func TestStartSaysWhyItCant(t *testing.T) {
	t.Parallel()
	h := &Harness{}
	h.Binary = filepath.Join(t.TempDir(), "none")
	_, err := h.Start(t.Context(), &harness.Workspace{Dir: t.TempDir()}, nil)
	require.Error(t, err, "no codex")
	h.ModelProvider = &ModelProvider{ID: "a.b"}
	testexec.WriteScript(t, h.Binary, "#!/bin/sh\n")
	_, err = h.Start(t.Context(), &harness.Workspace{Dir: t.TempDir()}, nil)
	require.ErrorContains(t, err, "bare key")
}
