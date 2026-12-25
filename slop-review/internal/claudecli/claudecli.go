// Package claudecli runs one prompt through `claude -p
// --dangerously-skip-permissions` and returns its structured result.
// Claude Code runs its own agent loop and tools; this package only decides
// what it may do and what shape it must answer in.
//
// Skipping permissions is what lets a non-interactive run use its shell at
// all, and it means nothing asks before a command runs. What holds the run
// read-only and offline instead is Claude Code's own sandbox, configured
// here so it can't be argued out of: the shell can write only to the run's
// own scratch directory (and, with Checks, the build caches and a scratch
// temp dir), all network is denied, and the dangerouslyDisableSandbox
// escape hatch is off. The sandbox only governs the shell; the file tools
// that could write (Edit, Write, ...) are simply not offered. Secret-shaped
// files and credential stores are denied to the shell and the file tools
// alike (see readDenied).
package claudecli

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/lowaa/slop-factory/slop-review/internal/clirun"
)

// ErrNoSandbox is returned when Claude Code could not start its sandbox
// (e.g. bubblewrap is missing). The run is refused rather than made
// unsandboxed.
var ErrNoSandbox = errors.New("claude's sandbox is unavailable (is bubblewrap installed?)")

// tools is everything a review session is offered: reading and a shell.
const tools = "Read,Grep,Glob,Bash"

// sessionVars are what a Claude Code session, or the supervisor that runs
// it, sets outside sessionPrefixes. A slop-haus slot sets its own model
// that way: inherited, it would pick the review's whenever the central
// config leaves it to the provider's default.
var sessionVars = []string{"CLAUDE_PID", "CLAUDE_EFFORT", "ANTHROPIC_MODEL"}

// sessionPrefixes start every other variable a Claude Code session sets for
// its children. slop-review is usually run by an agent, so without this the
// review would inherit that agent's session identity and its channel for
// messaging it. New ones come with every release, so they can't be listed:
// the prefix is the rule and userVars the exceptions. (harness/agentproc
// has the same rule for the agents it starts.)
var sessionPrefixes = []string{"CLAUDE_CODE_", "CLAUDECODE"}

// userVars match sessionPrefixes but are how the user's claude signs in and
// reaches its provider: without them it could not run at all.
var userVars = []string{
	"CLAUDE_CODE_OAUTH_TOKEN",
	"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_SKIP_BEDROCK_AUTH",
	"CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_SKIP_VERTEX_AUTH",
	"CLAUDE_CODE_USE_FOUNDRY", "CLAUDE_CODE_SKIP_FOUNDRY_AUTH",
	"CLAUDE_CODE_USE_MANTLE", "CLAUDE_CODE_SKIP_MANTLE_AUTH",
	"CLAUDE_CODE_USE_ANTHROPIC_AWS", "CLAUDE_CODE_SKIP_ANTHROPIC_AWS_AUTH",
	"CLAUDE_CODE_USE_ANTHROPIC_GOOGLE_CLOUD", "CLAUDE_CODE_SKIP_ANTHROPIC_GOOGLE_CLOUD_AUTH",
	"CLAUDE_CODE_SKIP_GOOGLE_CREDENTIAL_CHECK",
	"CLAUDE_CODE_USE_GATEWAY", "CLAUDE_CODE_USE_GATEWAY_AUTH", "CLAUDE_CODE_CUSTOM_OAUTH_URL",
	"CLAUDE_CODE_HTTP_PROXY", "CLAUDE_CODE_HTTPS_PROXY", "CLAUDE_CODE_ENABLE_PROXY_AUTH_HELPER",
	"CLAUDE_CODE_CERT_STORE",
}

func parentSessionVar(name string) bool {
	if slices.Contains(userVars, name) {
		return false
	}
	return slices.Contains(sessionVars, name) ||
		slices.ContainsFunc(sessionPrefixes, func(p string) bool { return strings.HasPrefix(name, p) })
}

type Options struct {
	// Command is the claude executable; tests point it at a fake. Defaults
	// to "claude".
	Command string
	// Timeout bounds one Exec. Zero means only ctx bounds it.
	Timeout time.Duration
	// Checks lets the shell build and run tests; nil for read-only.
	Checks *clirun.Checks
	// SandboxTools are the executables Claude Code's sandbox needs on PATH;
	// nil means this platform's (bubblewrap and socat on Linux). Tests
	// point it at ones that don't exist.
	SandboxTools []string
}

// Runner runs `claude -p`.
type Runner struct {
	*clirun.Runner
	sandboxTools []string
}

