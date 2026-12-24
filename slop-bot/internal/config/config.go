// Package config loads and validates slop-bot-config.yaml. Every other
// package receives the parsed, defaulted Config; none reads the file itself.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/netip"
	"net/url"
	"os"
	osuser "os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/lowaa/slop-factory/harness/registry"
	"go.yaml.in/yaml/v3"

	"github.com/lowaa/slop-factory/slop-bot/internal/forge"
	"github.com/lowaa/slop-factory/slop-bot/internal/forge/forges"
	"github.com/lowaa/slop-factory/slop-bot/internal/logx"
)

// Config is slop-bot-config.yaml after defaults and validation.
type Config struct {
	// WorkspaceDir is where ticket worktrees are created.
	WorkspaceDir string `yaml:"workspace_dir"`
	// User is who slop-bot runs for: tickets assigned to this id are its
	// agents' to work. Blank means the OS user name.
	User string `yaml:"user"`
	// BriefingPath is the user's own briefing. Empty means none.
	BriefingPath       string `yaml:"briefing_path"`
	DefaultHarness     string `yaml:"default_harness"`
	AgentsMaySetUrgent *bool  `yaml:"agents_may_set_urgent"`
	// AutoMergeDefault lets this installation's user-filed tickets start with
	// AutoMerge on; children inherit it. Explicit per-ticket values still win.
	AutoMergeDefault bool                      `yaml:"auto_merge_default"`
	Ticketing        Ticketing                 `yaml:"ticketing"`
	Repos            []Repo                    `yaml:"repos"`
	RepoRoots        []string                  `yaml:"repo_roots"`
	Concurrency      Concurrency               `yaml:"concurrency"`
	Debt             Debt                      `yaml:"debt"`
	Autonomy         Autonomy                  `yaml:"autonomy"`
	Harnesses        map[string]*HarnessConfig `yaml:"harnesses"`
	Agents           Agents                    `yaml:"agents"`
	Artifacts        ArtifactLimits            `yaml:"artifacts"`
	Workflow         Workflow                  `yaml:"workflow"`
	Retention        Retention                 `yaml:"retention"`
	Web              Web                       `yaml:"web"`
	Doctor           Doctor                    `yaml:"doctor"`
	Host             Host                      `yaml:"host"`
	// LogLevel is the daemon's: debug, info, warn or error. SLOP_BOT_LOG
	// overrides it for one run.
	LogLevel string `yaml:"log_level"`

	// set is every key the file wrote, so a 0 the user wrote is kept and
	// only an absent key takes its default.
	set map[string]bool
	// overrides are the runtime concurrency overrides this copy applies,
	// and file the config they override (WithOverrides); both unset for
	// the file's own.
	overrides map[string]int
	file      *Config
	// defaultOverride says DefaultHarness is a runtime override's
	// (WithDefaultHarness), not the file's.
	defaultOverride bool
	// switchOverrides are the runtime overrides of the switch settings
	// this copy applies (WithSwitchOverrides).
	switchOverrides map[string]bool
}

type Web struct {
	Enabled bool   `yaml:"enabled"`
	Listen  string `yaml:"listen"`
	// ExternalOrigin is the public https origin when the listener is
	// behind a proxy: the web API's Host check accepts it.
	ExternalOrigin string `yaml:"external_origin"`
	// AllowDirectAccess lets ExternalOrigin sit beside a listener outside
	// loopback, whose clients go round that proxy.
	AllowDirectAccess bool `yaml:"allow_direct_access"`
	// Voice is where a browser finds Slop Voice, by the address it opened
	// Console at. Empty means that Console offers no voice.
	Voice map[string]string `yaml:"voice"`
	// Kanban serves the kanban page at /kanban/ and the calls it makes: nil
	// is on (ServesKanban).
	Kanban *bool `yaml:"kanban"`
	// UIDir is a build of the kanban page to serve instead of the one in the
	// binary, for working on the page.
	UIDir string `yaml:"ui_dir"`
	// Token, when set, is the password for everything on the listener but
	// the webhook, which has its own signature. Blank means no login:
	// whoever reaches the port has developer access.
	Token               string `yaml:"token"`
	GitHubWebhookSecret string `yaml:"github_webhook_secret"`
	GitHubWebhookPath   string `yaml:"github_webhook_path"`
	// GitHubCommentAuthors are the logins whose words on GitHub are
	// passed to agents (PassesGitHubWords): nil leaves it to GitHub's
	// roles, an empty list passes nobody's.
	GitHubCommentAuthors *[]string `yaml:"github_comment_authors"`
	PollInterval         Duration  `yaml:"poll_interval"`
}

// ServesKanban reports whether the listener has the kanban page and its calls.
func (w *Web) ServesKanban() bool { return w.Enabled && w.kanbanOn() }

func (w *Web) kanbanOn() bool { return w.Kanban == nil || *w.Kanban }

// TakesWebhooks reports whether the listener takes GitHub's webhook
// deliveries: it needs a secret to check them with.
func (w *Web) TakesWebhooks() bool { return w.Enabled && w.GitHubWebhookSecret != "" }

// Address requires an explicit IP so DNS and an omitted host cannot turn
// a local listener into a network listener.
func (w *Web) Address() (netip.AddrPort, error) {
	addr, err := netip.ParseAddrPort(w.Listen)
	if err != nil || addr.Addr().Zone() != "" || addr.Addr().Is4In6() {
		return netip.AddrPort{}, errors.New("web.listen: expected IPv4:port or [IPv6]:port")
	}
	if w.ExternalOrigin != "" && !validExternalOrigin(w.ExternalOrigin) {
		return netip.AddrPort{}, errors.New("web.external_origin: expected https://name[:port]")
	}
	if w.ExternalOrigin != "" && !addr.Addr().IsLoopback() && !w.AllowDirectAccess {
		return netip.AddrPort{}, errors.New("web.external_origin: web.listen is outside loopback, so its clients would go round " +
			"the HTTPS gateway: listen on loopback, or set web.allow_direct_access: true to keep both addresses")
	}
	return addr, nil
}

