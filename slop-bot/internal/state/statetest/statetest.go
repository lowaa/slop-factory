// Package statetest prepares slop-bot's databases for tests that open them
// through the daemon, or a store's own Open.
package statetest

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/local"
	"github.com/lowaa/slop-factory/ticketing/sqlitex/sqlitextest"
)

// Seed writes state.db and tickets.db at p already migrated, unless they are
// there. Under -race, migrating them from nothing takes a second or more of
// a busy machine's time, for every test that starts a daemon.
func Seed(t testing.TB, p *paths.Paths) {
	t.Helper()
	SeedState(t, p.StateDB())
	SeedTickets(t, p.TicketsDB())
}

// SeedState is Seed for a state.db alone, at path.
func SeedState(t testing.TB, path string) {
	t.Helper()
	seed(t, path, state.Migrations())
}

// SeedTickets is Seed for a tickets.db alone, at path.
func SeedTickets(t testing.TB, path string) {
	t.Helper()
	seed(t, path, local.Migrations())
}

func seed(t testing.TB, path string, migrations fs.FS) {
	t.Helper()
	if _, err := os.Stat(path); err == nil {
		return
	}
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	sqlitextest.Seed(t, path, migrations)
}

// MigrationsUpTo is state.db's migrations through version n: a database as
// an older slop-bot left it.
func MigrationsUpTo(t testing.TB, n int) fs.FS {
	t.Helper()
	all := state.Migrations()
	entries, err := fs.ReadDir(all, ".")
	require.NoError(t, err)
	out := fstest.MapFS{}
	for _, e := range entries {
		var v int
		// Whatever the width: dbtool create-migration writes six digits,
		// the older files have five.
		_, err := fmt.Sscanf(e.Name(), "%d_", &v)
		require.NoError(t, err)
		if v > n {
			continue
		}
		b, err := fs.ReadFile(all, e.Name())
		require.NoError(t, err)
		out[e.Name()] = &fstest.MapFile{Data: b}
	}
	return out
}