func New(opts *Options, logHandler slog.Handler) *Runner {
	return &Runner{
		Runner:       clirun.New(newCLI(opts), &clirun.Options{Command: opts.Command, Timeout: opts.Timeout}, logHandler),
		sandboxTools: sandboxTools(opts.SandboxTools),
	}
}

// cli is Claude Code's side of a clirun.Runner.
type cli struct{ checks *clirun.Checks }

func newCLI(opts *Options) *cli { return &cli{checks: opts.Checks} }

func (c *cli) Name() string { return "claude" }

func (c *cli) LoginStatusArgs() []string { return []string{"auth", "status"} }

// LoggedIn reads the status itself: the exit code alone isn't trusted.
func (c *cli) LoggedIn(stdout []byte) bool {
	var status struct {
		LoggedIn bool `json:"loggedIn"`
	}
	return json.Unmarshal(stdout, &status) == nil && status.LoggedIn
}

func (c *cli) LoginHint() string {
	return "run `claude auth login` (the login is read from $CLAUDE_CONFIG_DIR, default ~/.claude)"
}

// sandboxTools is what the sandbox needs on this platform: on Linux it is
// built from bubblewrap, with socat bridging its network filter. macOS's
// sandbox-exec ships with the OS.
func sandboxTools(override []string) []string {
	if override != nil {
		return slices.Clone(override)
	}
	if runtime.GOOS == "linux" {
		return []string{"bwrap", "socat"}
	}
	return nil
}

// sandboxPackages maps a sandbox tool to the Debian/Ubuntu package that
// provides it, where the two names differ.
var sandboxPackages = map[string]string{"bwrap": "bubblewrap"}

func installHint(tool string) string {
	pkg := tool
	if p, ok := sandboxPackages[tool]; ok {
		pkg = p
	}
	return "install it with: apt install " + pkg
}

// CheckSandbox fails when a tool Claude Code's sandbox is built from is
// missing. Claude Code would refuse every session for it (failIfUnavailable),
// so it is better found once, before any starts.
func (r *Runner) CheckSandbox() error {
	for _, tool := range r.sandboxTools {
		if _, err := exec.LookPath(tool); err != nil {
			return fmt.Errorf("%w: %s is not on PATH (%s); a service's PATH comes from its own environment, not ~/.bashrc or the login shell's",
				ErrNoSandbox, tool, installHint(tool))
		}
	}
	return nil
}

// result is the part of `--output-format json` this package reads.
type result struct {
	IsError          bool                       `json:"is_error"`
	Subtype          string                     `json:"subtype"`
	Result           string                     `json:"result"`
	StructuredOutput json.RawMessage            `json:"structured_output"`
	ModelUsage       map[string]json.RawMessage `json:"modelUsage"`
	Usage            tokenUsage                 `json:"usage"`
}