// ExposureWarning is what to tell the user of a listener other machines can
// reach, or "" for one on loopback.
func (w *Web) ExposureWarning() string {
	addr, err := w.Address()
	if err != nil || addr.Addr().IsLoopback() {
		return ""
	}
	// With both set the exposure is intentional: ExposureInfo says so
	// calmly instead of warning.
	if w.AllowDirectAccess && w.ExternalOrigin != "" {
		return ""
	}
	warning := "WARNING: web listener outside loopback has NO LOGIN. Anyone who can reach it has developer access."
	if w.Token != "" {
		warning = "WARNING: web listener outside loopback sends web.token unencrypted. Anyone who has the token has developer access."
	}
	if w.ExternalOrigin != "" {
		warning += " Whoever reaches it goes round the HTTPS gateway of web.external_origin and any sign-in it does."
	}
	return warning
}

// ExposureInfo is the calm counterpart of ExposureWarning for a
// non-loopback listener that pairs allow_direct_access with an
// external_origin: the exposure was asked for, so it is stated, not
// warned about. It is "" in every other case.
func (w *Web) ExposureInfo() string {
	addr, err := w.Address()
	if err != nil || addr.Addr().IsLoopback() || !w.AllowDirectAccess || w.ExternalOrigin == "" {
		return ""
	}
	if w.Token != "" {
		return "INFO: web listener outside loopback sends web.token unencrypted, as web.allow_direct_access asks. Anyone who has the token has developer access."
	}
	return "INFO: web listener outside loopback has NO LOGIN, as web.allow_direct_access asks. Anyone who can reach it has developer access."
}

// VoiceAddress is where a page opened at origin finds Slop Voice, or "".
func (w *Web) VoiceAddress(origin string) string { return w.Voice[origin] }

func (w *Web) validateVoice(v *validation) {
	for _, console := range slices.Sorted(maps.Keys(w.Voice)) {
		voice := w.Voice[console]
		switch {
		case !validOrigin(console) || !validOrigin(voice):
			v.add("web.voice: %q: %q: expected two addresses as a browser shows them, such as https://name[:port] or http://ip:port, with no path or slash at the end", console, voice)
		case strings.HasPrefix(console, "https:") && console != w.ExternalOrigin:
			v.add("web.voice: %q isn't web.external_origin, the only https address Console answers", console)
		case strings.HasPrefix(console, "https:") && !strings.HasPrefix(voice, "https:"):
			v.add("web.voice: %q: a browser doesn't let a page opened over https use %q: give Slop Voice an https address too", console, voice)
		}
	}
}

// validOrigin is for an address in the form that a browser sends as Origin,
// as it is compared with one and goes into a security policy.
func validOrigin(origin string) bool {
	if validExternalOrigin(origin) {
		return true
	}
	scheme, authority, _ := strings.Cut(origin, "://")
	if scheme != "http" {
		return false
	}
	if port, ok := strings.CutPrefix(authority, "localhost:"); ok {
		authority = "127.0.0.1:" + port
	}
	if strings.HasSuffix(authority, ":80") {
		return false
	}
	addr, err := netip.ParseAddrPort(authority)
	if err != nil {
		var ip netip.Addr
		ip, err = netip.ParseAddr(strings.TrimSuffix(strings.TrimPrefix(authority, "["), "]"))
		addr = netip.AddrPortFrom(ip, 80)
		authority += ":80"
	}
	return err == nil && addr.Port() != 0 && addr.Addr().Zone() == "" && !addr.Addr().Is4In6() && addr.String() == authority
}

var dnsLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// Browsers interpret numeric final labels as IPv4, even in shortened
// or hexadecimal forms. Such a Host would not round-trip as configured.
var numericSuffix = regexp.MustCompile(`(^|\.)([0-9]+|0x[0-9a-f]*)$`)

func validExternalOrigin(origin string) bool {
	authority, ok := strings.CutPrefix(origin, "https://")
	host, port, explicit := strings.Cut(authority, ":")
	if !ok || len(host) > 253 || host == "localhost" {
		return false
	}
	for label := range strings.SplitSeq(host, ".") {
		if !dnsLabel.MatchString(label) {
			return false
		}
	}
	if numericSuffix.MatchString(host) {
		return false
	}
	if !explicit {
		return true
	}
	n, err := strconv.ParseUint(port, 10, 16)
	return err == nil && n != 0 && n != 443 && port[0] != '0'
}

// Doctor is what `slop-bot doctor` checks beyond slop-bot's own needs.
type Doctor struct {
	// Require are binaries the user's workflow needs on PATH (gh, linters):
	// slop-bot doesn't use them, but its agents will.
	Require []string `yaml:"require"`
}

const (
	TicketingLocal       = "local"
	TicketingGitHub      = "github"
	TicketingSlopTickets = "slop-tickets"
)

// DefaultTokenFile is where this machine's token for a slop-tickets server
// is, beside the config.
const DefaultTokenFile = "slop-tickets.token"

// Ticketing picks the TicketingSystem. It's edited by hand for now. Local
// mode needs no settings.
type Ticketing struct {
	System string `yaml:"system"`
	// URL is the slop-tickets server's.
	URL string `yaml:"url"`
	// TokenFile holds this machine's token for that server. The token isn't
	// in the config itself, which gets shown, copied and backed up.
	TokenFile string `yaml:"token_file"`
	// SafeLinkedTicketDeletion refuses deleting a ticket others wait on;
	// off, the delete unblocks them. Default true.
	SafeLinkedTicketDeletion *bool `yaml:"safe_linked_ticket_deletion"`
	// SafeGitHubBackedTicketDeletion refuses deleting a ticket that is a
	// GitHub issue's copy; off, the copy alone is deleted. Default true.
	SafeGitHubBackedTicketDeletion *bool `yaml:"safe_github_backed_ticket_deletion"`
}

// Shared reports whether other machines may work the same tickets.
func (t *Ticketing) Shared() bool { return t.System == TicketingSlopTickets }

