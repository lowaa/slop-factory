package service

import (
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/slop-bot/internal/platform"
)

// ErrNoServiceManager means the per-user service manager didn't answer: no
// systemd user session, or no launchd GUI domain (a login over ssh only).
var ErrNoServiceManager = errors.New("service: the per-user service manager isn't reachable")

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
func ServicePaths(m Manager) (*paths.Paths, error) {
	env, err := m.ServiceEnv()
	if err != nil {
		return nil, err
	}
	return paths.Resolve(env)
}

// installedEnv is the environment the daemon under the service resolves
// its paths in: the variables its unit or plist sets.
func installedEnv(set *settings, goos platform.OS, env map[string]string) *paths.Env {
	return &paths.Env{
		Lookup: func(k string) (string, bool) { v, ok := env[k]; return v, ok },
		Home:   set.Home, UID: set.UID, RunUser: set.RunUser, OS: goos,
		// Only reached when the file carries no runtime dir: a unit
		// written by hand. Never "owned", so it reports rather than
		// guesses.
		Stat:        os.Stat,
		OwnedByUser: func(os.FileInfo) bool { return false },
	}
}

func (s *systemd) ServiceEnv() (*paths.Env, error) {
	raw, err := s.readUnit()
	if err != nil {
		return nil, err
	}
	env, err := parseSystemdEnv(raw)
	if err != nil {
		return nil, fmt.Errorf("service: %s: %w", s.UnitPath(), err)
	}
	// The unit leaves XDG_RUNTIME_DIR to systemd, which gives the service
	// logind's directory whatever this shell says.
	env["XDG_RUNTIME_DIR"] = filepath.Dir(s.ExpectedRuntimeDir())
	return installedEnv(s.set, platform.Linux, env), nil
}

func (s *systemd) ServiceBinary() (string, error) {
	raw, err := s.readUnit()
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		v, ok := strings.CutPrefix(strings.TrimSpace(line), "ExecStart=")
		if !ok {
			continue
		}
		// The executable is the first word, quoted as systemdExecPath
		// writes it.
		end := quotedEnd(v)
		if end < 0 {
			return "", fmt.Errorf("service: %s: ExecStart %s doesn't start with a quoted path", s.UnitPath(), v)
		}
		bin, err := systemdUnquote(v[:end+1])
		if err != nil {
			return "", fmt.Errorf("service: %s: %w", s.UnitPath(), err)
		}
		return strings.ReplaceAll(bin, "%%", "%"), nil
	}
	return "", fmt.Errorf("service: %s has no ExecStart", s.UnitPath())
}

// quotedEnd is the index of the quote closing the double-quoted string v
// starts with, or -1.
func quotedEnd(v string) int {
	if v == "" || v[0] != '"' {
		return -1
	}
	for i := 1; i < len(v); i++ {
		switch v[i] {
		case '\\':
			i++
		case '"':
			return i
		}
	}
	return -1
}

func (s *systemd) readUnit() ([]byte, error) {
	if err := s.requireInstalled(); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(s.UnitPath())
	if err != nil {
		return nil, fmt.Errorf("service: reading %s: %w", s.UnitPath(), err)
	}
	return raw, nil
}

// parseSystemdEnv reads the Environment= lines back, undoing systemdEnv's
// quoting: it reads only what this package writes, not every form systemd
// accepts.
func parseSystemdEnv(raw []byte) (map[string]string, error) {
	env := map[string]string{}
	for _, line := range strings.Split(string(raw), "\n") {
		v, ok := strings.CutPrefix(strings.TrimSpace(line), "Environment=")
		if !ok {
			continue
		}
		assign, err := systemdUnquote(v)
		if err != nil {
			return nil, err
		}
		name, value, ok := strings.Cut(strings.ReplaceAll(assign, "%%", "%"), "=")
		if !ok {
			return nil, fmt.Errorf("environment line %q has no =", line)
		}
		env[name] = value
	}
	return env, nil
}

func systemdUnquote(v string) (string, error) {
	if len(v) < 2 || v[0] != '"' || v[len(v)-1] != '"' {
		return "", fmt.Errorf("environment value %s isn't double-quoted", v)
	}
	var b strings.Builder
	in := v[1 : len(v)-1]
	for i := 0; i < len(in); i++ {
		if in[i] == '\\' && i+1 < len(in) {
			i++
		}
		b.WriteByte(in[i])
	}
	return b.String(), nil
}

func (l *launchd) ServiceEnv() (*paths.Env, error) {
	raw, err := l.readPlist()
	if err != nil {
		return nil, err
	}
	env, err := parsePlistEnv(raw)
	if err != nil {
		return nil, fmt.Errorf("service: %s: %w", l.UnitPath(), err)
	}
	return installedEnv(l.set, platform.Darwin, env), nil
}

func (l *launchd) ServiceBinary() (string, error) {
	raw, err := l.readPlist()
	if err != nil {
		return "", err
	}
	top, err := plistTop(raw)
	if err != nil {
		return "", fmt.Errorf("service: %s: %w", l.UnitPath(), err)
	}
	args := plistValue(top, "ProgramArguments")
	if args == nil || len(args.Nodes) == 0 || args.Nodes[0].XMLName.Local != "string" {
		return "", fmt.Errorf("service: %s has no ProgramArguments to run", l.UnitPath())
	}
	return args.Nodes[0].Text, nil
}

func (l *launchd) readPlist() ([]byte, error) {
	if err := requireFile(l.UnitPath()); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(l.UnitPath())
	if err != nil {
		return nil, fmt.Errorf("service: reading %s: %w", l.UnitPath(), err)
	}
	return raw, nil
}

// plistTop is the top-level dict's elements.
func plistTop(raw []byte) ([]plistNode, error) {
	var doc struct {
		Dict plistNode `xml:"dict"`
	}
	if err := xml.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	return doc.Dict.Nodes, nil
}

// plistValue is the element after key in a dict's elements, or nil.
func plistValue(dict []plistNode, key string) *plistNode {
	for i := 0; i+1 < len(dict); i++ {
		if dict[i].XMLName.Local == "key" && dict[i].Text == key {
			return &dict[i+1]
		}
	}
	return nil
}

// plistNode is any plist element, for walking the document generically.
type plistNode struct {
	XMLName xml.Name
	Text    string      `xml:",chardata"`
	Nodes   []plistNode `xml:",any"`
}

// parsePlistEnv reads the EnvironmentVariables dict: the <key>/<string>
// pairs of the dict that follows that key in the top-level dict.
func parsePlistEnv(raw []byte) (map[string]string, error) {
	top, err := plistTop(raw)
	if err != nil {
		return nil, err
	}
	env := map[string]string{}
	dict := plistValue(top, "EnvironmentVariables")
	if dict == nil {
		return env, nil
	}
	vars := dict.Nodes
	for j := 0; j+1 < len(vars); j += 2 {
		if vars[j].XMLName.Local != "key" || vars[j+1].XMLName.Local != "string" {
			return nil, errors.New("EnvironmentVariables isn't key/string pairs")
		}
		env[vars[j].Text] = vars[j+1].Text
	}
	return env, nil
}
