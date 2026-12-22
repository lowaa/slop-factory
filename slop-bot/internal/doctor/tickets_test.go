package doctor_test

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/doctor"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/state/statetest"
	"github.com/lowaa/slop-factory/slop-bot/internal/tickets/ticketservertest"
)

func TestMain(m *testing.M) {
	code := m.Run()
	ticketservertest.Remove()
	os.Exit(code)
}

// machineID makes the fixture's machine id, as slop-bot's first start does.
func (f *fixture) machineID() string {
	f.t.Helper()
	path := f.opts.Paths.StateDB()
	require.NoError(f.t, os.MkdirAll(filepath.Dir(path), 0o700))
	statetest.SeedState(f.t, path)
	st, err := state.Open(f.t.Context(), &state.Options{Path: path, Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{}})
	require.NoError(f.t, err)
	id, err := st.Settings.MachineID(f.t.Context())
	require.NoError(f.t, err)
	require.NoError(f.t, st.Close())
	return string(id)
}

func TestTheTicketServerAndItsTokenAreChecked(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "linux")
	srv := ticketservertest.New(t)
	uses := func(url, tokenFile string) doctor.Result {
		t.Helper()
		f.config(fmt.Sprintf("user: ada\nhost: {name: den}\nticketing: {system: slop-tickets, url: %q, token_file: %q}\n", url, tokenFile))
		return f.result(f.run(), "tickets", "server")
	}
	missing := filepath.Join(f.home, "no-token")
	got := uses(srv.URL(), missing)
	assert.Equal(t, doctor.Warn, got.Level)
	assert.Contains(t, got.Fix, "start slop-bot once")

	machine := f.machineID()
	create := "slop-tickets token create --user ada --machine " + machine + " --name den"
	good, other := srv.TokenFile("ada", machine), srv.TokenFile("ada", "another-machine")
	got = uses(srv.URL(), good)
	assert.Equal(t, doctor.Pass, got.Level, got.Detail)

	for name, file := range map[string]string{"missing": missing, "another machine's": other} {
		got = uses(srv.URL(), file)
		assert.Equal(t, doctor.Fail, got.Level, name)
		assert.Contains(t, got.Fix, create, name)
	}
	srv.Run("token", "revoke", "1")
	got = uses(srv.URL(), good)
	assert.Equal(t, doctor.Fail, got.Level)
	assert.Contains(t, got.Fix, create)

	require.NoError(t, os.Chmod(other, 0o644)) // #nosec G302 -- what is refused
	got = uses(srv.URL(), other)
	assert.Equal(t, doctor.Fail, got.Level)
	assert.Contains(t, got.Fix, "chmod 600")
	require.NoError(t, os.Chmod(other, 0o600))

	srv.Stop()
	got = uses(srv.URL(), other)
	assert.Equal(t, doctor.Fail, got.Level)
	assert.Contains(t, got.Fix, "check that slop-tickets runs there")

	got = uses("http://203.0.113.1:1", other)
	assert.Equal(t, doctor.Fail, got.Level)
	assert.Contains(t, got.Fix, "correct ticketing.url", "a token isn't sent in the clear to anywhere")

	require.NoError(t, os.WriteFile(f.opts.Paths.StateDB(), []byte("not a database, and longer than its header would be"), 0o600))
	got = uses(srv.URL(), other)
	assert.Equal(t, doctor.Fail, got.Level)
	assert.Contains(t, got.Detail, "reading the machine id")

	f.opts.InDaemon = true
	for _, r := range f.run().Results {
		assert.NotEqual(t, "tickets", r.Group, "the daemon says so itself")
	}
}
