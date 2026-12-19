package cli

import (
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/conversation"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
)

func TestRetentionPreviewIsLocalAndReadOnly(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	p, err := paths.Resolve(h.deps.Env)
	require.NoError(t, err)
	require.NotZero(t, h.run(t, "retention", "preview"))
	assert.NoFileExists(t, p.TicketsDB())
	assert.NoFileExists(t, p.StateDB())

	stop := startDaemon(t, h)
	require.Zero(t, h.run(t, "ticket", "create", "--title", "private"), h.err.String())
	require.Zero(t, h.run(t, "retention", "preview"), h.err.String())
	assert.Contains(t, h.out.String(), "1 preparing  active")
	assert.NotContains(t, h.out.String(), "private")
	stop()
	s, err := conversation.Open(t.Context(), p, clock.Real{}, slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	c, err := s.Create(t.Context(), &conversation.New{Scope: conversation.Scope{Kind: conversation.Global}, Title: "private", Settings: conversation.Settings{Harness: "fake"}})
	require.NoError(t, err)
	require.NoError(t, s.Update(t.Context(), c.ID, &conversation.Change{Pinned: new(true)}))
	require.Zero(t, h.run(t, "retention", "preview"), h.err.String())
	assert.Contains(t, h.out.String(), "conversation:1 global  pinned conversation")
	assert.NotContains(t, h.out.String(), "private")
	require.Zero(t, h.run(t, "retention", "preview", "--json"), h.err.String())
	assert.Contains(t, h.out.String(), `"eligible": false`)
	assert.Contains(t, h.out.String(), `"standalone":`)
	assert.NotContains(t, h.out.String(), "private")
	h.deps.Token = "worker"
	assert.Equal(t, exitNoPerm, h.run(t, "retention", "preview"))
}
