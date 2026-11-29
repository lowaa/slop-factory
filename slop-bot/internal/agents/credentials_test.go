package agents_test

import (
	"context"
	"maps"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
)

// fixedHash is its token's hash, in state.db's shape.
const fixedHash = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

// fixedCredentials issues one token.
type fixedCredentials struct{}

func (fixedCredentials) Issue() (token, hash string, err error) { return "tok-1", fixedHash, nil }

// An agent's token comes from the injected Credentials: its harness gets it
// under the variable the CLI reads, and state.db keeps their hash of it.
func TestAnAgentsTokenComesFromTheInjectedCredentials(t *testing.T) {
	t.Parallel()
	f := newFixtureWith(t, "", nil, fixedCredentials{})
	env := make(chan map[string]string, 1)
	f.hooks.set(func(h *harnessHooks) {
		h.start = func(_ context.Context, ws *harness.Workspace, _ *harness.ConversationRef) error {
			env <- maps.Clone(ws.Env)
			return nil
		}
	})
	tk := f.file("t", nil)
	f.user(f.session())

	assert.Equal(t, "tok-1", (<-env)[api.AgentTokenEnv])
	id, err := f.state.Agents.AgentForTokenHash(context.Background(), fixedHash)
	require.NoError(t, err)
	assert.Equal(t, f.agentFor(tk.ID).ID, id.Agent)
}
