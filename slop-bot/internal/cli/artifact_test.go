package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
)

func TestArtifactAfterCleanupAndRestart(t *testing.T) {
	t.Parallel()
	home := realTempDir(t)
	repo, ws := filepath.Join(home, "repo"), filepath.Join(home, "ws")
	gitRepo(t, repo)
	e := newE2EWithConfig(t, "user: ada\nharnesses: {claude-code: {}}\nworkspace_dir: "+ws+"\nrepos: [{name: app, path: "+repo+"}]\n")
	s, tk := e.started("--repo", "app")
	wt := filepath.Join(ws, "t"+tk.ID+"-app")
	source := filepath.Join(wt, "binary.dat")
	data := bytes.Repeat([]byte{0, 1, 0xff, 0x80, 10}, 300000)
	require.NoError(t, os.WriteFile(source, data, 0o600))
	const title = "test & output / Δ"
	add := []string{"artifact", "add", "--file", source, "--title", title, "--json"}
	var first, second api.Artifact
	require.NoError(t, jsonDecode(e.agent(s, add...).Stdout, &first))
	require.NotEmpty(t, first.ID)
	assert.Equal(t, first.ID, first.Series)
	assert.Equal(t, int64(1), first.Revision)
	assert.Equal(t, title, first.Title)
	assert.Equal(t, tk.ID, first.Ticket)
	assert.Equal(t, "app", first.Repo)
	assert.NotEmpty(t, first.Agent)
	assert.False(t, first.CreatedAt.IsZero())
	assert.Equal(t, int64(len(data)), first.Size)
	sum := sha256.Sum256(data)
	assert.Equal(t, hex.EncodeToString(sum[:]), first.SHA256)
	require.NoError(t, os.WriteFile(source, nil, 0o600))
	require.NoError(t, jsonDecode(e.agent(s, append(add, "--repo", "app")...).Stdout, &second))
	assert.NotEqual(t, first.ID, second.ID)
	assert.Equal(t, first.Series, second.Series)
	assert.Equal(t, int64(2), second.Revision)
	assert.Contains(t, e.agent(s, "artifact", "show", first.ID).Stdout, first.ID)
	assert.Contains(t, e.agent(s, "artifact", "list", "--ticket", tk.ID).Stdout, second.ID)
	require.NoError(t, os.Remove(source))
	e.agent(s, "done", "--summary", "published")
	e.do(s, fake.CmdTurnEnd)
	e.await("agent.finished", nil)
	e.stop()
	require.NoDirExists(t, wt)
	startDaemon(t, e.h)
	var got []api.Artifact
	require.NoError(t, jsonDecode(e.h.ok(t, "artifact", "list", "--ticket", tk.ID, "--json"), &got))
	assert.Equal(t, []api.Artifact{first, second}, got)
	var shown api.Artifact
	require.NoError(t, jsonDecode(e.h.ok(t, "artifact", "show", first.ID, "-o", "json"), &shown))
	assert.Equal(t, first, shown)
	out := filepath.Join(home, "extracted")
	receipt := e.h.ok(t, "artifact", "get", first.ID, "--output", out, "--json")
	assert.JSONEq(t, `{"id":"`+first.ID+`","size":1500000,"sha256":"`+first.SHA256+`"}`, receipt)
	assert.Contains(t, e.h.ok(t, "artifact", "get", second.ID, "--output", out+".empty"), second.ID)
	assert.NotZero(t, e.h.run(t, "artifact", "get", second.ID, "--output", out))
	saved, err := os.ReadFile(out)
	require.NoError(t, err)
	assert.True(t, bytes.Equal(data, saved))
	info, err := os.Stat(out)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}

func TestArtifactWorkerScopeAndLimits(t *testing.T) {
	t.Parallel()
	e := newE2EWithConfig(t, "user: ada\nharnesses: {claude-code: {}}\nartifacts: {max_bytes: 4, total_bytes: 6}\n")
	s, tk := e.started()
	file := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(file, []byte("abcd"), 0o600))
	add := []string{"artifact", "add", "--file", file, "--title", "report"}
	assert.Equal(t, exitNoPerm, e.h.run(t, add...))
	assert.Equal(t, exitNoPerm, e.agentRun(s, append(add, "--repo", "other")...).Code)
	row := e.agent(s, add...).Stdout
	id := strings.Fields(row)[0]
	dst := file + ".out"
	assert.Equal(t, exitNoPerm, e.agentRun(s, "artifact", "get", id, "--output", dst).Code)
	assert.NoFileExists(t, dst)
	assert.Contains(t, e.agentRun(s, add...).Stderr, "quota")
	require.NoError(t, os.WriteFile(file, []byte("abcde"), 0o600))
	assert.Contains(t, e.agentRun(s, add...).Stderr, "size")
	other, tk2 := e.started()
	assert.Equal(t, exitNoPerm, e.agentRun(other, "artifact", "list", "--ticket", tk.ID).Code)
	assert.Equal(t, exitNoInput, e.agentRun(other, "artifact", "show", id).Code)
	assert.Equal(t, exitNoPerm, e.agentRun(other, "artifact", "get", id, "--output", dst).Code)
	assert.NoFileExists(t, dst)
	assert.JSONEq(t, "[]", e.h.ok(t, "artifact", "list", "--ticket", tk2.ID, "--json"))
	assert.Equal(t, row, e.h.ok(t, "artifact", "list", "--ticket", tk.ID))
}

func TestArtifactSafePaths(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dst := filepath.Join(dir, "link")
	target := filepath.Join(dir, "target")
	require.NoError(t, os.Symlink(target, dst))
	hash := sha256.Sum256([]byte("abc"))
	save := func(path, data string) error {
		return extractArtifact(path, &api.Download{Body: io.NopCloser(strings.NewReader(data)), Size: 3, SHA256: hex.EncodeToString(hash[:])})
	}
	assert.ErrorIs(t, save(dst, "abc"), os.ErrExist)
	assert.Error(t, save(target, "ab"))
	assert.Error(t, save(target, "abd"))
	assert.Error(t, save(dir+"/", "abc"))
	assert.Error(t, save(target+"/out", "abc"))
	assert.NoFileExists(t, target)
	files, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Len(t, files, 1)
	h := newHarness(t)
	assert.Equal(t, exitUsage, h.run(t, "artifact", "add", "--file", dir, "--title", "t"))
	assert.NotZero(t, h.run(t, "artifact", "add", "--file", dst, "--title", "t"))
	assert.Equal(t, exitUsage, h.run(t, "artifact", "show", ".."))
	assert.Equal(t, exitUsage, h.run(t, "artifact", "get"))
}

func TestArtifactOldDaemonAndAgentBriefing(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	fakeDaemon(t, h, &control.ServerOptions{Version: "older"}, func(*control.Server) {})
	assert.Equal(t, exitProtocol, h.run(t, "artifact", "list", "--ticket", "1"))
	assert.Contains(t, h.err.String(), "restart")
	ref := AgentReference((&app{deps: h.deps}).root())
	assert.Contains(t, ref.All, "artifact add --file")
	assert.Contains(t, ref.WithoutDebtAdd, "artifact show")
	assert.NotContains(t, ref.All, "artifact get")
}