// Repo is one entry of this machine's repo lookup.
type Repo struct {
	Name      string `yaml:"name"`
	Path      string `yaml:"path"`
	GitRemote string `yaml:"git_remote"`
	// Forge names where the repo's reviews are, forge.None for nowhere;
	// blank detects it from the origin remote's host.
	Forge string `yaml:"forge"`
	// Project is the repo's path on its forge (owner/name), for an origin
	// remote that doesn't say it; blank takes the remote's.
	Project string `yaml:"project"`
	// RequiredChecks are the check names that must pass before a review into
	// the repo can merge, when the forge has no required-checks setting of
	// its own. Empty means none.
	RequiredChecks []string `yaml:"required_checks"`
	// WatchGitHub puts what other people write there in the user's inbox.
	WatchGitHub bool      `yaml:"watch_github"`
	Debt        Debt      `yaml:"debt"`
	Audit       Audit     `yaml:"audit"`
	Triggers    []Trigger `yaml:"triggers"`
	// GitHubCommentAuthors, when set, replaces web's list for this repo.
	GitHubCommentAuthors *[]string    `yaml:"github_comment_authors"`
	Workflow             RepoWorkflow `yaml:"workflow"`
}

type ArtifactLimits struct {
	MaxBytes   int64 `yaml:"max_bytes"`
	TotalBytes int64 `yaml:"total_bytes"`
}

type Debt struct {
	Enabled *bool `yaml:"enabled"`
}

// DebtEnabled reports whether agents can record new debt in repo.
func (c *Config) DebtEnabled(repo *Repo) bool {
	if repo.Debt.Enabled != nil {
		return *repo.Debt.Enabled
	}
	return c.Debt.Enabled == nil || *c.Debt.Enabled
}

// ForgeSetting is what r's config says of its forge.
func (r *Repo) ForgeSetting() *forge.Setting {
	return &forge.Setting{Forge: r.Forge, Project: r.Project}
}

// Concurrency bounds how many agents run.
type Concurrency struct {
	// MaxActive counts agents in a turn, and attached ones, whose slot is
	// kept into their first turn after the hand-back; waiting agents don't
	// count.
	MaxActive int `yaml:"max_active"`
	// MaxLive caps live harness processes, working or waiting.
	MaxLive    int        `yaml:"max_live"`
	Urgent     Pool       `yaml:"urgent"`
	Background Background `yaml:"background"`
	// Leads, Devs and Reviewers are the team workflow's per-role pools;
	// they only apply while workflow.enabled is on.
	Leads     Pool `yaml:"leads"`
	Devs      Pool `yaml:"devs"`
	Reviewers Pool `yaml:"reviewers"`
}

// Background bounds background tickets, which run only on spare capacity.
type Background struct {
	// MaxWeeklyUsage is the percentage of a harness's weekly allowance at
	// which no background work runs on it: what is left is kept for the
	// user's own work.
	MaxWeeklyUsage float64 `yaml:"max_weekly_usage"`
}

// Pool is a separately limited pool.
type Pool struct {
	MaxActive int `yaml:"max_active"`
}

// Autonomy governs whether agent-created tickets are worked without a person.
type Autonomy struct {
	// Enabled is the configured default; `slop-bot autonomy on|off` overrides
	// it at runtime.
	Enabled bool `yaml:"enabled"`
	// TicketsPerAgent multiplies the number of agent slots into the budget of
	// outstanding agent-created tickets.
	TicketsPerAgent int `yaml:"tickets_per_agent"`
}

// Workflow turns on the lead/dev/reviewer team workflow. Off by default:
// an installation that never opts in keeps the single-agent-per-ticket flow.
type Workflow struct {
	Enabled            bool          `yaml:"enabled"`
	LeadInstructions   string        `yaml:"lead_instructions"`
	DevInstructions    string        `yaml:"dev_instructions"`
	ReviewInstructions string        `yaml:"review_instructions"`
	Roles              WorkflowRoles `yaml:"roles"`
}

// WorkflowRoles overrides the agent spec for each team-workflow role when
// the ticket itself leaves that field blank. Per-ticket values still win.
type WorkflowRoles struct {
	Lead   RoleSpec `yaml:"lead"`
	Dev    RoleSpec `yaml:"dev"`
	Review RoleSpec `yaml:"review"`
}

// RoleSpec is a role's default harness, model and effort.
type RoleSpec struct {
	Harness string `yaml:"harness"`
	Model   string `yaml:"model"`
	Effort  string `yaml:"effort"`
}

// HarnessConfig is one harness as this machine runs it.
type HarnessConfig struct {
	Driver string `yaml:"driver"`
	// APIKeyOptIn lets the harness's API key through from the environment.
	// Off by default: `claude -p` silently bills an ANTHROPIC_API_KEY at API
	// rates instead of using the subscription login.
	APIKeyOptIn bool `yaml:"api_key_opt_in"`
	// Permissive runs the harness without permission prompts. Default true:
	// nobody is watching a headless agent's dialogs.
	Permissive *bool `yaml:"permissive"`
	// Model is what agents run on when their ticket names none. Blank
	// leaves it to the harness (pi's adapter then picks a known-good one).
	Model string `yaml:"model"`
	// LimitThreshold is the percentage of the plan's allowance at which no
	// new agent is started on this harness until the window resets. 0, or
	// unset, is DefaultLimitThreshold.
	LimitThreshold float64 `yaml:"limit_threshold"`
}

// DefaultLimitThreshold leaves a little of the allowance for the agents
// already running, and for the user's own interactive use.
const DefaultLimitThreshold = 95

// The defaults of the keys the file may leave out. The setup template and
// docs/configuration.md are checked against these by tests, so the three
// can't drift apart.
const (
	DefaultWorkspaceDir    = "~/slop-bot/workspace"
	DefaultTicketing       = TicketingLocal
	DefaultWebListen       = "127.0.0.1:7842"
	DefaultLogLevel        = "info"
	DefaultMaxActive       = 4
	DefaultUrgentMaxActive = 1
	DefaultRoleMaxActive   = 4
	// DefaultMaxWeeklyUsage leaves a fifth of the week for feature work.
	DefaultMaxWeeklyUsage = 80.0
	// DefaultLivePerActive is max_live's default as a multiple of
	// max_active: room for idle agents to wait without being parked.
	DefaultLivePerActive     = 3
	DefaultTicketsPerAgent   = 10
	DefaultNudges            = 3
	DefaultStallAfter        = 15 * time.Minute
	DefaultAskReminderAfter  = 24 * time.Hour
	DefaultAttachLease       = 30 * time.Second
	DefaultMoveGrace         = 5 * time.Minute
	DefaultGitHubWebhookPath = "/hooks/github"
	DefaultPollInterval      = 2 * time.Minute
	DefaultRetention         = 90 * 24 * time.Hour
)

