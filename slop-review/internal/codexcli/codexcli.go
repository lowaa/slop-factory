// Package codexcli runs one prompt through `codex exec` and returns its
// structured final message. Codex runs its own agent loop and tools; this
// package only decides what it may do (read-only, no network, no skills)
// and what shape it must answer in.
package codexcli

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/lowaa/slop-factory/slop-review/internal/clirun"
)

// permissionProfile names the profile every run is held to.
const permissionProfile = "slop-review"

type Options struct {
	// Command is the codex executable; tests point it at a fake. Defaults
	// to "codex".
	Command string
	// Home is the isolated CODEX_HOME runs use (see PrepareIsolatedHome).
	// Empty uses whatever CODEX_HOME the process inherited.
	Home string
	// Timeout bounds one Exec. Zero means only ctx bounds it.
	Timeout time.Duration
	// Checks lets the shell build and run tests; nil for read-only.
	Checks *clirun.Checks
}

// New returns a runner of `codex exec`.
func New(opts *Options, logHandler slog.Handler) *clirun.Runner {
	return clirun.New(newCLI(opts), &clirun.Options{Command: opts.Command, Timeout: opts.Timeout}, logHandler)
}

// cli is Codex's side of a clirun.Runner.
type cli struct {
	home   string
	checks *clirun.Checks
}

func newCLI(opts *Options) *cli { return &cli{home: opts.Home, checks: opts.Checks} }

func (c *cli) Name() string { return "codex" }

func (c *cli) LoginStatusArgs() []string { return []string{"login", "status"} }

// LoggedIn has nothing to read: `codex login status` says it with its exit
// status.
func (c *cli) LoggedIn([]byte) bool { return true }

func (c *cli) LoginHint() string {
	return "run `codex login` (the login is read from $CODEX_HOME, default ~/.codex)"
}

// finalMessage is where in the scratch directory Codex writes its answer.
func finalMessage(scratch string) string { return filepath.Join(scratch, "final.json") }

func (c *cli) Prepare(req *clirun.Request, scratch string) (*clirun.Invocation, error) {
	schemaPath := filepath.Join(scratch, "schema.json")
	if err := os.WriteFile(schemaPath, req.Schema, 0o600); err != nil {
		return nil, fmt.Errorf("codexcli: write schema: %w", err)
	}
	return &clirun.Invocation{Args: c.args(req, schemaPath, finalMessage(scratch)), Dir: req.RepoRoot, MergeOutput: true}, nil
}

func (c *cli) Decode(out *clirun.Output) (*clirun.Result, error) {
	transcript := string(out.Stdout)
	blob, readErr := os.ReadFile(finalMessage(out.Scratch))
	switch {
	case usageLimit(out.Err, transcript):
		return nil, fmt.Errorf("codexcli: codex %w: %w: %s", clirun.ErrUsageLimit, out.Err, clirun.Tail(transcript, 2000))
	case out.Err != nil:
		return nil, fmt.Errorf("codexcli: codex exec failed: %w: %s", out.Err, clirun.Tail(transcript, 2000))
	case readErr != nil:
		return nil, fmt.Errorf("codexcli: codex produced no final message: %w: %s", readErr, clirun.Tail(transcript, 2000))
	}
	res := &clirun.Result{JSON: blob, Tokens: tokensUsed(transcript)}
	model, effort := bannerFields(transcript)
	if model != "" {
		res.Models = []string{model}
	}
	res.Effort = effort
	return res, nil
}

// args builds the `codex exec` command line.
//
// The sandbox is a permission profile set through -c, never -s/--sandbox:
// a `default_permissions` profile beats `sandbox_mode`, so a profile set
// anywhere else would silently override a plain sandbox mode.
//
// The sandbox only governs Codex's shell. Everything else that could reach
// outside it -- MCP servers from the user's config, ChatGPT apps, plugins,
// web search -- is switched off, and so is the skill catalogue, which
// Codex reinstalls into CODEX_HOME on every start and would otherwise
// offer the model a review rubric of its own. Checked against codex 0.154
// by asking a run to list its tools and skills: what is left is the shell.
func (c *cli) args(req *clirun.Request, schemaPath, outPath string) []string {
	a := []string{"exec", "--color", "never"}
	a = append(a, c.isolationFlags()...)
	a = append(a,
		"-C", req.RepoRoot,
		"--output-schema", schemaPath,
		"-o", outPath,
	)
	a = append(a, modelFlags(req.Model, req.ReasoningEffort)...)
	// "-" reads the prompt from stdin.
	return append(a, "-")
}

