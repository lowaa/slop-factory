// Package mergeguard is slop-bot's merge-flag guard: defence in depth
// behind the briefing's instruction that an agent on a ticket without
// AutoMerge stops at ready-to-merge. A harness's pre-tool hook runs
// `slop-bot hook pre-tool` before each shell command; the daemon classifies
// the command and refuses one that merges (or pushes to the default branch)
// until the user has authorised it.
//
// Detection is advisory, like the agent token it rests on: an agent with a
// shell can always reach a merge the classifier can't see.
// slop-bot/docs/merge_guard.md lists the known ways round it, and which
// harnesses enforce the guard.
package mergeguard

import (
	"bytes"
	"context"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"

	"github.com/lowaa/slop-factory/harness"
)

// Kind is what sort of merge a tool call was found to be.
type Kind string

// Kinds of merge.
const (
	// KindPRMerge is a forge CLI's merge: `gh pr merge`, `glab mr merge`.
	KindPRMerge Kind = "pr_merge"
	// KindAPIMerge is a merge through a forge's API: `gh api`, or curl.
	KindAPIMerge Kind = "api_merge"
	// KindPushDefault is a push that lands on a default branch.
	KindPushDefault Kind = "push_default"
	// KindPushUnknown is a push whose destination can't be told from the
	// command (a variable, say): it may be the default branch.
	KindPushUnknown Kind = "push_unknown"
	// KindTool is a non-shell tool named as a merge (an MCP server's).
	KindTool Kind = "merge_tool"
	// KindSelfAuthorise is an agent's own `slop-bot tell --merge`.
	KindSelfAuthorise Kind = "self_authorise"
	// KindOpaque is a command the classifier can't take apart (a parse
	// failure, a script fed to a shell's stdin) that mentions a merge or a
	// push.
	KindOpaque Kind = "opaque"
)

// Finding is a tool call classified as a merge.
type Finding struct {
	Kind Kind `json:"kind"`
	// Detail says what was found, for the agent and the log.
	Detail string `json:"detail"`
	// Targets are the pull requests the command merges, every one of them,
	// whatever merge it was found to be first.
	Targets []*Target `json:"targets,omitempty"`
}

// Git runs git; *gitx.Git is one.
type Git interface {
	Run(ctx context.Context, dir string, args ...string) (string, error)
}

// Classifier tells merges from other tool calls.
type Classifier struct {
	git Git
}

// NewClassifier returns a classifier that asks git, in the command's
// directory, for the current branch and the remote's default branch.
func NewClassifier(git Git) *Classifier { return &Classifier{git: git} }

// mergeTool matches an MCP tool whose own name (without its server) is a
// merging verb: GitHub's merge_pull_request, GitLab's merge_merge_request
// or accept_merge_request, an auto-merge switch. A tool that only reads or
// opens a merge request (get_merge_request, create_merge_request) isn't
// one. Its arguments aren't looked at.
var mergeTool = regexp.MustCompile(`(?i)^(merge_(pull_request|merge_request|branch|pr|mr)|accept_merge_request|enable_.*auto_?merge|enqueue_pull_request)s?$`)

// Classify returns the merge call is, or nil when it isn't one. The call is
// in the canonical form every harness's adapter reads its own into, so
// nothing here knows a harness's tool names.
func (c *Classifier) Classify(ctx context.Context, call *harness.Call) *Finding {
	switch {
	case call.Kind == harness.CallShell:
		return c.Command(ctx, call.Cwd, call.Command)
	case call.Kind == harness.CallMCP && mergeTool.MatchString(call.Tool):
		return &Finding{Kind: KindTool, Detail: fmt.Sprintf("the tool %s of the MCP server %s", call.Tool, call.Server)}
	}
	return nil
}

// Command classifies a shell command run in cwd.
func (c *Classifier) Command(ctx context.Context, cwd, command string) *Finding {
	s := &scan{c: c, ctx: ctx, dir: cwd, src: command}
	s.script(command, 0)
	if s.found != nil {
		s.found.Targets = s.targets
	}
	return s.found
}