// UserName is who slop-bot runs for: the config's user, or the OS user.
func (c *Config) UserName() (string, error) { return c.userName(osuser.Current) }

func (c *Config) userName(current func() (*osuser.User, error)) (string, error) {
	if c.User != "" {
		return c.User, nil
	}
	u, err := current()
	if err != nil {
		return "", fmt.Errorf("the config has no user:, and the OS user is unknown: %w", err)
	}
	return u.Username, nil
}

// ReservedUser is how `ticket assign` names slop-bot's own user, so it
// can't be a user's id.
const ReservedUser = "me"

// Agents holds the lifecycle timings.
type Agents struct {
	// Nudges is how many times an idle agent is nudged before it's stalled.
	Nudges int `yaml:"nudges"`
	// StallAfter is how long a working agent may go without an event.
	StallAfter Duration `yaml:"stall_after"`
	// AskReminderAfter is when the user is reminded of an unanswered ask.
	AskReminderAfter Duration `yaml:"ask_reminder_after"`
	// AttachLease is how long an attach outlives its CLI's last heartbeat:
	// across a daemon restart, the attached CLI has this long to reconnect
	// before the agent is handed back.
	AttachLease Duration `yaml:"attach_lease"`
	// MoveGrace is how long a move lets the agent's turn under way end
	// before it is cut off.
	MoveGrace Duration `yaml:"move_grace"`
	// AutoMove moves a ticket off a harness held by its plan limit.
	AutoMove AutoMove `yaml:"auto_move"`
	// Env is extra environment for every agent process (overrides the
	// daemon's environment; the agent token still wins).
	Env map[string]string `yaml:"env"`
}

// AutoMove moves a started ticket whose harness has been held by its plan
// limit for After to the first harness of To that isn't. Off unless both
// are set.
type AutoMove struct {
	After Duration `yaml:"after"`
	To    []string `yaml:"to"`
}

// On reports whether automatic moves are configured.
func (a *AutoMove) On() bool { return a.After > 0 && len(a.To) > 0 }

// Retention is how long finished records are kept.
type Retention struct {
	Default     Duration `yaml:"default"`
	Transcripts Duration `yaml:"transcripts"`
	Events      Duration `yaml:"events"`
	// StateChanges is how long agents' state history is kept.
	StateChanges Duration `yaml:"state_changes"`
	// Messages is how long a delivered or read message is kept. Queued
	// messages and open asks are kept however old.
	Messages Duration `yaml:"messages"`
	// Agents is how long an ended agent's record is kept. One released to
	// a person is kept for good: it keeps new agents off their ticket.
	Agents Duration `yaml:"agents"`
}

// Linked keeps the whole group until every legacy window has elapsed.
// A zero anywhere is a promise to keep the group indefinitely.
func (r *Retention) Linked() time.Duration {
	var keep Duration
	for _, d := range []Duration{r.Default, r.Transcripts, r.Events, r.StateChanges, r.Messages, r.Agents} {
		if d == 0 {
			return 0
		}
		keep = max(keep, d)
	}
	return keep.D()
}

// Duration is a time.Duration written as "15m", "24h".
type Duration time.Duration

// UnmarshalYAML parses a Go duration string.
func (d *Duration) UnmarshalYAML(n *yaml.Node) error {
	v, err := time.ParseDuration(n.Value)
	if err != nil {
		return fmt.Errorf("line %d: %q isn't a duration like 15m or 24h", n.Line, n.Value)
	}
	*d = Duration(v)
	return nil
}

// D returns the time.Duration.
func (d Duration) D() time.Duration { return time.Duration(d) }

// Load reads, defaults and validates the config at path. home expands "~".
func Load(path, home string) (*Config, error) {
	raw, err := os.ReadFile(path) // #nosec G304 -- the user names their own config file
	if err != nil {
		return nil, fmt.Errorf("config: reading %s: %w", path, err)
	}
	// Absolute, so a relative --config still resolves relative entries to
	// absolute paths: worktree paths are compared with git's, which are.
	dir, err := filepath.Abs(filepath.Dir(path))
	if err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	return Parse(raw, dir, home)
}

// Parse is Load on bytes. dir resolves relative paths: the config file's
// directory, not the daemon's cwd.
func Parse(raw []byte, dir, home string) (*Config, error) {
	c := &Config{}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	// A misspelt key silently ignored is a setting that silently doesn't
	// apply.
	dec.KnownFields(true)
	if err := dec.Decode(c); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("config: %w", err)
	}
	c.set = writtenKeys(raw)
	c.applyDefaults()
	c.derive()
	if err := c.resolvePaths(dir, home); err != nil {
		return nil, err
	}
	if err := c.validate(); err != nil {
		return nil, err
	}
	return c, nil
}

// writtenKeys lists every mapping key in raw by its dotted path
// ("agents.nudges"): what the user wrote, whatever its value.
func writtenKeys(raw []byte) map[string]bool {
	set := map[string]bool{}
	var root yaml.Node
	// raw has decoded into a Config already, so it parses.
	_ = yaml.Unmarshal(raw, &root)
	var walk func(n *yaml.Node, prefix string)
	walk = func(n *yaml.Node, prefix string) {
		switch n.Kind {
		case yaml.DocumentNode:
			for _, c := range n.Content {
				walk(c, prefix)
			}
		case yaml.MappingNode:
			for i := 0; i+1 < len(n.Content); i += 2 {
				key, value := prefix+n.Content[i].Value, n.Content[i+1]
				// A key with no value is unset, as one left out is.
				if value.Tag != "!!null" {
					set[key] = true
				}
				walk(value, key+".")
			}
		}
	}
	walk(&root, "")
	return set
}

