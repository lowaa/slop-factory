package fileinput

import (
	"crypto/sha256"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/artifact"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths/pathstest"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/state/statetest"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

func TestDeliveryRechecksScopeWithoutCheckout(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	p := pathstest.Linux(t, t.TempDir(), "/run/test")
	log := slog.New(slog.DiscardHandler)
	statetest.SeedState(t, p.StateDB())
	db, err := state.Open(ctx, &state.Options{Path: p.StateDB(), Logger: log, Clock: clock.Real{}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	dir := t.TempDir()
	agent := ident.AgentPrincipal("writer", "ticket")
	_, err = db.Agents.Create(ctx, &state.NewAgent{ID: agent.Agent, Ticket: agent.Ticket, TokenHash: strings.Repeat("a", 64),
		Harness: "fake", Driver: "rpc", Pool: state.PoolNormal, State: state.StateStarting,
		Worktrees: []state.Worktree{{Repo: "demo", Path: dir, Primary: true, Branch: "work"}}})
	require.NoError(t, err)
	store, err := artifact.Open(ctx, &artifact.Options{Paths: p, Agents: db.Agents, Clock: clock.Real{}, Logger: log, MaxBytes: 512, TotalBytes: 1024})
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	const data = "\x89PNG\r\n\x1a\n"
	rev, err := store.Add(ctx, agent, &artifact.Upload{Title: filepath.Join(dir, "not-a-file"), Size: int64(len(data)), Body: strings.NewReader(data)})
	require.NoError(t, err)
	target := Target{Store: store, Repo: "demo", Caps: harness.FileCapabilities{NativeImages: true}}
	refs, err := target.Plan(ctx, []harness.FileRef{{RevisionID: rev.ID, Ticket: rev.Ticket}})
	require.NoError(t, err)
	require.NoError(t, os.Remove(dir))
	msg := &harness.Message{Text: "inspect /etc/example"}
	target.Repo = "elsewhere"
	require.ErrorIs(t, target.Add(ctx, msg, refs), artifact.ErrMissing)
	target.Repo, target.Ticket = "", "another"
	require.ErrorIs(t, target.Add(ctx, msg, refs), artifact.ErrMissing)
	target.AddContext(ctx, msg, refs)
	assert.Empty(t, msg.Files)
	assert.Contains(t, msg.Text, "unavailable")
	target.Ticket = rev.Ticket
	require.NoError(t, target.Add(ctx, msg, refs))
	require.Len(t, msg.Files, 1)
	assert.Equal(t, data, string(msg.Files[0].Data))
	assert.NotContains(t, msg.Text, dir)
	for _, ref := range []harness.FileRef{{RevisionID: rev.ID}, {RevisionID: uuid.NewString()}, {RevisionID: p.StateDB()}} {
		require.Error(t, target.Add(ctx, msg, []harness.FileRef{ref}))
	}
	_, err = target.Plan(ctx, make([]harness.FileRef, Limit+1))
	require.ErrorIs(t, err, artifact.ErrInvalid)
	assert.Equal(t, harness.Unsupported, target.route("image/png", maxImage+1))
}

func TestCopiesSurviveOnlyTheirOwner(t *testing.T) {
	t.Parallel()
	p := pathstest.Linux(t, t.TempDir(), "/run/test")
	log := slog.New(slog.DiscardHandler)
	copies, err := Recover(p, log, nil)
	require.NoError(t, err)
	rev := &artifact.Revision{ID: uuid.NewString(), Size: 4, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("file")))}
	stage := func(owner string) string {
		path, err := copies.stage(owner, strings.NewReader("file"), rev)
		require.NoError(t, err)
		return path
	}
	live, expired := stage("worker"), stage("chat-1")
	require.NotEqual(t, live, expired)
	require.NoError(t, os.Remove(live))
	require.NoError(t, os.Symlink(expired, live))
	assert.Equal(t, live, stage("worker"))
	info, err := os.Lstat(live)
	require.NoError(t, err)
	assert.True(t, info.Mode().IsRegular())
	_, err = copies.stage("worker", strings.NewReader("oops"), rev)
	require.ErrorIs(t, err, artifact.ErrMissing)
	require.Error(t, copyVerified(io.Discard, strings.NewReader("short"), rev))
	partial := live + "." + uuid.NewString()
	require.NoError(t, os.WriteFile(partial, []byte("partial"), 0400))
	require.NoError(t, copies.Close())
	copies, err = Recover(p, log, []*state.Agent{{ID: "worker"}})
	require.NoError(t, err)
	assert.NoFileExists(t, expired)
	assert.NoFileExists(t, partial)
	assert.FileExists(t, live)
	copies.Release("worker")
	assert.NoDirExists(t, filepath.Dir(live))
	require.NoError(t, copies.Close())
	require.NoError(t, os.Remove(copies.root.Name()))
	require.NoError(t, os.Symlink(t.TempDir(), copies.root.Name()))
	_, err = Recover(p, log, nil)
	require.Error(t, err)
}
