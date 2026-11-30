package agents

import (
	"bytes"
	"errors"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths/pathstest"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

// forgettingHarness keeps what its Forget is given, and fails it with err.
type forgettingHarness struct {
	harness.AIHarness
	got []*harness.Workspace
	err error
}

func (h *forgettingHarness) Features() *harness.Features {
	return &harness.Features{Forget: func(ws *harness.Workspace) error {
		h.got = append(h.got, ws)
		return h.err
	}}
}

type oneHarness struct{ h harness.AIHarness }

func (o oneHarness) Harness(string) (harness.AIHarness, bool) { return o.h, o.h != nil }

// An ended agent's harness forgets what it kept for the workspace it ran
// in: where its conversation started, with its other worktrees beside.
// One that can't is warned of; one with nothing to forget is let be.
func TestAnEndedAgentsHarnessForgetsItsWorkspace(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 4)
	logs := &bytes.Buffer{}
	m.opts.Logger = slog.New(slog.NewTextHandler(logs, nil))
	m.opts.Paths = pathstest.Linux(t, t.TempDir(), "/tmp")
	h := &forgettingHarness{err: errors.New("sidecar locked")}
	m.opts.Harnesses = oneHarness{h}
	rec := &state.Agent{ID: "a1", Ticket: "T-1", Harness: "agy", ConversationDir: "/w/started-here", Worktrees: []state.Worktree{
		{Repo: "app", Path: "/w/app", Primary: true}, {Repo: "lib", Path: "/w/lib"},
	}}

	m.forgetWorkspace(rec)

	require.Len(t, h.got, 1)
	assert.Equal(t, "/w/started-here", h.got[0].Dir, "where its conversation started")
	assert.Equal(t, []string{"/w/lib"}, h.got[0].ExtraDirs)
	assert.Contains(t, logs.String(), "removing what the harness kept for a workspace")

	m.opts.Harnesses = oneHarness{}
	m.forgetWorkspace(rec) // a harness this build doesn't have: nothing to forget
	assert.Len(t, h.got, 1)
}
