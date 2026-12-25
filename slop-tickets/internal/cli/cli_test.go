package cli_test

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-tickets/internal/cli"
	"github.com/lowaa/slop-factory/ticketing/client"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/local"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

var user = ident.UserPrincipal()

// run is a command's output, and what it said beside it.
func run(t *testing.T, args ...string) (out, said string, err error) {
	t.Helper()
	c := cli.New(nil)
	var o, e bytes.Buffer
	c.SetOut(&o)
	c.SetErr(&e)
	c.SetArgs(args)
	err = c.ExecuteContext(t.Context())
	return o.String(), e.String(), err
}

func must(t *testing.T, args ...string) string {
	t.Helper()
	out, _, err := run(t, args...)
	require.NoError(t, err, args)
	return out
}

// lines passes on a server's log, a line a write.
type lines chan string

func (l lines) Write(b []byte) (int, error) {
	select {
	case l <- string(b):
	default: // nobody reads past the first few
	}
	return len(b), nil
}

var addressIn = regexp.MustCompile(`address=(\S+)`)

// serve runs the server on a free port until stop.
func serve(t *testing.T, db string) (address string, stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	log := make(lines, 64)
	c := cli.New(nil)
	c.SetErr(log)
	c.SetArgs([]string{"serve", "--db", db, "--listen", "127.0.0.1:0"})
	done := make(chan error, 1)
	go func() { done <- c.ExecuteContext(ctx) }()
	stopped := false
	stop = func() {
		if !stopped {
			stopped = true
			cancel()
			require.NoError(t, <-done)
		}
	}
	t.Cleanup(stop)
	for {
		select {
		case l := <-log:
			if m := addressIn.FindStringSubmatch(l); m != nil {
				return m[1], stop
			}
		case err := <-done:
			stopped = true
			require.FailNow(t, "the server ended", "%v", err)
		}
	}
}

