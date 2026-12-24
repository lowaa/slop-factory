package config

import (
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

// The keys a reload (`slop-bot config reload`) applies while the daemon
// runs. Every other key a reload finds changed waits for a restart.
const (
	KeyDefaultHarness = "default_harness"
	KeyHarnesses      = "harnesses"
	KeyRepos          = "repos"
	KeyRepoRoots      = "repo_roots"
	KeyDebtEnabled    = "debt.enabled"
	KeyDoctorRequire  = "doctor.require"
	KeyHost           = "host"
)

// LiveKeys are the keys a reload applies, in the order it reports them.
var LiveKeys = []string{KeyDefaultHarness, KeyHarnesses, KeyRepos, KeyRepoRoots, KeyDebtEnabled, KeyDoctorRequire, KeyHost,
	KeySafeLinkedDeletion, KeySafeGitHubDeletion, KeyWorkflowEnabled, KeyGitHubCommentAuthors}

// ErrInvalidReload is a reload whose result wouldn't validate: the new
// file's live keys against the settings that wait for a restart.
var ErrInvalidReload = errors.New("invalid config reload")

// ErrUnknownHarness is a default override naming a harness the config
// doesn't have.
var ErrUnknownHarness = errors.New("harness isn't configured")

// Change is one live key a reload changed.
type Change struct {
	// Key is a live key, or one entry of one: harnesses.<name>,
	// repos.<name>.
	Key string
	// What is "added", "removed" or "changed".
	What string
	// Old and New are the value's, for a key with one value
	// (default_harness, debt.enabled or host, by its labels).
	Old, New string
	// Harmless is a change to settings that nothing in use relies on, so
	// it is applied under agents too (Gone leaves it out).
	Harmless bool
}

// The Change.What values.
const (
	Added   = "added"
	Removed = "removed"
	Changed = "changed"
)

// Pending is a key whose new value waits for a restart.
type Pending struct {
	Key string
	// Running is the value in force; File is the file's.
	Running, File string
}

// Reload is what a reload of the file does to the config in force.
type Reload struct {
	// Running is the config to run on: the one in force, with the new
	// file's live keys.
	Running *Config
	// Applied are the changes to the live keys.
	Applied []Change
	// Pending are the changed keys that wait for a restart.
	Pending []Pending
}

// Gone are the entries of key (KeyHarnesses or KeyRepos) the reload
// removes or changes: what can't change under an agent using them.
func (r *Reload) Gone(key string) []string {
	var out []string
	for _, ch := range r.Applied {
		if name, ok := strings.CutPrefix(ch.Key, key+"."); ok && ch.What != Added && !ch.Harmless {
			out = append(out, name)
		}
	}
	return out
}

// Reload is next's live keys applied over c's file config. The other keys
// next changes are left as they run, and listed as pending. Running is
// validated as a whole, as Parse validates a file: next's repos must
// still suit the running workspace_dir.
func (c *Config) Reload(next *Config) (*Reload, error) {
	base := c.fileConfig()
	out := *base
	out.file, out.overrides, out.defaultOverride, out.switchOverrides = nil, nil, false, nil
	out.DefaultHarness = next.DefaultHarness
	out.Harnesses = next.Harnesses
	if base.Ticketing.System == TicketingGitHub && !reflect.DeepEqual(fixedRepos(base.Repos), fixedRepos(next.Repos)) {
		return nil, fmt.Errorf("%w: restart slop-bot to change GitHub ticket repositories", ErrInvalidReload)
	}
	out.Repos, out.RepoRoots = next.Repos, next.RepoRoots
	out.Debt = next.Debt
	out.Web.GitHubCommentAuthors = next.Web.GitHubCommentAuthors
	out.Doctor = next.Doctor
	out.Host = next.Host
	out.Ticketing.SafeLinkedTicketDeletion = next.Ticketing.SafeLinkedTicketDeletion
	out.Ticketing.SafeGitHubBackedTicketDeletion = next.Ticketing.SafeGitHubBackedTicketDeletion
	out.Workflow.Enabled = next.Workflow.Enabled
	out.set = map[string]bool{}
	for k := range base.set {
		if !isLive(k) {
			out.set[k] = true
		}
	}
	for k := range next.set {
		if isLive(k) {
			out.set[k] = true
		}
	}
	// A derived max_live follows the slots the reload leaves, as at load:
	// turning the workflow on brings its role pools into the slot total.
	if !out.set[KeyMaxLive] {
		out.Concurrency.MaxLive = out.derivedMaxLive()
	}
	if err := out.validate(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidReload, err)
	}
	if err := out.checkTriggerFiles(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidReload, err)
	}
	r := &Reload{Running: &out}
	if base.DefaultHarness != next.DefaultHarness {
		r.Applied = append(r.Applied, Change{Key: KeyDefaultHarness, What: Changed, Old: base.DefaultHarness, New: next.DefaultHarness})
	}
	r.Applied = append(r.Applied, diff(KeyHarnesses, base.Harnesses, next.Harnesses)...)
	r.Applied = append(r.Applied, repoChanges(withoutCommentAuthors(base.Repos), withoutCommentAuthors(next.Repos))...)
	if !slices.Equal(base.RepoRoots, next.RepoRoots) {
		r.Applied = append(r.Applied, Change{Key: KeyRepoRoots, What: Changed})
	}
	if *base.Debt.Enabled != *next.Debt.Enabled {
		r.Applied = append(r.Applied, Change{Key: KeyDebtEnabled, What: Changed,
			Old: strconv.FormatBool(*base.Debt.Enabled), New: strconv.FormatBool(*next.Debt.Enabled)})
	}
	if !slices.Equal(base.Doctor.Require, next.Doctor.Require) {
		r.Applied = append(r.Applied, Change{Key: KeyDoctorRequire, What: Changed})
	}
	if old, now := base.Host.Labels(), next.Host.Labels(); !slices.Equal(old, now) {
		r.Applied = append(r.Applied, Change{Key: KeyHost, What: Changed, Old: strings.Join(old, ", "), New: strings.Join(now, ", ")})
	}
	r.Applied = append(r.Applied, base.switchChanges(next)...)
	r.Applied = append(r.Applied, commentAuthorChanges(base, next)...)
	r.Pending = pending(base, next)
	return r, nil
}

