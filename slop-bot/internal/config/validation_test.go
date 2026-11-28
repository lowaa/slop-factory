package config

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidationCatchesWhatWouldOnlyFailLater(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ yml, want string }{
		// "me" is how `ticket assign` names slop-bot's user, so it can't be
		// the user's id too.
		"user me":         {"user: me\n", `user: "me" is reserved`},
		"user with space": {"user: \"ada lovelace\"\n", `user: "ada lovelace": want no spaces`},
		"same repo twice": {"repos: [{name: a, path: /src/x}, {name: b, path: /src/x/}]\n", `repos[1].path: /src/x is also repos[0] (a)`},
		"workspace in a repo": {"workspace_dir: /src/x/ws\nrepos: [{name: a, path: /src/x}]\n",
			"workspace_dir: /src/x/ws is inside repos[0] (a)"},
		"workspace is a repo": {"workspace_dir: /src/x\nrepos: [{name: a, path: /src/x}]\n", "workspace_dir: /src/x is inside repos[0] (a)"},
		"bad log level":       {"log_level: loud\n", `log_level: "loud" isn't debug, info, warn or error`},
	} {
		_, err := parse(t, tc.yml)
		assert.ErrorContains(t, err, tc.want, name)
	}
	_, err := parse(t, "workspace_dir: /src/xy\nrepos: [{name: a, path: /src/x}]\n")
	assert.NoError(t, err, "a sibling sharing a prefix isn't inside")
}

func TestLogLevel(t *testing.T) {
	t.Parallel()
	c, err := parse(t, "")
	require.NoError(t, err)
	assert.Equal(t, DefaultLogLevel, c.LogLevel)
	c, err = parse(t, "log_level: debug\n")
	require.NoError(t, err)
	assert.Equal(t, "debug", c.LogLevel)
}

// The daemon checks the files the config names when it starts, so a
// missing briefing is found then, not at the first agent's spawn.
func TestCheckFilesFindsAMissingBriefing(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	c, err := Parse([]byte("briefing_path: b.md\n"), dir, dir)
	require.NoError(t, err, "parsing alone doesn't touch the disk: install writes the briefing after the config")
	assert.ErrorContains(t, c.CheckFiles(), "briefing_path: "+filepath.Join(dir, "b.md"))

	require.NoError(t, os.Mkdir(filepath.Join(dir, "b.md"), 0o700))
	assert.ErrorContains(t, c.CheckFiles(), "is a directory")

	c, err = Parse([]byte("briefing_path: c.md\n"), dir, dir)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "c.md"), []byte("hi"), 0o600))
	assert.NoError(t, c.CheckFiles())

	// A FIFO would pass a stat and then block the agent that reads it.
	fifo := filepath.Join(dir, "fifo.md")
	require.NoError(t, syscall.Mkfifo(fifo, 0o600))
	c, err = Parse([]byte("briefing_path: fifo.md\n"), dir, dir)
	require.NoError(t, err)
	assert.ErrorContains(t, c.CheckFiles(), "isn't a regular file")

	if os.Getuid() != 0 { // root reads a mode-0 file
		locked := filepath.Join(dir, "locked.md")
		require.NoError(t, os.WriteFile(locked, []byte("x"), 0o000))
		c, err = Parse([]byte("briefing_path: locked.md\n"), dir, dir)
		require.NoError(t, err)
		assert.ErrorContains(t, c.CheckFiles(), "permission denied")
	}

	c, err = Parse(nil, dir, dir)
	require.NoError(t, err)
	assert.NoError(t, c.CheckFiles(), "no briefing is none to check")
}

func TestExpandPath(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"~": "/home/u", "~/a/b": "/home/u/a/b", "/abs/../x": "/x", "rel/p": "/base/rel/p", "~user/x": "/base/~user/x",
	} {
		got, err := ExpandPath(in, "/base", "/home/u")
		require.NoError(t, err, in)
		assert.Equal(t, want, got, in)
	}
	_, err := ExpandPath("", "/base", "/home/u")
	assert.Error(t, err)
}