// orDefault sets *v to def unless the file wrote key.
func orDefault[T any](c *Config, key string, v *T, def T) {
	if !c.set[key] {
		*v = def
	}
}

// applyDefaults fills what the file left out. A blank string is unset
// too: none of them means anything when empty.
func (c *Config) applyDefaults() {
	if c.WorkspaceDir == "" {
		c.WorkspaceDir = DefaultWorkspaceDir
	}
	if d := registry.Builtin.Default(); c.DefaultHarness == "" && d != nil {
		c.DefaultHarness = d.Name
	}
	if c.Debt.Enabled == nil {
		c.Debt.Enabled = ptr(true)
	}
	if c.AgentsMaySetUrgent == nil {
		c.AgentsMaySetUrgent = ptr(true)
	}
	if c.Ticketing.System == "" {
		c.Ticketing.System = DefaultTicketing
	}
	c.Ticketing.defaultSafeDeletion()
	if c.Ticketing.Shared() && c.Ticketing.TokenFile == "" {
		c.Ticketing.TokenFile = DefaultTokenFile
	}
	if c.Web.Listen == "" {
		c.Web.Listen = DefaultWebListen
	}
	if c.LogLevel == "" {
		c.LogLevel = DefaultLogLevel
	}
	orDefault(c, "artifacts.max_bytes", &c.Artifacts.MaxBytes, 128<<20)
	orDefault(c, "artifacts.total_bytes", &c.Artifacts.TotalBytes, 10<<30)
	orDefault(c, "concurrency.max_active", &c.Concurrency.MaxActive, DefaultMaxActive)
	orDefault(c, "concurrency.urgent.max_active", &c.Concurrency.Urgent.MaxActive, DefaultUrgentMaxActive)
	orDefault(c, "concurrency.leads.max_active", &c.Concurrency.Leads.MaxActive, DefaultRoleMaxActive)
	orDefault(c, "concurrency.devs.max_active", &c.Concurrency.Devs.MaxActive, DefaultRoleMaxActive)
	orDefault(c, "concurrency.reviewers.max_active", &c.Concurrency.Reviewers.MaxActive, DefaultRoleMaxActive)
	orDefault(c, "concurrency.background.max_weekly_usage", &c.Concurrency.Background.MaxWeeklyUsage, DefaultMaxWeeklyUsage)
	orDefault(c, "autonomy.tickets_per_agent", &c.Autonomy.TicketsPerAgent, DefaultTicketsPerAgent)
	c.defaultHarnesses()
	orDefault(c, "agents.nudges", &c.Agents.Nudges, DefaultNudges)
	orDefault(c, "agents.stall_after", &c.Agents.StallAfter, Duration(DefaultStallAfter))
	orDefault(c, "agents.ask_reminder_after", &c.Agents.AskReminderAfter, Duration(DefaultAskReminderAfter))
	orDefault(c, "agents.attach_lease", &c.Agents.AttachLease, Duration(DefaultAttachLease))
	orDefault(c, "agents.move_grace", &c.Agents.MoveGrace, Duration(DefaultMoveGrace))
	orDefault(c, "web.github_webhook_path", &c.Web.GitHubWebhookPath, DefaultGitHubWebhookPath)
	orDefault(c, "web.poll_interval", &c.Web.PollInterval, Duration(DefaultPollInterval))
	orDefault(c, "retention.default", &c.Retention.Default, Duration(DefaultRetention))
	for _, r := range c.retentions() {
		if r.name != "agents" && r.name != "default" {
			orDefault(c, "retention."+r.name, r.d, c.Retention.Default)
		}
	}
}

// derive computes the defaults that follow from other values, once those
// are all known. Effective names each of them.
func (c *Config) derive() {
	if !c.set["concurrency.max_live"] {
		c.Concurrency.MaxLive = c.derivedMaxLive()
	}
	if !c.set["retention.agents"] {
		c.Retention.Agents = c.derivedAgentRetention()
	}
}

// derivedMaxLive is never below the slots validate requires, so a user
// who only raised urgent.max_active isn't told off about a max_live they
// didn't set.
func (c *Config) derivedMaxLive() int {
	return max(DefaultLivePerActive*c.Concurrency.MaxActive, c.Slots())
}

// derivedAgentRetention outlasts a transcript, so a retained transcript
// can still be found by its ticket's id (LatestForTicket); transcripts
// kept for good keep their agents for good.
func (c *Config) derivedAgentRetention() Duration {
	if c.Retention.Default == 0 || c.Retention.Transcripts == 0 {
		return 0
	}
	return max(c.Retention.Default, c.Retention.Transcripts)
}

// retention is one retention.* key and its value.
type retention struct {
	name string
	d    *Duration
}

func (c *Config) retentions() []retention {
	r := &c.Retention
	return []retention{
		{"default", &r.Default},
		{"transcripts", &r.Transcripts}, {"events", &r.Events}, {"state_changes", &r.StateChanges},
		{"messages", &r.Messages}, {"agents", &r.Agents},
	}
}

func (c *Config) defaultHarnesses() {
	if len(c.Harnesses) == 0 {
		c.Harnesses = map[string]*HarnessConfig{c.DefaultHarness: {}}
	}
	for name, h := range c.Harnesses {
		if h == nil {
			h = &HarnessConfig{}
			c.Harnesses[name] = h
		}
		if d, ok := registry.Builtin.Lookup(name); ok && h.Driver == "" {
			h.Driver = d.DefaultDriver()
		}
		if h.Permissive == nil {
			h.Permissive = ptr(true)
		}
		if h.LimitThreshold == 0 {
			h.LimitThreshold = DefaultLimitThreshold
		}
	}
}

