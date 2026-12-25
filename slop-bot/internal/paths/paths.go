// Package paths resolves where slop-bot keeps its files, following the XDG
// Base Directory spec on Linux and macOS alike. The daemon and the CLI both
// resolve through it, so they can't disagree about where the socket is.
package paths

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	servicekit "github.com/lowaa/go-service-kit"

	"github.com/lowaa/slop-factory/slop-bot/internal/platform"
)

// App is the directory name slop-bot uses under each base directory.
const App = "slop-bot"

// MaxSocketPath is the shortest sun_path limit slop-bot runs on: macOS
// allows 104 bytes including the terminating NUL (Linux allows 108).
const MaxSocketPath = 103

// Env is the environment the resolver reads, so tests needn't touch the real
// one.
type Env struct {
	// Lookup returns an environment variable and whether it is set.
	Lookup func(string) (string, bool)
	// Home is the user's home directory.
	Home string
	// UID is the user's numeric id, for the /run/user fallback.
	UID int
	// RunUser is logind's root of per-user runtime dirs: /run/user when
	// empty. Tests point it elsewhere, so they never write under the real
	// user's daemon.
	RunUser string
	// OS picks where the runtime dir falls back to.
	OS platform.OS
	// Stat checks a fallback runtime directory; os.Stat in production.
	Stat func(string) (os.FileInfo, error)
	// OwnedByUser reports whether info belongs to UID; set by the
	// platform-specific constructor.
	OwnedByUser func(os.FileInfo) bool
}

// LogindRoot is RunUser, or /run/user.
func (e *Env) LogindRoot() string {
	if e.RunUser != "" {
		return e.RunUser
	}
	return "/run/user"
}

// Source says where a resolved base directory came from, for `slop-bot
// paths` and the install summary.
type Source string

const (
	// FromEnv means the XDG variable was set.
	FromEnv Source = "env"
	// FromDefault means the spec's default was used.
	FromDefault Source = "default"
	// FromFallback means XDG_RUNTIME_DIR was unset and slop-bot chose one.
	FromFallback Source = "fallback"
)

// Dir is a resolved base directory and where it came from.
type Dir struct {
	Path   string
	Source Source
	// Var is the XDG variable it was resolved from.
	Var string
}

// Paths is every location slop-bot uses.
type Paths struct {
	Config  Dir
	Data    Dir
	State   Dir
	Cache   Dir
	Runtime Dir
	// Warnings are XDG variables set to something Resolve had to ignore:
	// `paths`, `doctor` and the daemon's log say so.
	Warnings []string
}

// Resolve works out every base directory from env.
func Resolve(env *Env) (*Paths, error) {
	if env.Home == "" {
		return nil, errors.New("paths: no home directory")
	}
	getenv := func(name string) string {
		v, _ := env.Lookup(name)
		return v
	}
	var warnings []string
	warn := func(name, ignored, path string) {
		warnings = append(warnings, fmt.Sprintf("%s is %q, a relative path, which the XDG spec says to ignore: "+
			"using %s; set it to an absolute path", name, ignored, path))
	}
	resolve := func(name, fallback string) servicekit.XDGDir {
		d := servicekit.ResolveXDG(name, getenv, fallback)
		if d.Ignored != "" {
			warn(name, d.Ignored, filepath.Join(d.Path, App))
		}
		return d
	}
	base := func(name, defaultRel string) Dir {
		d := resolve(name, filepath.Join(env.Home, defaultRel))
		source := FromDefault
		if d.FromEnv {
			source = FromEnv
		}
		return Dir{Path: filepath.Join(d.Path, App), Source: source, Var: name}
	}
	p := &Paths{
		Config: base("XDG_CONFIG_HOME", ".config"),
		Data:   base("XDG_DATA_HOME", filepath.Join(".local", "share")),
		State:  base("XDG_STATE_HOME", filepath.Join(".local", "state")),
		Cache:  base("XDG_CACHE_HOME", ".cache"),
	}
	const runtimeVar = "XDG_RUNTIME_DIR"
	rt := servicekit.ResolveXDG(runtimeVar, getenv, "")
	source := FromEnv
	if !rt.FromEnv {
		// Only fall back when the variable wasn't usable: the fallback
		// checks the filesystem, or tidies up a relative/empty value.
		fallback, err := runtimeFallback(env)
		if err != nil {
			return nil, err
		}
		rt.Path = fallback
		source = FromFallback
	}
	if rt.Ignored != "" {
		warn(runtimeVar, rt.Ignored, filepath.Join(rt.Path, App))
	}
	p.Runtime = Dir{Path: filepath.Join(rt.Path, App), Source: source, Var: runtimeVar}
	p.Warnings = warnings
	if n := len(p.Socket()); n > MaxSocketPath {
		return nil, fmt.Errorf("paths: socket path %s is %d bytes, over the %d-byte limit; "+
			"set XDG_RUNTIME_DIR to a shorter directory", p.Socket(), n, MaxSocketPath)
	}
	return p, nil
}

