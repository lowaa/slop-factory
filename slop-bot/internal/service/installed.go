package service

import (
	"os"
	"path/filepath"

	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
)

// Mismatch is a location the CLI and the installed service resolve
// differently: the CLI then talks to a socket no daemon listens on, or
// reads files the daemon doesn't write.
type Mismatch struct {
	What    string
	CLI     string
	Service string
}

// Mismatches compares what this shell resolves with what the installed
// service does. The socket comes first: it is the one that breaks every
// client command.
func Mismatches(cli, svc *paths.Paths) []Mismatch {
	pairs := []Mismatch{
		{"control socket", cli.Socket(), svc.Socket()},
		{"config dir", cli.Config.Path, svc.Config.Path},
		{"data dir", cli.Data.Path, svc.Data.Path},
		{"state dir", cli.State.Path, svc.State.Path},
		{"cache dir", cli.Cache.Path, svc.Cache.Path},
	}
	var out []Mismatch
	for _, m := range pairs {
		if m.CLI != m.Service {
			out = append(out, m)
		}
	}
	return out
}

// ServicePaths is where the installed service's daemon keeps its files: the
// CLI compares it with its own to spot a shell whose XDG_* variables differ
// from the service's. A function rather than a Manager method: a method
// returning *paths.Paths would make deadcode count every Paths method as
// reachable through reflection.
func ServicePaths(m *Manager) (*paths.Paths, error) {
	env, err := m.ServiceEnv()
	if err != nil {
		return nil, err
	}
	return paths.Resolve(env)
}

// ServiceEnv is the environment the installed service's daemon resolves its
// paths in: the variables its unit or plist sets. ServicePaths resolves it.
func (m *Manager) ServiceEnv() (*paths.Env, error) {
	env, err := m.InstalledEnv()
	if err != nil {
		return nil, err
	}
	if m.set.OS.HasSystemd() {
		// The unit leaves XDG_RUNTIME_DIR to systemd, which gives the
		// service logind's directory whatever this shell says.
		env["XDG_RUNTIME_DIR"] = filepath.Dir(m.ExpectedRuntimeDir())
	}
	return &paths.Env{
		Lookup: func(k string) (string, bool) { v, ok := env[k]; return v, ok },
		Home:   m.set.Home, UID: m.set.UID, RunUser: m.set.RunUser, OS: m.set.OS,
		// Only reached when the file carries no runtime dir: a plist
		// written by hand. Never "owned", so it reports rather than
		// guesses.
		Stat:        os.Stat,
		OwnedByUser: func(os.FileInfo) bool { return false },
	}, nil
}