func (c *Config) resolvePaths(dir, home string) error {
	var err error
	for name, path := range map[string]*string{"workspace_dir": &c.WorkspaceDir, "briefing_path": &c.BriefingPath, "ticketing.token_file": &c.Ticketing.TokenFile} {
		if *path == "" {
			continue
		}
		if *path, err = ExpandPath(*path, dir, home); err != nil {
			return fmt.Errorf("config: %s: %w", name, err)
		}
	}
	for i := range c.RepoRoots {
		if c.RepoRoots[i], err = ExpandPath(c.RepoRoots[i], dir, home); err != nil {
			return fmt.Errorf("config: repo_roots[%d]: %w", i, err)
		}
	}
	for i := range c.Repos {
		for j := range c.Repos[i].Triggers {
			t := &c.Repos[i].Triggers[j].Ticket
			if t.BodyFile != "" {
				// ExpandPath rejects only the empty string.
				t.BodyFile, _ = ExpandPath(t.BodyFile, dir, home)
			}
		}
		if c.Repos[i].Path, err = ExpandPath(c.Repos[i].Path, dir, home); err != nil {
			return fmt.Errorf("config: repos[%d].path: %w", i, err)
		}
	}
	c.discoverRepos()
	return nil
}

// discoverRepos adds git checkouts directly under repo_roots to the repo
// lookup, so a new repo needs no config edit: explicit repos win, and a name
// or path already listed is skipped.
func (c *Config) discoverRepos() {
	if len(c.RepoRoots) == 0 {
		return
	}
	names := map[string]bool{}
	paths := map[string]bool{}
	for i := range c.Repos {
		names[c.Repos[i].Name] = true
		paths[filepath.Clean(c.Repos[i].Path)] = true
	}
	add := func(path string) {
		name := filepath.Base(path)
		if CheckRepoName(name) != nil || names[name] || paths[filepath.Clean(path)] {
			return
		}
		if _, err := os.Stat(filepath.Join(path, ".git")); err != nil {
			return
		}
		names[name], paths[filepath.Clean(path)] = true, true
		c.Repos = append(c.Repos, Repo{Name: name, Path: filepath.Clean(path)})
	}
	for _, root := range c.RepoRoots {
		if _, err := os.Stat(filepath.Join(root, ".git")); err == nil {
			add(root)
			continue
		}
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			path := filepath.Join(root, entry.Name())
			if st, err := os.Stat(path); err == nil && st.IsDir() {
				add(path)
			}
		}
	}
}

// ExpandPath is how the config reads a path: "~" and "~/" are home, and a
// relative path is under dir (the config file's directory, not the cwd).
// The result is absolute and clean.
func ExpandPath(p, dir, home string) (string, error) {
	switch {
	case p == "":
		return "", errors.New("is empty")
	case p == "~":
		return home, nil
	case strings.HasPrefix(p, "~/"):
		return filepath.Join(home, p[2:]), nil
	case filepath.IsAbs(p):
		return filepath.Clean(p), nil
	default:
		return filepath.Join(dir, p), nil
	}
}

func (c *Config) validate() error {
	v := &validation{}
	if _, err := c.Web.Address(); err != nil {
		v.add("%v", err)
	}
	c.validateUser(v)
	c.validateHarnesses(v)
	c.validateTicketing(v)
	c.validateRepos(v)
	c.validateWeb(v)
	c.validateLimits(v)
	c.validateHost(v)
	if _, err := logx.ParseLevel(c.LogLevel); err != nil {
		v.add("log_level: %v", err)
	}
	for i, bin := range c.Doctor.Require {
		if strings.TrimSpace(bin) == "" {
			v.add("doctor.require[%d]: is empty", i)
		}
	}
	return errors.Join(v.errs...)
}

// validation collects every problem, so one load names them all.
type validation struct{ errs []error }

func (v *validation) add(format string, a ...any) {
	v.errs = append(v.errs, fmt.Errorf("config: "+format, a...))
}

func (c *Config) validateHarnesses(v *validation) {
	for name, h := range c.Harnesses {
		d, ok := registry.Builtin.Lookup(name)
		switch {
		case !ok:
			v.add("harnesses.%s: unknown harness (known: %s)", name, strings.Join(registry.Builtin.Names(), ", "))
		case !slices.Contains(d.DriverNames(), h.Driver):
			v.add("harnesses.%s.driver: %q isn't a driver for %s (have: %s)", name, h.Driver, name, strings.Join(d.DriverNames(), ", "))
		}
		if ok && d.NoPermissionPrompts && h.Permissive != nil && !*h.Permissive {
			// Accepting it would promise a restricted agent and run an
			// unrestricted one.
			v.add("harnesses.%s.permissive: %s has no permission prompts, so it can't run restricted; remove the setting", name, name)
		}
		if h.LimitThreshold <= 0 || h.LimitThreshold > 100 {
			v.add("harnesses.%s.limit_threshold: %v isn't a percentage above 0, up to 100", name, h.LimitThreshold)
		}
	}
	if _, ok := c.Harnesses[c.DefaultHarness]; !ok {
		v.add("default_harness: %q isn't configured under harnesses", c.DefaultHarness)
	}
}

// validateTicketing checks the system named.
func (c *Config) validateTicketing(v *validation) {
	t := &c.Ticketing
	switch t.System {
	case TicketingSlopTickets:
		u, err := url.Parse(t.URL)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
			// Not echoed: a URL given with a password in it would be logged.
			v.add("ticketing.url: want the slop-tickets server's address, http://<ip>:<port> or https://<name>")
		}
	case TicketingLocal, TicketingGitHub:
		if t.URL != "" || c.set["ticketing.token_file"] {
			v.add("ticketing.url and ticketing.token_file are for system: slop-tickets, not %s", t.System)
		}
	default:
		v.add("ticketing.system: %q isn't a ticketing system (have: local, github, slop-tickets)", t.System)
	}
}

func (c *Config) validateWeb(v *validation) {
	c.Web.validateVoice(v)
	if !strings.HasPrefix(c.Web.GitHubWebhookPath, "/") {
		v.add("web.github_webhook_path: %q must start with /", c.Web.GitHubWebhookPath)
	}
	if c.Web.PollInterval < 0 {
		v.add("web.poll_interval: must not be negative")
	}
	validateGitHubLogins(v, KeyGitHubCommentAuthors, c.Web.GitHubCommentAuthors)
}