func remote(t *testing.T, address, token string) *client.Client {
	t.Helper()
	c, err := client.New(&client.Options{
		URL: "http://" + address, Token: func() (string, error) { return strings.TrimSpace(token), nil },
		Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// The whole of an operator's work: set up, back up, lose the machine,
// restore.
func TestAServersLife(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := t.TempDir()
	db := filepath.Join(dir, "data", "tickets.db")
	address, stop := serve(t, db)
	assert.Equal(t, "ok\n", must(t, "health", "--listen", address))

	secret, said, err := run(t, "token", "create", "--db", db, "--user", "aaron", "--machine", "m1", "--name", "den")
	require.NoError(t, err)
	assert.Contains(t, said, "for aaron on den")
	assert.NotContains(t, said, strings.TrimSpace(secret), "only standard output has it")
	c := remote(t, address, secret)
	tk, err := c.Create(ctx, user, &tickets.NewTicket{Title: "a\x1b[2Jb"})
	require.NoError(t, err)
	_, err = c.Claim(ctx, user, tk.ID, &tickets.Machine{ID: "m1", Provides: []string{"host:den"}})
	require.NoError(t, err)
	list := must(t, "token", "list", "--db", db)
	assert.Regexp(t, `1 +aaron +den +m1 .* live +never followed`, list)
	assert.NotContains(t, list, strings.TrimSpace(secret))
	assert.Regexp(t, `1 +preparing +den +m1 +a \[2Jb`, must(t, "claim", "list", "--db", db), "without what a terminal would obey")

	backup := filepath.Join(dir, "backup.db")
	must(t, "backup", "--db", db, backup)
	_, err = c.Create(ctx, user, &tickets.NewTicket{Title: "after the backup"})
	require.NoError(t, err)
	_, _, err = run(t, "restore", "--db", db, backup)
	require.ErrorIs(t, err, local.ErrInUse)
	_, _, err = run(t, "serve", "--db", db, "--listen", "127.0.0.1:0")
	require.ErrorIs(t, err, local.ErrInUse)

	// The machine died: its claim goes only by hand, and only by its name.
	_, _, err = run(t, "claim", "release", "--db", db, "--machine", "m2", "1")
	require.ErrorIs(t, err, tickets.ErrClaimed)
	assert.Equal(t, "released ticket 1\nticket 2 has no claim\n", must(t, "claim", "release", "--db", db, "--machine", "m1", "1", "2"))
	must(t, "token", "revoke", "--db", db, "1")
	_, err = c.Get(ctx, "1")
	require.Error(t, err, "the running server heard of it")
	assert.Contains(t, must(t, "token", "list", "--db", db), "revoked ")

	stop()
	_, _, err = run(t, "health", "--listen", address)
	require.ErrorContains(t, err, "no server at")
	assert.Contains(t, must(t, "restore", "--db", db, backup), "the database that was there is now "+db+".before-restore-")
	address, _ = serve(t, db)
	_, err = remote(t, address, secret).Get(ctx, "1")
	require.Error(t, err, "revoked it stays")
	c = remote(t, address, must(t, "token", "create", "--db", db, "--user", "aaron", "--machine", "m1"))
	page, err := c.List(ctx, nil)
	require.NoError(t, err)
	require.Len(t, page.Tickets, 1)
	assert.Equal(t, ident.MachineID("m1"), page.Tickets[0].ClaimedBy)
}

func TestRefusals(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	db := filepath.Join(dir, "tickets.db")
	missing := [][]string{
		{"token", "list"}, {"token", "create", "--user", "a", "--machine", "m"}, {"token", "revoke", "1"},
		{"claim", "list"}, {"claim", "release", "--machine", "m", "1"}, {"backup", filepath.Join(dir, "b")},
	}
	for _, args := range missing {
		_, _, err := run(t, append(args, "--db", db)...)
		require.Error(t, err, args)
		require.NoFileExists(t, db, "%s made one", args)
	}
	for _, listen := range []string{"0.0.0.0:0", "192.168.1.2:0"} {
		_, _, err := run(t, "serve", "--db", db, "--listen", listen)
		require.ErrorContains(t, err, "refusing to listen")
		require.NoFileExists(t, db)
	}
	text := filepath.Join(dir, "text")
	require.NoError(t, os.WriteFile(text, []byte("not a database, for all that it is a file"), 0o600))
	for _, args := range [][]string{
		{"serve", "--db", text, "--listen", "127.0.0.1:0"},
		{"serve", "--db", filepath.Join(text, "x")},
		{"token", "list", "--db", text},
		{"restore", "--db", db, text},
		{"health", "--listen", "%zz"},
	} {
		_, _, err := run(t, args...)
		require.Error(t, err, args)
	}

	_, stop := serve(t, db)
	stop()
	_, _, err := run(t, "token", "revoke", "--db", db, "one")
	require.ErrorContains(t, err, "isn't a token's id")
	_, _, err = run(t, "token", "revoke", "--db", db, "7")
	require.ErrorIs(t, err, local.ErrNoToken)
	_, _, err = run(t, "token", "create", "--db", db, "--user", "", "--machine", "m1")
	require.ErrorIs(t, err, tickets.ErrInvalid)
	_, _, err = run(t, "claim", "release", "--db", db, "--machine", "m1", "7")
	require.ErrorIs(t, err, tickets.ErrNotFound)
}

func TestHealthTellsASickServer(t *testing.T) {
	t.Parallel()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "the database can't be read", http.StatusServiceUnavailable)
	}))
	t.Cleanup(s.Close)
	_, _, err := run(t, "health", "--listen", strings.TrimPrefix(s.URL, "http://"))
	require.ErrorContains(t, err, "the database can't be read")
}

func TestTheDatabasesDefaultPlace(t *testing.T) { // not parallel: it sets the environment
	place := func() string { return cli.New(nil).PersistentFlags().Lookup("db").DefValue }
	t.Setenv("SLOP_TICKETS_DB", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("HOME", "/h")
	assert.Equal(t, "/h/.local/share/slop-tickets/tickets.db", place())
	t.Setenv("XDG_DATA_HOME", "rel")
	assert.Equal(t, "/h/.local/share/slop-tickets/tickets.db", place())
	t.Setenv("XDG_DATA_HOME", "/x")
	assert.Equal(t, "/x/slop-tickets/tickets.db", place())
	t.Setenv("SLOP_TICKETS_DB", "/d.db")
	assert.Equal(t, "/d.db", place())
}
