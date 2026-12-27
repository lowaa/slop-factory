package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-review/internal/bench"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=test", "-c", "user.email=test@example.invalid"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoErrorf(t, err, "git %v: %s", args, out)
	return strings.TrimSpace(string(out))
}

// writeCase makes a source repository and a case.json over its two commits.
func writeCase(t *testing.T) (repo, casePath string) {
	t.Helper()
	repo = t.TempDir()
	git(t, repo, "init", "--quiet", "--initial-branch=main")
	var commits []string
	for _, content := range []string{"one\n", "two\n"} {
		require.NoError(t, os.WriteFile(filepath.Join(repo, "a.txt"), []byte(content), 0o600))
		git(t, repo, "add", "--all")
		git(t, repo, "commit", "--quiet", "-m", "change")
		commits = append(commits, git(t, repo, "rev-parse", "HEAD"))
	}
	raw, err := json.Marshal(bench.Case{
		Name: "case", Base: commits[0], Head: commits[1],
		Bugs: []bench.Bug{{ID: "b1", Locations: []bench.Location{{File: "a.txt", StartLine: 1, EndLine: 1}}}},
	})
	require.NoError(t, err)
	casePath = filepath.Join(t.TempDir(), "case.json")
	require.NoError(t, os.WriteFile(casePath, raw, 0o600))
	return repo, casePath
}

// The reviewer must get a SIGTERM, not a SIGKILL: only then can it stop the
// model CLI it started, which is in a process group of its own.
func TestRun_ASignalStopsTheReviewer(t *testing.T) {
	repo, casePath := writeCase(t)
	dir := t.TempDir()
	started, stopped := filepath.Join(dir, "started"), filepath.Join(dir, "stopped")
	require.NoError(t, syscall.Mkfifo(started, 0o600))
	// Open both ways, which never waits: on macOS a reader asleep in its open
	// can miss a writer that opens and closes, and wait for ever.
	fifo, err := os.OpenFile(started, os.O_RDWR, 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = fifo.Close() })
	t.Setenv("STARTED", started)
	t.Setenv("STOPPED", stopped)
	bin := filepath.Join(dir, "reviewer")
	require.NoError(t, os.WriteFile(bin, []byte(`#!/bin/bash
sleep 60 > /dev/null 2>&1 &
trap 'kill $!; echo stopped >> "$STOPPED"; exit 1' TERM
echo started > "$STARTED"
wait
`), 0o700))
	// Keeps a signal run doesn't handle from killing the test binary.
	survive := make(chan os.Signal, 1)
	signal.Notify(survive, syscall.SIGTERM)
	t.Cleanup(func() { signal.Stop(survive) })

	var stdout, stderr bytes.Buffer
	done := make(chan error, 1)
	go func() {
		done <- run([]string{"--case=" + casePath, "--source-repo=" + repo, "--slop-review-bin=" + bin, "--runs=2"}, &stdout, &stderr)
	}()
	reviewing := make(chan error, 1)
	go func() {
		_, err := bufio.NewReader(fifo).ReadString('\n')
		reviewing <- err
	}()
	select {
	case err := <-reviewing:
		require.NoError(t, err)
	case err := <-done:
		t.Fatalf("the benchmark ended before its reviewer started: %v", err)
	}
	require.NoError(t, syscall.Kill(os.Getpid(), syscall.SIGTERM))

	select {
	case err := <-done:
		require.ErrorContains(t, err, "interrupted")
	case <-time.After(10 * time.Second):
		t.Fatal("the benchmark did not stop on the signal")
	}
	assert.Empty(t, stdout.String())
	got, err := os.ReadFile(stopped)
	require.NoError(t, err, "the reviewer never saw the signal")
	assert.Equal(t, "stopped\n", string(got))
}
