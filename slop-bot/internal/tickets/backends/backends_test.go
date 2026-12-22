package backends

import (
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/slop-bot/internal/testexec"
	"github.com/lowaa/slop-factory/ticketing/local"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

var t0 = time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC)

func testOptions(t *testing.T, yml string) *Options {
	t.Helper()
	dir := t.TempDir()
	cfg, err := config.Parse([]byte(yml), dir, dir)
	require.NoError(t, err)
	return &Options{
		Config: cfg, Paths: &paths.Paths{Data: paths.Dir{Path: dir}},
		Logger: slog.New(slog.DiscardHandler), Clock: clock.NewFake(t0),
	}
}

func TestOpenLocal(t *testing.T) {
	t.Parallel()
	b, err := Open(t.Context(), testOptions(t, ""))
	require.NoError(t, err)
	t.Cleanup(func() { _ = b.Close() })
	assert.Equal(t, "local", b.CursorKey)
	assert.NotNil(t, b.Pruner, "its feed's log is on this machine")
	assert.NotNil(t, b.Completions)
	_, isLocal := b.System.(*local.System)
	assert.True(t, isLocal)
}

// The config refuses a system it doesn't know; one named there and not
// here is still refused, not opened as something else.
func TestOpenRefusesASystemItHasNoOpenerFor(t *testing.T) {
	t.Parallel()
	o := testOptions(t, "")
	o.Config.Ticketing.System = "jira"
	_, err := Open(t.Context(), o)
	require.ErrorIs(t, err, ErrUnavailable)
	assert.ErrorContains(t, err, `ticketing.system "jira": not available in this build`)
}

func TestOpenLocalFailsWhenItsStoreWont(t *testing.T) {
	t.Parallel()
	o := testOptions(t, "")
	notADir := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(notADir, nil, 0o600))
	o.Paths = &paths.Paths{Data: paths.Dir{Path: notADir}}
	_, err := Open(t.Context(), o)
	require.Error(t, err)
}

func TestOpenGitHub(t *testing.T) {
	o := testOptions(t, "ticketing: {system: github}\nrepos: [{name: app, path: /app, project: example/app}]")
	dir := t.TempDir()
	testexec.WriteScript(t, filepath.Join(dir, "gh"), `#!/bin/sh
[ "$*" = "api --hostname github.com --method GET user" ] || exit 1
echo '{"login":"Ada"}'
`)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	b, err := Open(t.Context(), o)
	require.NoError(t, err)
	assert.Equal(t, "github.com", b.CursorKey)
	assert.Equal(t, "ada", string(b.User))
	assert.NotNil(t, b.Pruner)
	assert.NotNil(t, b.Completions)
	require.NoError(t, b.Close())
	assert.FileExists(t, o.Paths.GitHubDB())
	assert.NoFileExists(t, o.Paths.TicketsDB())
	o.Config.User = "someone-else"
	_, err = Open(t.Context(), o)
	require.ErrorContains(t, err, "does not match")
}

// It opens with no server, which may be down when the daemon starts; its
// feed's log isn't this machine's to prune.
func TestOpenSlopTicketsNeedsNoServer(t *testing.T) {
	t.Parallel()
	o := testOptions(t, "ticketing: {system: slop-tickets, url: 'http://127.0.0.1:1', token_file: /no/such/token}")
	b, err := Open(t.Context(), o)
	require.NoError(t, err)
	t.Cleanup(func() { _ = b.Close() })
	assert.Equal(t, "slop-tickets", b.CursorKey)
	assert.Nil(t, b.Pruner)
	assert.NotNil(t, b.Completions)
	assert.Empty(t, b.User, "the config's user is its user")
	_, err = b.System.Get(t.Context(), "1")
	require.ErrorIs(t, err, tickets.ErrUnreachable)
}

func TestOpenSlopTicketsRefusesAnAddressThatIsntOne(t *testing.T) {
	t.Parallel()
	o := testOptions(t, "ticketing: {system: slop-tickets, url: 'http://127.0.0.1:1', token_file: /no/such/token}")
	o.Config.Ticketing.URL = "ftp://127.0.0.1"
	_, err := Open(t.Context(), o)
	require.ErrorContains(t, err, "ticketing.url")
}
