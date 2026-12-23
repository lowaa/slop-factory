// Package registry is the one table of the harnesses this build knows. Each
// harness package describes itself once, in a Descriptor, and registers it
// (package builtin registers this build's); config, agentspec, doctor,
// setup, the daemon and the merge guard's hooks read the registry rather
// than keeping lists of their own, so a new harness is one descriptor.
//
// It imports no harness package, so the leaf packages that read it (config)
// don't take on the harnesses' dependencies: a binary links the harnesses
// in by importing builtin.
package registry

import (
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/agentproc"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/rpchost"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/tuidriver"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/versions"
)

// Descriptor is everything slop-bot knows of one harness outside its
// adapter's own code.
type Descriptor struct {
	// Name is the harness, as the config and tickets spell it.
	Name string
	// Drivers are the ways this build runs it, the first being the
	// default.
	Drivers []*Driver
	// Efforts are the effort (or thinking) levels its CLI accepts. Nil
	// leaves them unchecked: Codex's are per model, and a bad one surfaces
	// as its own error.
	Efforts []string
	// DefaultModel is the model an agent runs on when neither its ticket
	// nor the config names one; "" leaves it to the harness.
	DefaultModel string
	// Binary is its executable, looked up on PATH.
	Binary string
	// Install says how to install Binary, per OS.
	Install Install
	// Tested is the version range slop-bot is tested against: doctor and a
	// driver's handshake warn outside it.
	Tested versions.Range
	// APIKeyVars are the variables that switch it from the user's
	// subscription login to per-token API billing. Every harness's are kept
	// from every agent; api_key_opt_in lets a harness's own through, and
	// no other's.
	APIKeyVars []string
	// ShellTools are the names it gives its shell tool, compared without
	// case.
	ShellTools []string
	// MCP reads its name for an MCP server's tool (nil: it has none).
	MCP harness.MCPNaming
	// SessionPrefix starts the names of its sessions on slop-bot's tmux
	// server, for a harness whose sessions live there ("" for none).
	SessionPrefix string
	// Briefing names the channel the briefing reaches the model through,
	// for the docs and doctor: a flag, a file, a protocol field.
	Briefing string
	// NoPermissionPrompts means it can't run restricted: a config that
	// turns permissive off is refused rather than promise what it can't.
	NoPermissionPrompts bool
	// Probe is doctor's check of its sign-in and model, spending no model
	// tokens.
	Probe Probe
}

// Install is how to install a harness's binary, per OS.
type Install struct {
	Linux, Darwin string
}

// Driver is one way of running a harness.
type Driver struct {
	Name string
	// TUI means it runs under the tui driver: in slop-bot's tmux server,
	// with Deps.TUI.
	TUI bool
	// Build makes the implementation.
	Build func(*Deps) harness.AIHarness
	// Profile is the TUI driver's profile, for `slop-bot hook tui` to answer
	// a hook itself when the daemon can't (tuidriver.Profile.Offline).
	Profile func() *tuidriver.Profile
}

// Deps are what an implementation is built with.
type Deps struct {
	Logger *slog.Logger
	Clock  clock.Clock
	// ClientVersion is this build's version, for the harnesses that are told
	// their client's.
	ClientVersion string
	// PreToolHook is `slop-bot hook pre-tool`, for the harnesses that run
	// the merge guard from a hook of their own.
	PreToolHook []string
	// TUI is the tui driver's kit; nil without tmux, when no TUI driver is
	// built.
	TUI *tuidriver.Sessions
	// RPC hosts the programmatic harnesses' processes in slop-bot's tmux
	// server; nil without tmux, when they run as the daemon's children.
	RPC *rpchost.Host
	// Gate is the merge guard, for the harnesses that ask it in-process.
	Gate harness.ToolGate
}

// Registry is a set of descriptors, in the order they were registered.
type Registry struct {
	mu   sync.RWMutex
	all  []*Descriptor
	byID map[string]*Descriptor
}

// New returns an empty Registry.
func New() *Registry { return &Registry{byID: map[string]*Descriptor{}} }