// maxDepth bounds `bash -c "bash -c ..."` and eval nesting.
const maxDepth = 4

// mentions is the fallback test for a command that can't be taken apart:
// anything that names a merge or a push is treated as one. It is crude on
// purpose; only the paths where the parse gives up reach it.
var mentions = regexp.MustCompile(`(?i)\b(merge|push)`)

// scan is one classification: it walks the parsed command in source order,
// tracking `cd`, and stops at the first merge.
type scan struct {
	c   *Classifier
	ctx context.Context
	dir string
	// dirUnknown is set once a computed `cd` or `git -C` leaves the
	// directory unknown: the current branch can't be read there.
	dirUnknown bool
	// switched is set once the command checks out another branch before
	// its push: the branch the hook sees isn't the one pushed.
	switched bool
	src      string
	found    *Finding
	targets  []*Target
}

func (s *scan) find(kind Kind, detail string) {
	s.findPR(kind, detail, nil)
}

// findPR is find for a pull request merge of target.
func (s *scan) findPR(kind Kind, detail string, target *Target) {
	if s.found == nil {
		s.found = &Finding{Kind: kind, Detail: detail}
	}
	if target != nil {
		s.targets = append(s.targets, target)
	}
}

// opaque falls back to mentions when the scan can't take a command apart.
// It looks at the whole command line, not just the computed word: in
// `ACTION=push; git $ACTION origin main` the word is innocent, the line
// isn't.
func (s *scan) opaque(why string) {
	if mentions.MatchString(s.src) {
		s.find(KindOpaque, why+", and it mentions a merge or a push")
	}
	if prMergeMention.MatchString(s.src) {
		// Whatever else the command merges, the guard can't say this part
		// merges only the ticket's own pull request.
		s.targets = append(s.targets, &Target{Unknown: why})
	}
}

// prMergeMention is a command line that may merge a pull request.
var prMergeMention = regexp.MustCompile(`(?i)\b(pr|mr)\s+merge\b|/merges?\b|merge_requests|mergePullRequest|enablePullRequestAutoMerge|enqueuePullRequest|mergeBranch`)

func (s *scan) script(src string, depth int) {
	if depth > maxDepth {
		s.opaque("the command nests shells too deeply to follow")
		return
	}
	f, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(src), "")
	if err != nil {
		s.opaque("the command doesn't parse")
		return
	}
	// The whole command, not up to its first merge: each pull request it
	// merges is held to the ticket's own (Finding.Targets).
	syntax.Walk(f, func(n syntax.Node) bool {
		if call, ok := n.(*syntax.CallExpr); ok && len(call.Args) > 0 {
			s.call(call, depth)
		}
		return true
	})
}

// word is one argument: its value when it is a literal the scan can read,
// and the node for the fallbacks when it isn't.
type word struct {
	val  string
	ok   bool
	node *syntax.Word
}

func words(ws []*syntax.Word) []word {
	out := make([]word, 0, len(ws))
	for _, w := range ws {
		v, ok := literal(w)
		out = append(out, word{val: v, ok: ok, node: w})
	}
	return out
}

// literal is w's value when nothing in it expands at run time: quotes and
// escapes are resolved (so `pu\sh` and `"push"` are push), but a variable or
// a command substitution makes it unknown.
func literal(w *syntax.Word) (string, bool) {
	var b strings.Builder
	for _, part := range w.Parts {
		switch p := part.(type) {
		case *syntax.Lit:
			b.WriteString(unescape(p.Value, ""))
		case *syntax.SglQuoted:
			if p.Dollar {
				return "", false // $'...' has escapes of its own; no branch is written so
			}
			b.WriteString(p.Value)
		case *syntax.DblQuoted:
			for _, inner := range p.Parts {
				lit, ok := inner.(*syntax.Lit)
				if !ok {
					return "", false
				}
				b.WriteString(unescape(lit.Value, "$`\\\""))
			}
		default:
			return "", false
		}
	}
	return b.String(), true
}