func (c *Config) validateUser(v *validation) {
	switch {
	case c.User == ReservedUser:
		v.add("user: %q is reserved: `ticket assign` uses it to mean slop-bot's user", c.User)
	case strings.ContainsFunc(c.User, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }):
		// An assignee is one word on the command line and in a ticket.
		v.add("user: %q: want no spaces or control characters", c.User)
	}
}

func validateRequiredChecks(v *validation, repo int, checks []string) {
	seen := map[string]bool{}
	for j, name := range checks {
		key := fmt.Sprintf("repos[%d].required_checks[%d]", repo, j)
		if strings.TrimSpace(name) == "" {
			v.add("%s: is empty", key)
			continue
		}
		if seen[name] {
			v.add("%s: %q is listed twice", key, name)
		}
		seen[name] = true
	}
}

func (c *Config) validateRepos(v *validation) {
	seen := map[string]bool{}
	paths := map[string]int{}
	for i, r := range c.Repos {
		r.validateTriggers(v, i)
		validateRequiredChecks(v, i, r.RequiredChecks)
		validateGitHubLogins(v, fmt.Sprintf("repos[%d].github_comment_authors", i), r.GitHubCommentAuthors)
		// The list is found by the project GitHub names; without one written
		// here, web's list would quietly apply instead.
		if r.GitHubCommentAuthors != nil && r.Project == "" {
			v.add("repos[%d].github_comment_authors: set repos[%d].project (owner/name), which the list is matched by", i, i)
		}
		if r.Name == "" {
			v.add("repos[%d].name: is empty", i)
		} else if err := CheckRepoName(r.Name); err != nil {
			v.add("repos[%d].name: %v", i, err)
		}
		if seen[r.Name] {
			v.add("repos[%d].name: %q is listed twice", i, r.Name)
		}
		seen[r.Name] = true
		if r.Forge != "" && r.Forge != forge.None && !slices.Contains(forges.Names(), r.Forge) {
			v.add("repos[%d].forge: %q: want %s or %s", i, r.Forge, strings.Join(forges.Names(), ", "), forge.None)
		}
		if r.Project != "" && !projectRe.MatchString(r.Project) {
			v.add("repos[%d].project: %q: want the project's path on its forge, e.g. owner/name", i, r.Project)
		}
		// Two names for one checkout would give a ticket two worktrees of
		// it, on two branches.
		if j, dup := paths[r.Path]; dup {
			v.add("repos[%d].path: %s is also repos[%d] (%s)", i, r.Path, j, c.Repos[j].Name)
		} else {
			paths[r.Path] = i
		}
		// git would see the worktrees as the repo's untracked files, and a
		// `git clean` of the repo would delete agents' work.
		if within(c.WorkspaceDir, r.Path) {
			v.add("workspace_dir: %s is inside repos[%d] (%s): worktrees mustn't land in a checkout", c.WorkspaceDir, i, r.Name)
		}
	}
}

// within reports whether path is dir or under it.
func within(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && (rel == "." || filepath.IsLocal(rel))
}

// validateLimits checks the numbers: concurrency, budgets and retention.
// A 0 is kept where it turns something off; where it can't work it is
// refused, never silently replaced by the default.
func (c *Config) validateLimits(v *validation) {
	c.validateConcurrency(v)
	if c.Artifacts.MaxBytes < 1 || c.Artifacts.TotalBytes < 1 {
		v.add("artifacts.max_bytes and artifacts.total_bytes must be positive")
	}
	if c.Autonomy.TicketsPerAgent < 1 {
		v.add("autonomy.tickets_per_agent: must be at least 1")
	}
	for _, r := range c.retentions() {
		if *r.d < 0 {
			v.add("retention.%s: %s is negative (0 keeps them for good)", r.name, ShortDuration(r.d.D()))
		}
	}
	// An explicit agent window could outlast the former default but
	// fall short of the new one. The linked window protects both.
	if c.set["retention.transcripts"] && !outlasts(c.Retention.Agents, c.Retention.Transcripts) {
		v.add("retention.agents: %s is shorter than retention.transcripts (%s): a retained transcript is found through its agent's record",
			retained(c.Retention.Agents), retained(c.Retention.Transcripts))
	}
	// Heartbeats come every third of the lease; much shorter and a busy
	// daemon would hand back attaches whose CLI is fine.
	if c.Agents.AttachLease.D() < time.Second {
		v.add("agents.attach_lease: %s is below 1s", ShortDuration(c.Agents.AttachLease.D()))
	}
	if c.Agents.Nudges < 0 {
		v.add("agents.nudges: must not be negative (0 stalls an agent at its first stop without a reason)")
	}
	// A negative one would fire the agent's timer at once, forever.
	if c.Agents.StallAfter < 0 || c.Agents.AskReminderAfter < 0 {
		v.add("agents: stall_after and ask_reminder_after must not be negative (0 turns them off)")
	}
	if c.Agents.MoveGrace <= 0 {
		v.add("agents.move_grace: must be positive")
	}
	c.validateAutoMove(v)
}

// validateAutoMove checks agents.auto_move names harnesses that are
// configured, and is either off or whole.
func (c *Config) validateAutoMove(v *validation) {
	am := &c.Agents.AutoMove
	switch {
	case am.After < 0:
		v.add("agents.auto_move.after: %s is negative", ShortDuration(am.After.D()))
	case am.After > 0 && len(am.To) == 0:
		v.add("agents.auto_move: after is set but to names no harness to move to")
	case am.After == 0 && len(am.To) > 0:
		v.add("agents.auto_move: to is set but after isn't: how long a hold lasts before a move")
	}
	for _, n := range am.To {
		if c.Harnesses[n] == nil {
			v.add("agents.auto_move.to: %q isn't a configured harness", n)
		}
	}
}

