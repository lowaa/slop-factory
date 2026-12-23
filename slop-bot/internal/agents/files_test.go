package agents_test

import (
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/artifact"
	"github.com/lowaa/slop-factory/slop-bot/internal/fileinput"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWorkerFilesMove(t *testing.T) {
	t.Parallel()
	f := newFixtureFor(t, moveCfg, bothHarnesses)
	ctx, user := f.ctx(), ident.UserPrincipal()
	log := slog.New(slog.DiscardHandler)
	store, err := artifact.Open(ctx, &artifact.Options{Paths: f.paths, Agents: f.state.Agents, Logger: log, Clock: f.clock, MaxBytes: 1024, TotalBytes: 4096})
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	copies, err := fileinput.Recover(f.paths, log, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = copies.Close() })
	f.files = fileinput.Target{Store: store, Copies: copies, Caps: harness.FileCapabilities{ToolFiles: true}}
	f.restartWith(nil)
	s, tk, agent := f.startedAgent("files", nil)
	f.turn(s, func() { f.ask(agent) })
	f.await(agents.EventState, toState(state.StateWaitingUser))
	const image = "\x89PNG\r\n\x1a\n"
	upload := &artifact.Upload{Title: "../../bad", Body: strings.NewReader(image), Size: int64(len(image))}
	rev, err := store.Add(ctx, agent, upload)
	require.NoError(t, err)
	upload.Body = strings.NewReader("new")
	upload.Size = 3
	later, err := store.Add(ctx, agent, upload)
	require.NoError(t, err)
	req := &state.UserMessage{RequestID: "feedback", Agent: agent.Agent, Body: "See the mock-up.", Files: []harness.FileRef{{RevisionID: rev.ID, Ticket: "another"}}}
	_, err = f.mgr.SendMessage(ctx, user, req)
	require.ErrorIs(t, err, artifact.ErrMissing)
	req.Files[0].Ticket = string(tk.ID)
	id, err := f.mgr.SendMessage(ctx, user, req)
	require.NoError(t, err)
	got := f.user(s)
	require.Len(t, got.Files, 1)
	assert.Contains(t, got.Text, "See the mock-up.", "the message, with its files after it")
	assert.NotContains(t, got.Text, "../../bad")
	path := got.Files[0].Path
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, image, string(data))
	f.turn(s, nil)
	f.await(agents.EventState, toState(state.StateWaitingUser))
	f.files.Caps.NativeImages = true
	f.restartWith(nil)
	_ = f.session()
	retry, err := f.mgr.SendMessage(ctx, user, req)
	require.NoError(t, err)
	require.Equal(t, id, retry)
	req.Files[0].RevisionID = later.ID
	_, err = f.mgr.SendMessage(ctx, user, req)
	require.ErrorIs(t, err, state.ErrConflict)
	_, err = f.moveTo(tk.ID, "codex")
	require.NoError(t, err)
	_, kick := f.awaitMoved(agent.Agent, tk.ID, "codex")
	assert.NoFileExists(t, path)
	require.Len(t, kick.Files, 1)
	assert.Equal(t, rev.ID, kick.Files[0].RevisionID)
	assert.Equal(t, image, string(kick.Files[0].Data))
}