// unescape resolves backslashes as the shell does: outside quotes (only
// "") one escapes any character; inside double quotes only those in only.
// A backslash-newline is a line continuation either way.
func unescape(s, only string) string {
	if !strings.Contains(s, "\\") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			next := s[i+1]
			switch {
			case next == '\n':
				i++
				continue
			case only == "" || strings.IndexByte(only, next) >= 0:
				b.WriteByte(next)
				i++
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func printed(n syntax.Node) string {
	var b bytes.Buffer
	_ = syntax.NewPrinter().Print(&b, n)
	return b.String()
}

func (s *scan) call(call *syntax.CallExpr, depth int) {
	argv := unwrap(words(call.Args))
	if len(argv) == 0 {
		return
	}
	if !argv[0].ok {
		s.opaque("the command it runs is computed")
		return
	}
	args := argv[1:]
	if strings.ContainsAny(argv[0].val, " \t\n") {
		// A command line in one word: `env -S "gh pr merge"`.
		s.script(argv[0].val, depth+1)
		return
	}
	switch name := path.Base(argv[0].val); name {
	case "cd", "pushd":
		s.cd(args)
	case "git":
		s.git(args)
	case "gh":
		s.gh(args)
	case "glab":
		s.glab(args)
	case "slop-bot":
		s.slopBot(args)
	case "curl", "wget", "http", "https", "xh":
		s.httpClient(name, args)
	case "eval":
		s.eval(call, args, depth)
	default:
		if isShell(name) {
			s.shell(args, depth)
		}
	}
}

// eval follows `eval <words>` into the command line they make.
func (s *scan) eval(call *syntax.CallExpr, args []word, depth int) {
	parts := make([]string, 0, len(args))
	for _, a := range args {
		if !a.ok {
			s.opaque("eval runs a computed command")
			return
		}
		parts = append(parts, a.val)
	}
	s.script(strings.Join(parts, " "), depth+1)
}

func (s *scan) cd(args []word) {
	for _, a := range args {
		if !a.ok {
			s.dirUnknown = true
			return
		}
		if strings.HasPrefix(a.val, "-") && a.val != "-" {
			continue
		}
		s.dir = joinDir(s.dir, a.val)
		return
	}
}

func joinDir(dir, to string) string {
	if filepath.IsAbs(to) || dir == "" {
		return to
	}
	return filepath.Join(dir, to)
}

var shells = []string{"bash", "sh", "zsh", "dash", "ksh", "mksh", "ash", "fish"}

func isShell(name string) bool { return slices.Contains(shells, name) }

// shell follows `bash -c "<script>"` into the script. A shell reading its
// script from stdin (`echo ... | bash`, a heredoc) can't be followed, so the
// whole command falls back to mentions. A script file isn't read: a known
// bypass.
func (s *scan) shell(args []word, depth int) {
	cflag := false
	i := 0
	for ; i < len(args); i++ {
		a := args[i]
		if !a.ok {
			break
		}
		if a.val == "--" || a.val == "-" {
			i++
			break
		}
		if strings.HasPrefix(a.val, "--") {
			continue
		}
		if len(a.val) > 1 && (a.val[0] == '-' || a.val[0] == '+') {
			cflag = cflag || strings.ContainsRune(a.val, 'c')
			if strings.ContainsAny(a.val, "oO") {
				i++ // -o pipefail
			}
			continue
		}
		break
	}
	switch {
	case cflag && i < len(args):
		if !args[i].ok {
			s.opaque("the script given to the shell is computed")
			return
		}
		s.script(args[i].val, depth+1)
	case i >= len(args):
		s.opaque("it feeds a script to a shell's stdin")
	}
}

// wrapper is a command that runs its arguments as another command: values
// are its options that take a separate argument, and positionals how many
// arguments come before the command (timeout's duration).
type wrapper struct {
	values      []string
	positionals int
	// assignments skips NAME=value words (env).
	assignments bool
}

var wrappers = map[string]wrapper{
	"env":      {values: []string{"-u", "--unset", "-C", "--chdir"}, assignments: true},
	"sudo":     {values: []string{"-u", "--user", "-g", "--group", "-C", "-D", "--chdir", "-h", "--host", "-p", "--prompt", "-r", "--role", "-t", "--type", "-U", "--other-user", "-T", "--command-timeout"}},
	"doas":     {values: []string{"-u", "-C"}},
	"command":  {},
	"builtin":  {},
	"exec":     {values: []string{"-a"}},
	"nohup":    {},
	"setsid":   {},
	"time":     {values: []string{"-f", "--format", "-o", "--output"}},
	"nice":     {values: []string{"-n", "--adjustment"}},
	"ionice":   {values: []string{"-c", "--class", "-n", "--classdata", "-p", "--pid"}},
	"timeout":  {values: []string{"-s", "--signal", "-k", "--kill-after"}, positionals: 1},
	"stdbuf":   {values: []string{"-i", "-o", "-e"}},
	"chronic":  {},
	"unbuffer": {},
	// -i, -e, --replace, --eof and --max-lines take their value only when
	// it's attached, so they aren't listed.
	"xargs": {values: []string{"-I", "-n", "--max-args", "-P", "--max-procs", "-d", "--delimiter", "-a", "--arg-file",
		"-L", "-s", "--max-chars", "-E"}},
}

// unwrap strips wrappers (`env FOO=1 sudo -u me git push`) down to the
// command they run.
func unwrap(argv []word) []word {
	for len(argv) > 0 && argv[0].ok {
		name := path.Base(argv[0].val)
		w, ok := wrappers[name]
		if !ok {
			return argv
		}
		if name == "command" && len(argv) > 1 && (argv[1].val == "-v" || argv[1].val == "-V") {
			return nil // it looks the command up; it doesn't run it
		}
		i := w.skip(argv) + w.positionals
		if i > len(argv) {
			return nil
		}
		argv = argv[i:]
	}
	return argv
}

// skip is the index in argv (the wrapper first) past the wrapper's own
// options and assignments.
func (w *wrapper) skip(argv []word) int {
	i := 1
	for i < len(argv) && (argv[i].ok || w.assignments && computedAssignment(argv[i].node)) {
		if !argv[i].ok {
			i++ // NAME="$X": still an assignment
			continue
		}
		a := argv[i].val
		switch {
		case a == "--":
			return i + 1
		case strings.HasPrefix(a, "-") && (len(a) > 1 || w.assignments): // env's bare - is its -i
			if slices.Contains(w.values, a) {
				i++
			}
		case !w.assignments || !strings.Contains(a, "="):
			return i
		}
		i++
	}
	return i
}

// computedAssignment reports whether w is NAME=<something computed>, as
// in `env GIT_SSH_COMMAND="ssh -i $KEY" git push`.
func computedAssignment(w *syntax.Word) bool {
	if w == nil || len(w.Parts) == 0 {
		return false
	}
	lit, ok := w.Parts[0].(*syntax.Lit)
	if !ok {
		return false
	}
	name, _, found := strings.Cut(lit.Value, "=")
	return found && assignName.MatchString(name)
}

var assignName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// slopBot refuses the agent authorising its own merge: `slop-bot tell
// <agent> --merge`, or a bare "merge", run from the agent's shell with the
// token stripped (`env -u SLOP_BOT_AGENT_TOKEN ...`), reaches the daemon as
// the user. The token is advisory, but this one is cheap to close.
func (s *scan) slopBot(args []word) {
	i := firstPositional(args, []string{"--config"})
	if i < 0 || args[i].val != "tell" {
		return
	}
	rest := args[i+1:]
	for _, a := range rest {
		if !a.ok || a.val == "--merge" || strings.HasPrefix(a.val, "--merge=") {
			s.find(KindSelfAuthorise, "slop-bot tell --merge from an agent's shell")
			return
		}
	}
	if len(rest) > 0 && saysMerge(rest[len(rest)-1].val) {
		s.find(KindSelfAuthorise, "slop-bot tell <agent> merge from an agent's shell")
	}
}

// saysMerge is agents.SaysMerge: a whole message of just "merge".
func saysMerge(text string) bool {
	return strings.EqualFold(strings.TrimRight(strings.TrimSpace(text), ".!"), "merge")
}