// isolationFlags are what every run is held to: see args for why each is
// there.
func (c *cli) isolationFlags() []string {
	a := []string{
		// Nothing a review run writes under CODEX_HOME is worth keeping.
		"--ephemeral",
		// Login still comes from CODEX_HOME; only config.toml is skipped.
		"--ignore-user-config",
		"-c", "skills.include_instructions=false",
		"--disable", "apps",
		"--disable", "plugins",
		"--disable", "image_generation",
		"-c", `web_search="disabled"`,
		"-c", `approval_policy="never"`,
	}
	return append(a, sandboxFlags(c.checks.Writable())...)
}

// modelFlags leaves the model and effort to Codex's own config when empty.
func modelFlags(model, effort string) []string {
	var a []string
	if model != "" {
		a = append(a, "-m", model)
	}
	if effort != "" {
		a = append(a, "-c", fmt.Sprintf("model_reasoning_effort=%q", effort))
	}
	return a
}

// sandboxFlags are the -c overrides that hold a run to the read-only,
// offline profile, shared with `codex sandbox` so the e2e test exercises
// the exact policy a review gets.
//
// The profile also writes to writable (under run-checks, the run's scratch
// temp dir and build caches), because without them even `go build` fails
// creating its work dir. Not Codex's ":tmpdir": that is the system
// temp dir, which can contain the repository. The filesystem override must
// be the inline-table form: the dotted and list forms do not parse.
func sandboxFlags(writable []string) []string {
	flags := []string{
		"-c", fmt.Sprintf(`permissions.%s.extends=":read-only"`, permissionProfile),
		"-c", fmt.Sprintf(`permissions.%s.network.enabled=false`, permissionProfile),
	}
	entries := make([]string, 0, len(writable))
	for _, root := range writable {
		if q, ok := tomlString(root); ok {
			entries = append(entries, q+`="write"`)
		}
	}
	if len(entries) > 0 {
		flags = append(flags, "-c", fmt.Sprintf("permissions.%s.filesystem={%s}", permissionProfile, strings.Join(entries, ",")))
	}
	return append(flags, "-c", fmt.Sprintf(`default_permissions=%q`, permissionProfile))
}

// tomlString quotes s as a TOML basic string. A path with control
// characters is refused rather than escaped: it is not a cache dir worth
// a sandbox hole.
func tomlString(s string) (string, bool) {
	for _, c := range s {
		if c < 0x20 || c == 0x7f {
			return "", false
		}
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`, true
}

func (c *cli) Env() []string {
	env := append(os.Environ(), c.checks.Env()...)
	if c.home != "" {
		// Appended last so it wins over an inherited CODEX_HOME.
		env = append(env, "CODEX_HOME="+c.home)
	}
	return env
}

var bannerRe = regexp.MustCompile(`(?m)^(?:model: (\S+)|reasoning effort: (\S+))\s*$`)

// bannerFields reads the header `codex exec` prints before it starts:
//
//	OpenAI Codex v0.154.0
//	--------
//	workdir: /repo
//	model: gpt-5.6-luna
//	reasoning effort: medium
func bannerFields(transcript string) (model, effort string) {
	for _, m := range bannerRe.FindAllStringSubmatch(transcript, -1) {
		switch {
		case m[1] != "" && model == "":
			model = m[1]
		case m[2] != "" && effort == "":
			effort = m[2]
		}
	}
	return model, effort
}

var tokensUsedRe = regexp.MustCompile(`(?m)^tokens used\s*\n\s*([\d,]+)\s*$`)

// tokensUsed reads the count `codex exec` ends its transcript with:
//
//	tokens used
//	11,720
//
// The last one wins; 0 when there is none, since a missing count must not
// fail an otherwise good review.
func tokensUsed(transcript string) int {
	ms := tokensUsedRe.FindAllStringSubmatch(transcript, -1)
	if len(ms) == 0 {
		return 0
	}
	n, err := strconv.Atoi(strings.ReplaceAll(ms[len(ms)-1][1], ",", ""))
	if err != nil {
		return 0
	}
	return n
}

// tokensUsedTailRe is the token count when it closes the transcript.
var tokensUsedTailRe = regexp.MustCompile(`(?:^|\n)tokens used\s*\n\s*[\d,]+\s*$`)

// usageLimit reports whether Codex gave up on its plan's usage limit. It
// ends a failed turn with
//
//	ERROR: You've hit your usage limit. ...
//	tokens used
//	11,720
//
// where the count is optional. Only that last line is Codex's own: anything
// earlier may be the model or a command quoting the code under review. A
// killed run prints no such line, so its last one is not Codex's either.
func usageLimit(runErr error, transcript string) bool {
	var exitErr *exec.ExitError
	if !errors.As(runErr, &exitErr) || !exitErr.Exited() {
		return false
	}
	s := strings.TrimSpace(tokensUsedTailRe.ReplaceAllString(transcript, ""))
	last := s[strings.LastIndexByte(s, '\n')+1:]
	return strings.HasPrefix(last, "ERROR: ") && strings.Contains(strings.ToLower(last), "usage limit")
}