func runtimeFallback(env *Env) (string, error) {
	switch env.OS {
	case platform.Darwin:
		// Nothing sets XDG_RUNTIME_DIR on macOS. $TMPDIR is already
		// per-user and cleared across reboots, the lifetime the spec asks
		// for.
		if tmp, ok := env.Lookup("TMPDIR"); ok && filepath.IsAbs(tmp) {
			return tmp, nil
		}
		return "", errors.New("paths: neither XDG_RUNTIME_DIR nor TMPDIR is set")
	default:
		// logind's directory, when the variable was lost (su, some ssh
		// setups) but the directory is there and really the user's.
		run := filepath.Join(env.LogindRoot(), strconv.Itoa(env.UID))
		if info, err := env.Stat(run); err == nil && info.IsDir() &&
			info.Mode().Perm() == 0o700 && env.OwnedByUser(info) {
			return run, nil
		}
		return "", fmt.Errorf("paths: XDG_RUNTIME_DIR is unset and %s isn't a 0700 directory "+
			"owned by you; log in through a session that sets it, or export it", run)
	}
}

// ConfigFile is slop-bot-config.yaml.
func (p *Paths) ConfigFile() string { return filepath.Join(p.Config.Path, "slop-bot-config.yaml") }

// DefaultBriefing is where install writes the user's briefing stub.
func (p *Paths) DefaultBriefing() string { return filepath.Join(p.Config.Path, "briefing.md") }

// TicketsDB is local mode's ticket store: user data, so under XDG_DATA_HOME.
func (p *Paths) TicketsDB() string { return filepath.Join(p.Data.Path, "tickets.db") }

func (p *Paths) GitHubDB() string { return filepath.Join(p.Data.Path, "github.db") }

func (p *Paths) ConversationsDB() string { return filepath.Join(p.Data.Path, "conversations.db") }

// StateDB is slop-bot's operational state.
func (p *Paths) StateDB() string { return filepath.Join(p.State.Path, "state.db") }

// AgentDir holds one agent's rendered briefing and other per-agent files.
func (p *Paths) AgentDir(id string) string { return filepath.Join(p.State.Path, "agents", id) }

// TranscriptsDir holds transcripts retained after their ticket ends.
func (p *Paths) TranscriptsDir() string { return filepath.Join(p.State.Path, "transcripts") }

// LogDir holds the daemon's logs.
func (p *Paths) LogDir() string { return filepath.Join(p.State.Path, "logs") }

// Socket is the control socket the CLI talks to the daemon over.
func (p *Paths) Socket() string { return filepath.Join(p.Runtime.Path, "slop-bot.sock") }

// StopEndsAgents is a marker that, while it exists, has the daemon's next
// stop end the agents' sessions that would otherwise outlive it: `service
// stop` and `uninstall` write it, a restart doesn't.
func (p *Paths) StopEndsAgents() string { return filepath.Join(p.Runtime.Path, "stop-ends-agents") }

// LockFile stops a second daemon starting.
func (p *Paths) LockFile() string { return filepath.Join(p.Runtime.Path, "daemon.lock") }

func (p *Paths) ArtifactsDB() string { return filepath.Join(p.Data.Path, "artifacts.db") }
func (p *Paths) ObjectsDir() string  { return filepath.Join(p.Data.Path, "objects") }