// isLive reports whether a written key is under a live key.
func isLive(key string) bool {
	if strings.HasPrefix(key, "repos[") {
		return true
	}
	for _, k := range LiveKeys {
		if key == k || strings.HasPrefix(key, k+".") {
			return true
		}
	}
	return false
}

// repoChanges are the repos added, removed or changed, a change marked
// Harmless when it leaves what worktrees rely on as it was.
func repoChanges(old, next []Repo) []Change {
	out := diff(KeyRepos, repoMap(old), repoMap(next))
	was, now := repoMap(old), repoMap(next)
	for i := range out {
		name := strings.TrimPrefix(out[i].Key, KeyRepos+".")
		if out[i].What == Changed {
			o, n := was[name], now[name]
			out[i].Harmless = reflect.DeepEqual(o.fixed(), n.fixed())
		}
	}
	return out
}

// fixed is r without the settings nothing running relies on, neither its
// worktrees nor GitHub ticketing: watching GitHub only reads GitHub, into
// the user's inbox, whose GitHub words reach agents is read at each one,
// required checks are read at each check, and the workflow default is read
// only when a ticket is filed.
func (r Repo) fixed() Repo {
	r.WatchGitHub = false
	r.RequiredChecks = nil
	r.GitHubCommentAuthors = nil
	r.Workflow = RepoWorkflow{}
	return r
}

func fixedRepos(repos []Repo) []Repo {
	out := make([]Repo, len(repos))
	for i := range repos {
		out[i] = repos[i].fixed()
	}
	return out
}

func repoMap(repos []Repo) map[string]Repo {
	out := make(map[string]Repo, len(repos))
	for _, r := range repos {
		out[r.Name] = r
	}
	return out
}

// diff is each entry of key added, removed or changed from old to next,
// by name.
func diff[V any](key string, old, next map[string]V) []Change {
	names := slices.Sorted(maps.Keys(old))
	for n := range next {
		if _, ok := old[n]; !ok {
			names = append(names, n)
		}
	}
	slices.Sort(names)
	var out []Change
	for _, n := range names {
		o, inOld := old[n]
		x, inNext := next[n]
		switch {
		case !inOld:
			out = append(out, Change{Key: key + "." + n, What: Added})
		case !inNext:
			out = append(out, Change{Key: key + "." + n, What: Removed})
		case !reflect.DeepEqual(o, x):
			out = append(out, Change{Key: key + "." + n, What: Changed})
		}
	}
	return out
}

// pending is every effective setting, the live keys aside, whose value
// differs between the running file config and next.
func pending(running, next *Config) []Pending {
	was := map[string]string{}
	for _, s := range running.Effective() {
		was[s.Key] = s.Value
	}
	var out []Pending
	for _, s := range next.Effective() {
		if isLive(s.Key) || was[s.Key] == s.Value {
			continue
		}
		out = append(out, Pending{Key: s.Key, Running: was[s.Key], File: s.Value})
	}
	return out
}

// WithDefaultHarness is c with name as its default harness: the runtime
// override `slop-bot harness default` sets. name must be configured under
// harnesses. The result is a copy, whose Effective names default_harness's
// source as Override; FileDefaultHarness is still the file's.
func (c *Config) WithDefaultHarness(name string) (*Config, error) {
	if _, ok := c.Harnesses[name]; !ok {
		return nil, fmt.Errorf("%w: %q (configured: %s)", ErrUnknownHarness, name, strings.Join(slices.Sorted(maps.Keys(c.Harnesses)), ", "))
	}
	out := *c
	out.file = c.fileConfig()
	out.DefaultHarness = name
	out.defaultOverride = true
	return &out, nil
}

// FileDefaultHarness is the file's default_harness, whatever overrides it.
func (c *Config) FileDefaultHarness() string { return c.fileConfig().DefaultHarness }

// Current is c: a config read once is the one in force for whoever holds
// it. The daemon's live config (liveconfig.Live) answers it afresh.
func (c *Config) Current() *Config { return c }