// validateConcurrency checks the concurrency limits: the file's, or the
// file's with runtime overrides (WithOverrides).
func (c *Config) validateConcurrency(v *validation) {
	if c.Concurrency.MaxActive < 1 {
		v.add("concurrency.max_active: must be at least 1")
	}
	if c.Concurrency.Urgent.MaxActive < 0 {
		v.add("concurrency.urgent.max_active: must not be negative (0 turns the urgent pool off)")
	}
	for key, n := range map[string]int{
		"concurrency.leads.max_active":     c.Concurrency.Leads.MaxActive,
		"concurrency.devs.max_active":      c.Concurrency.Devs.MaxActive,
		"concurrency.reviewers.max_active": c.Concurrency.Reviewers.MaxActive,
	} {
		if n < 1 {
			v.add("%s: must be at least 1", key)
		}
	}
	if u := c.Concurrency.Background.MaxWeeklyUsage; !(u > 0 && u <= 100) {
		v.add("concurrency.background.max_weekly_usage: %v isn't a percentage above 0, up to 100", u)
	}
	if c.Concurrency.MaxLive < c.Slots() {
		if c.WorkflowDefaultsOn() {
			v.add("concurrency.max_live: %d is below the slot total (%d)", c.Concurrency.MaxLive, c.Slots())
		} else {
			v.add("concurrency.max_live: %d is below max_active + urgent.max_active (%d)", c.Concurrency.MaxLive, c.Slots())
		}
	}
}

// outlasts reports whether retention a keeps things at least as long as
// b; 0 is for good.
func outlasts(a, b Duration) bool { return a == 0 || (b != 0 && a >= b) }

func retained(d Duration) string {
	if d == 0 {
		return "kept for good"
	}
	return ShortDuration(d.D())
}

// UrgentPool reports whether urgent tickets have a pool of their own; with
// it off they share the normal one.
func (c *Config) UrgentPool() bool { return c.Concurrency.Urgent.MaxActive > 0 }

func (c *Config) checkTriggerFiles() error {
	for _, r := range c.Repos {
		for _, t := range r.Triggers {
			if t.Ticket.BodyFile != "" {
				if _, err := t.Ticket.Body(&AuditData{Repo: r.Name, DebtEnabled: c.DebtEnabled(&r), MaxPaydownTickets: r.Audit.Limit()}); err != nil {
					return fmt.Errorf("config: %s trigger %s body_file: %w", r.Name, t.Name, err)
				}
			}
		}
	}
	return nil
}

// CheckFiles checks that the files the config names are there. The daemon
// runs it at start, so a missing briefing is found then, not at the first
// agent's spawn. Parse doesn't: install writes the config before the
// briefing.
func (c *Config) CheckFiles() error {
	if err := c.checkTriggerFiles(); err != nil {
		return err
	}
	if c.BriefingPath == "" {
		return nil
	}
	if err := readableFile(c.BriefingPath); err != nil {
		return fmt.Errorf("config: briefing_path: %s: %w", c.BriefingPath, err)
	}
	return nil
}

// readableFile checks path is a regular file this process can open. The
// type is checked first: opening a FIFO would block until a writer came.
func readableFile(path string) error {
	info, err := os.Stat(path)
	switch {
	case err != nil:
		return err
	case info.IsDir():
		return errors.New("is a directory")
	case !info.Mode().IsRegular():
		return errors.New("isn't a regular file")
	}
	f, err := os.Open(path) // #nosec G304 -- the user's own briefing_path
	if err != nil {
		return err
	}
	return f.Close()
}

// ShortDuration writes d as a config would: 720h, not 720h0m0s.
func ShortDuration(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = s[:len(s)-2]
	}
	if strings.HasSuffix(s, "h0m") {
		s = s[:len(s)-2]
	}
	return s
}

// Slots is every agent slot: normal and urgent, plus the team workflow's
// role pools while a default puts tickets in it (WorkflowDefaultsOn). What the autonomy budget scales with and
// max_live must cover.
func (c *Config) Slots() int {
	slots := c.Concurrency.MaxActive + c.Concurrency.Urgent.MaxActive
	if c.WorkflowDefaultsOn() {
		slots += c.Concurrency.Leads.MaxActive + c.Concurrency.Devs.MaxActive + c.Concurrency.Reviewers.MaxActive
	}
	return slots
}

// AutonomyBudget is the most outstanding agent-created tickets allowed.
func (c *Config) AutonomyBudget() int { return c.Autonomy.TicketsPerAgent * c.Slots() }

const maxRepoName = 100

// projectRe is a forge project's path: slash-separated segments, as forges
// name groups and projects. A segment starts with a letter, digit or _, so
// none is "..", and none reads as an option to a forge's CLI.
var projectRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*(/[A-Za-z0-9_][A-Za-z0-9_.-]*)+$`)

var repoNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// CheckRepoName is the rule for a repo's name. The name becomes part of a
// directory name (a ticket's worktree is t<ticket>-<repo>), so it must be
// safe there; checking it at load shows a bad one at startup, not when a
// ticket first needs the repo.
func CheckRepoName(name string) error {
	if len(name) > maxRepoName || !repoNameRe.MatchString(name) || strings.Contains(name, "..") {
		return fmt.Errorf("%q: want a letter or digit first, then letters, digits, '.', '_' or '-', "+
			"no \"..\", at most %d characters", name, maxRepoName)
	}
	return nil
}

// Repo looks a repo up by name. A name the list doesn't have is resolved
// greedily under repo_roots, so a checkout cloned since the config loaded is
// found without a reload; a name that resolves to no real git checkout there
// is still unknown.
func (c *Config) Repo(name string) (*Repo, bool) {
	for i := range c.Repos {
		if c.Repos[i].Name == name {
			return &c.Repos[i], true
		}
	}
	return c.greedyRepo(name)
}

// greedyRepo resolves name under repo_roots without adding it to the list:
// <root>/<name> when that directory holds a git checkout. It mutates nothing,
// so it is safe to call concurrently, and the scan only runs for a name the
// list doesn't have, which is rare in normal use (discoverRepos adds the
// roots' checkouts at load).
func (c *Config) greedyRepo(name string) (*Repo, bool) {
	if CheckRepoName(name) != nil || len(c.RepoRoots) == 0 {
		return nil, false
	}
	for _, root := range c.RepoRoots {
		path := filepath.Join(root, name)
		if _, err := os.Stat(filepath.Join(path, ".git")); err != nil {
			continue
		}
		return &Repo{Name: name, Path: path}, true
	}
	return nil, false
}

func ptr[T any](v T) *T { return &v }