// Register adds d. A descriptor without a name or a driver, or a name
// already registered, is a programming error, and panics.
func (r *Registry) Register(d *Descriptor) {
	if d.Name == "" || len(d.Drivers) == 0 {
		panic(fmt.Sprintf("registry: harness %q has no name or no driver", d.Name))
	}
	for _, dr := range d.Drivers {
		if dr.Name == "" || dr.Build == nil || (dr.TUI && dr.Profile == nil) {
			panic(fmt.Sprintf("registry: %s's driver %q is incomplete", d.Name, dr.Name))
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.byID[d.Name]; dup {
		panic("registry: harness " + d.Name + " registered twice")
	}
	r.all = append(r.all, d)
	r.byID[d.Name] = d
}

// All are the descriptors, in registration order. It is empty in a binary
// that never imported builtin, whose config then names no harness it knows.
func (r *Registry) All() []*Descriptor {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return slices.Clone(r.all)
}

// Lookup is the named harness's descriptor.
func (r *Registry) Lookup(name string) (*Descriptor, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	d, ok := r.byID[name]
	return d, ok
}

// Names are the harnesses' names, in registration order.
func (r *Registry) Names() []string {
	all := r.All()
	out := make([]string, len(all))
	for i, d := range all {
		out[i] = d.Name
	}
	return out
}

// Default is the harness a config without default_harness runs on: the
// first registered, or nil.
func (r *Registry) Default() *Descriptor {
	if all := r.All(); len(all) > 0 {
		return all[0]
	}
	return nil
}

// Driver is the named harness's driver, if this build has it.
func (r *Registry) Driver(name, driver string) (*Driver, bool) {
	d, ok := r.Lookup(name)
	if !ok {
		return nil, false
	}
	return d.Driver(driver)
}

// Implemented reports whether this build runs the harness under the driver.
func (r *Registry) Implemented(name, driver string) bool {
	_, ok := r.Driver(name, driver)
	return ok
}

// ForSession is the harness whose tmux sessions are named like session.
func (r *Registry) ForSession(session string) (*Descriptor, bool) {
	for _, d := range r.All() {
		if d.SessionPrefix != "" && strings.HasPrefix(session, d.SessionPrefix) {
			return d, true
		}
	}
	return nil, false
}

// APIKeyVars are every harness's API key variables: none reaches an agent
// that isn't its own harness's, opted in.
func (r *Registry) APIKeyVars() []string {
	var out []string
	for _, d := range r.All() {
		for _, v := range d.APIKeyVars {
			if !slices.Contains(out, v) {
				out = append(out, v)
			}
		}
	}
	return out
}

// APIKeys is which API keys reach an agent of d: none of any harness's,
// but d's own when its config opts in.
//
// d's own count as known even if d isn't registered here (an adapter's unit
// test, which links no other harness), so opting in still means something.
func (r *Registry) APIKeys(d *Descriptor, optIn bool) *agentproc.APIKeys {
	keys := &agentproc.APIKeys{Known: append(r.APIKeyVars(), d.APIKeyVars...)}
	if optIn {
		keys.Allowed = d.APIKeyVars
	}
	return keys
}

// AnyCall reads a tool call whose harness isn't known (a hook installed by
// an older slop-bot, which didn't name it) by every harness's rules: a
// shell tool of any of them is a shell, an MCP name in any of their forms
// an MCP call.
func (r *Registry) AnyCall(tool, command, cwd string) *harness.Call {
	all := r.All()
	for _, d := range all {
		if d.isShell(tool) {
			return d.Call(tool, command, cwd)
		}
	}
	for _, d := range all {
		if c := d.Call(tool, command, cwd); c.Kind == harness.CallMCP {
			return c
		}
	}
	return &harness.Call{Kind: harness.CallOther, Tool: tool, Cwd: cwd}
}

// Driver is d's named driver, if this build has it.
func (d *Descriptor) Driver(name string) (*Driver, bool) {
	for _, dr := range d.Drivers {
		if dr.Name == name {
			return dr, true
		}
	}
	return nil, false
}

// DefaultDriver is the driver a config that names none runs d under.
func (d *Descriptor) DefaultDriver() string { return d.Drivers[0].Name }

// DriverNames are d's drivers' names.
func (d *Descriptor) DriverNames() []string {
	out := make([]string, len(d.Drivers))
	for i, dr := range d.Drivers {
		out[i] = dr.Name
	}
	return out
}

// Call is a tool call as d names it, read into the guard's canonical form:
// one of its shell tools with its command line, one of its MCP tools by
// server and tool, or another tool.
func (d *Descriptor) Call(tool, command, cwd string) *harness.Call {
	if d.isShell(tool) {
		return &harness.Call{Kind: harness.CallShell, Tool: tool, Command: command, Cwd: cwd}
	}
	if d.MCP != nil {
		if server, name, ok := d.MCP(tool); ok {
			return &harness.Call{Kind: harness.CallMCP, Server: server, Tool: name, Cwd: cwd}
		}
	}
	return &harness.Call{Kind: harness.CallOther, Tool: tool, Cwd: cwd}
}

func (d *Descriptor) isShell(tool string) bool {
	return slices.ContainsFunc(d.ShellTools, func(s string) bool { return strings.EqualFold(s, tool) })
}

// Builtin is this build's registry: builtin registers into it.
var Builtin = New()