// tokenUsage is the run's `usage` block.
type tokenUsage struct {
	InputTokens              int `json:"input_tokens"`
	OutputTokens             int `json:"output_tokens"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
}

func (u tokenUsage) total() int {
	return u.InputTokens + u.OutputTokens + u.CacheReadInputTokens + u.CacheCreationInputTokens
}

// modelTokens is one model's share of `modelUsage`, which (unlike `usage`)
// also covers any subagents' models.
type modelTokens struct {
	InputTokens              int `json:"inputTokens"`
	OutputTokens             int `json:"outputTokens"`
	CacheReadInputTokens     int `json:"cacheReadInputTokens"`
	CacheCreationInputTokens int `json:"cacheCreationInputTokens"`
}

// Prepare starts the run in a directory of its own, with the repository
// added to it: Claude Code writes bookkeeping (.claude/) into its working
// directory, which would show up as an untracked file in the very diff the
// next review reads. It is also the only place the sandbox lets the shell
// write.
func (c *cli) Prepare(req *clirun.Request, scratch string) (*clirun.Invocation, error) {
	// The sandbox's deny list is built from RepoRoot, and claude resolves
	// a relative one against its working directory, which would leave the
	// real repository writable.
	if !filepath.IsAbs(req.RepoRoot) {
		return nil, fmt.Errorf("claudecli: repo root must be absolute, got %q", req.RepoRoot)
	}
	// scratch comes from the inherited TMPDIR; if that is inside the repo,
	// the run's one writable directory would be too.
	if err := checkWritableRoot("scratch dir", scratch, req.RepoRoot); err != nil {
		return nil, err
	}
	work := filepath.Join(scratch, "work")
	if err := os.Mkdir(work, 0o700); err != nil {
		return nil, fmt.Errorf("claudecli: work dir: %w", err)
	}
	a, err := c.args(req)
	if err != nil {
		return nil, err
	}
	return &clirun.Invocation{Args: a, Dir: work}, nil
}

func (c *cli) Decode(out *clirun.Output) (*clirun.Result, error) {
	res, err := decodeResult(out.Stdout, out.Stderr, out.Err)
	if err != nil {
		return nil, err
	}
	res.JSON = redactLogin(res.JSON)
	return res, nil
}

// decodeResult reads what a run printed into its result, or the reason it
// has none.
func decodeResult(stdout, stderr []byte, runErr error) (*clirun.Result, error) {
	var res result
	decodeErr := json.Unmarshal(stdout, &res)
	switch {
	// Before the exit status: Claude Code exits 1 on an API error, and
	// still prints the result that says which.
	case decodeErr == nil && res.IsError && usageLimit(&res):
		return nil, fmt.Errorf("claudecli: claude %w: %s", clirun.ErrUsageLimit, clirun.Tail(res.Result, 500))
	case runErr != nil && sandboxFailure(string(stderr)+string(stdout)):
		return nil, fmt.Errorf("%w: %s", ErrNoSandbox, clirun.Tail(string(stderr)+string(stdout), 500))
	case runErr != nil:
		return nil, fmt.Errorf("claudecli: claude failed: %w: %s", runErr, clirun.Tail(string(stderr)+string(stdout), 2000))
	case decodeErr != nil:
		return nil, fmt.Errorf("claudecli: claude printed no result: %w: %s", decodeErr, clirun.Tail(string(stdout), 2000))
	case res.IsError:
		return nil, fmt.Errorf("claudecli: claude reported an error (%s): %s", res.Subtype, clirun.Tail(res.Result, 2000))
	case len(res.StructuredOutput) == 0 || string(res.StructuredOutput) == "null":
		return nil, fmt.Errorf("claudecli: claude produced no structured output (%s): %s", res.Subtype, clirun.Tail(res.Result, 2000))
	}

	models := make([]string, 0, len(res.ModelUsage))
	for m := range res.ModelUsage {
		models = append(models, m)
	}
	slices.Sort(models)

	tokens := 0
	for _, raw := range res.ModelUsage {
		var m modelTokens
		if json.Unmarshal(raw, &m) == nil {
			tokens += m.InputTokens + m.OutputTokens + m.CacheReadInputTokens + m.CacheCreationInputTokens
		}
	}
	if tokens == 0 {
		tokens = res.Usage.total()
	}
	// Tokens include cache reads, because they still draw on a
	// subscription's usage, just at a discount.
	return &clirun.Result{JSON: res.StructuredOutput, Models: models, Tokens: tokens}, nil
}

// args builds the `claude -p` command line.
//
// --setting-sources "" keeps out the user's and the project's settings,
// CLAUDE.md, hooks and plugins, all of which would otherwise sit alongside
// the persona as instructions slop-review never chose -- a global
// CLAUDE.md that says "run slop-review before you're done" among them.
// MCP servers and slash commands are switched off for the same reason.
// Checked against Claude Code 2.1.309 by asking a run to list its tools
// and quote its instructions, and to write and connect out with its shell.
func (c *cli) args(req *clirun.Request) ([]string, error) {
	allowWrite := c.checks.Writable()
	for _, w := range allowWrite {
		if err := checkWritableRoot("writable root", w, req.RepoRoot); err != nil {
			return nil, err
		}
	}
	home, _ := os.UserHomeDir()
	logins, err := loginDirs(req.RepoRoot, os.Getenv)
	if err != nil {
		return nil, err
	}
	settings, err := sandboxSettings(req.RepoRoot, allowWrite, readDenied(req.RepoRoot, home, os.Getenv("CLAUDE_CONFIG_DIR"), logins))
	if err != nil {
		return nil, err
	}
	a := []string{
		"-p",
		"--dangerously-skip-permissions",
		"--output-format", "json",
		"--json-schema", string(req.Schema),
		"--tools", tools,
		"--add-dir", req.RepoRoot,
		"--setting-sources", "",
		"--settings", settings,
		"--strict-mcp-config",
		"--disable-slash-commands",
		"--no-session-persistence",
	}
	if req.Model != "" {
		a = append(a, "--model", req.Model)
	}
	if req.ReasoningEffort != "" {
		a = append(a, "--effort", req.ReasoningEffort)
	}
	return a, nil
}

// sandboxSettings is the --settings JSON every run is held to.
//
// The sandbox already lets the shell write only to its working directory
// and the --add-dir directories, so the repository is the one write to take
// back. Not "/": Claude Code keeps its own per-command bookkeeping under
// the system temp dir, and denying that makes every shell result end in an
// "Operation not permitted" the model then has to reason about. An empty
// allowedDomains on its own denies nothing, hence deniedDomains.
//
// allowWrite (build caches, under Checks) is what lets `go build` work;
// it is added alongside denyWrite, which still covers the repository.
//
// denyRead (secret-shaped files and credential stores, see readDenied) is
// held twice: by the sandbox for the shell, and by permission rules for the
// file tools, which the sandbox doesn't govern. Both still hold with
// permissions skipped (checked against Claude Code 2.1.319).
func sandboxSettings(repoRoot string, allowWrite, denyRead []string) (string, error) {
	filesystem := map[string]any{"denyWrite": []string{repoRoot}}
	if len(allowWrite) > 0 {
		filesystem["allowWrite"] = allowWrite
	}
	settings := map[string]any{"autoMemoryEnabled": false}
	if len(denyRead) > 0 {
		filesystem["denyRead"] = denyRead
		settings["permissions"] = map[string]any{"deny": readDenyRules(denyRead)}
	}
	settings["sandbox"] = map[string]any{
		"enabled":                  true,
		"failIfUnavailable":        true,
		"allowUnsandboxedCommands": false,
		"filesystem":               filesystem,
		"network": map[string]any{
			"allowedDomains": []string{},
			"deniedDomains":  []string{"*"},
		},
	}
	b, err := json.Marshal(settings)
	if err != nil {
		return "", fmt.Errorf("claudecli: settings: %w", err)
	}
	return string(b), nil
}

// loginEnv are the credential-shaped variables claude itself signs in with,
// so they survive secretShaped.
var loginEnv = []string{"CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN"}

// secretShapedParts mark a variable as a credential, as Codex's default
// shell_environment_policy does. Callers load the repo's .env before
// running slop-review, so without this the review's shell would hold the
// report token and every API key there, and a diff that talks the model
// into quoting `env` would carry them out in a finding.
var secretShapedParts = []string{"KEY", "SECRET", "TOKEN", "PASSWORD", "PASSWD", "CREDENTIAL"}

func secretShaped(name string) bool {
	if slices.Contains(loginEnv, name) {
		return false
	}
	upper := strings.ToUpper(name)
	// GIT_CONFIG_KEY_<n> names a git setting, not a credential; dropping it
	// while GIT_CONFIG_COUNT stays makes every git command fail.
	if strings.HasPrefix(upper, "GIT_CONFIG_KEY_") {
		return false
	}
	if strings.HasPrefix(upper, "SLOP_REVIEW_") {
		return true
	}
	return slices.ContainsFunc(secretShapedParts, func(p string) bool { return strings.Contains(upper, p) })
}

func (c *cli) Env() []string {
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return parentSessionVar(name) || secretShaped(name)
	})
	// Belt and braces with autoMemoryEnabled: a review has nothing to
	// remember, and memory lives outside the sandbox's reach.
	env = append(env, "CLAUDE_CODE_DISABLE_AUTO_MEMORY=1")
	return append(env, c.checks.Env()...)
}

// usageLimitPhrases are Claude Code's wordings of a plan's limit ("Claude
// AI usage limit reached", "You've hit your weekly limit", "5-hour limit
// reached"). A context or recursion limit is something else.
var usageLimitPhrases = []string{"usage limit", "hit your", "-hour limit", "weekly limit"}

// usageLimit reports whether an error result is the plan's limit. Only an
// API-level error counts: one of the error_* subtypes (max turns, an error
// during execution) carries the model's own text, which could be about
// rate limits in the code under review. The limit message is short; a
// long result is the model talking.
func usageLimit(res *result) bool {
	if strings.HasPrefix(res.Subtype, "error_") || len(res.Result) > 300 {
		return false
	}
	msg := strings.ToLower(res.Result)
	return strings.Contains(msg, "limit") && slices.ContainsFunc(usageLimitPhrases, func(p string) bool { return strings.Contains(msg, p) })
}

// sandboxFailure spots Claude Code refusing to start because
// failIfUnavailable found no sandbox.
func sandboxFailure(out string) bool {
	l := strings.ToLower(out)
	return strings.Contains(l, "sandbox") && (strings.Contains(l, "unavailable") || strings.Contains(l, "bubblewrap") || strings.Contains(l, "bwrap"))
}

// checkWritableRoot refuses a writable directory that would expose the
// repository, or that claude would resolve against its own working
// directory.
func checkWritableRoot(kind, root, repo string) error {
	if !filepath.IsAbs(root) {
		return fmt.Errorf("claudecli: %s %q must be absolute", kind, root)
	}
	if clirun.ExposesRepo(root, repo) {
		return fmt.Errorf("claudecli: %s %q would make the repository %q writable", kind, root, repo)
	}
	return nil
}
