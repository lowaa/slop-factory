// Package claudecode is the claude-code/stream-json harness: Claude Code run
// as `claude -p` with stream-json input and output, one long-lived process
// per conversation.
package claudecode

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/google/uuid"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/adapter"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/rpcdriver"
	"github.com/lowaa/slop-factory/slop-bot/internal/shellwords"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// Name and Driver, as the config and tickets spell them.
const (
	Name   = "claude-code"
	Driver = "stream-json"
)

// Harness runs Claude Code.
type Harness struct {
	adapter.Base
	// PreToolHook, when set, is the command (an argv) Claude Code runs
	// before each Bash or MCP tool call: slop-bot's merge guard, `slop-bot
	// hook pre-tool`. It goes in through --settings, which adds to the
	// user's own settings for this session only: nothing is written to
	// their files or the worktree.
	PreToolHook []string
	// Gate, when set, is the merge guard, asked again of each permission
	// request before a person is: a merge the hook let through is still
	// denied, never put to the user.
	Gate harness.ToolGate
}

// Name implements harness.AIHarness.
func (h *Harness) Name() string { return Name }

// Driver implements harness.AIHarness.
func (h *Harness) Driver() string { return Driver }

// Capabilities implements harness.AIHarness.
func (h *Harness) Capabilities() harness.Capabilities {
	return harness.Capabilities{MidTurnSteer: true, OutlivesDaemon: h.Hosted()}
}

// Features implements harness.AIHarness.
func (h *Harness) Features() *harness.Features {
	f := &harness.Features{Transcripts: h.Transcripts}
	if h.Hosted() {
		f.Adopt = h.adopt
	}
	return f
}

// adopt is Features' Adopt: the session's codec comes back from the
// handoff, but for the harness's own parts of it.
func (h *Harness) adopt(ctx context.Context, agent ident.AgentID, _ string) (harness.Conversation, error) {
	return h.AdoptRPC(ctx, agent, &rpcdriver.Options{
		Harness: Name, Driver: Driver, Codec: h.bareCodec(), Logger: h.Logger, Clock: h.Clock, Tested: Descriptor.Tested,
	})
}

// Start implements harness.AIHarness.
func (h *Harness) Start(ctx context.Context, ws *harness.Workspace, resume *harness.ConversationRef) (harness.Conversation, error) {
	bin, err := h.LookPath(Descriptor)
	if err != nil {
		return nil, err
	}
	id := uuid.NewString()
	session := []string{"--session-id", id}
	if resume != nil {
		id = resume.ID
		session = []string{"--resume", id}
	}
	// --permission-prompt-tool stdio has Claude Code ask slop-bot what it
	// would ask a person at its terminal (permissions.go); without it, -p
	// refuses those calls. The hand-over's TUI asks the person in it.
	args := append([]string{
		"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--permission-prompt-tool", "stdio",
	}, session...)
	common, err := h.common(ws)
	if err != nil {
		return nil, err
	}
	args = append(args, common...)
	env := h.env(ws)
	spec := &harness.LaunchSpec{Path: bin, Args: args, Env: env, Dir: ws.Dir}
	return rpcdriver.Start(ctx, &rpcdriver.Options{
		Harness: Name, Driver: Driver, Codec: h.codec(id, ws), Spec: spec,
		Logger: h.Logger, Clock: h.Clock, Tested: Descriptor.Tested, Launch: h.Launcher(ws.Agent),
		Attach: func(id string) *harness.LaunchSpec {
			return &harness.LaunchSpec{Path: bin, Args: append([]string{"--resume", id}, common...), Env: env, Dir: ws.Dir}
		},
	})
}

func (h *Harness) codec(id string, ws *harness.Workspace) *codec {
	c := h.bareCodec()
	c.id, c.by, c.cwd = id, ident.AgentPrincipal(ws.Agent, ws.Ticket), ws.Dir
	return c
}

// bareCodec is a codec with the harness's parts of its configuration: a
// start or a handoff gives it the rest.
func (h *Harness) bareCodec() *codec {
	return &codec{permissions: permissions{gate: h.Gate, call: Descriptor.Call, logger: h.Logger}}
}

// common are the flags the programmatic session and its TUI hand-over share,
// so an attached person runs the same agent: same model, permissions,
// briefing, directories and merge guard.
func (h *Harness) common(ws *harness.Workspace) ([]string, error) {
	var args []string
	if len(h.PreToolHook) > 0 {
		settings, err := h.hookSettings()
		if err != nil {
			return nil, err
		}
		args = append(args, "--settings", settings)
	}
	if ws.Permissive {
		args = append(args, "--dangerously-skip-permissions")
	}
	if ws.Model != "" {
		args = append(args, "--model", ws.Model)
	}
	if ws.Effort != "" {
		args = append(args, "--effort", ws.Effort)
	}
	briefing, err := briefingArgs(ws)
	if err != nil {
		return nil, err
	}
	args = append(args, briefing...)
	for _, d := range ws.ExtraDirs {
		args = append(args, "--add-dir", d)
	}
	return args, nil
}

// maxArg is the longest one argument Linux passes to exec (MAX_ARG_STRLEN,
// 128KiB with its NUL); a longer one fails the whole exec with E2BIG.
const maxArg = 128<<10 - 1

// briefingArgs give the briefing by its file where there is one: on argv
// it is visible in /proc/*/cmdline to every user on the host, and held to
// maxArg. Without a file the text goes on argv, refused here if too long
// rather than as an exec failure that doesn't say why.
func briefingArgs(ws *harness.Workspace) ([]string, error) {
	if ws.BriefingFile != "" {
		if _, err := os.Stat(ws.BriefingFile); err == nil {
			return []string{"--append-system-prompt-file", ws.BriefingFile}, nil
		}
	}
	switch {
	case ws.Briefing == "":
		return nil, nil
	case len(ws.Briefing) > maxArg:
		return nil, fmt.Errorf("claudecode: the briefing is too long to pass as an argument (%d bytes, at most %d) and has no file",
			len(ws.Briefing), maxArg)
	}
	return []string{"--append-system-prompt", ws.Briefing}, nil
}

// hookTimeout is the hook's bound in seconds, in Claude Code's units. The
// hook answers in milliseconds; this only stops a wedged one holding the
// turn for Claude Code's default of a minute.
const hookTimeout = 30

// hookSettings is the --settings JSON that runs PreToolHook before Bash and
// MCP tools, where a merge can be: a shell command, or a forge's MCP tool.
func (h *Harness) hookSettings() (string, error) {
	hook, err := shellwords.Command(h.PreToolHook)
	if err != nil {
		return "", fmt.Errorf("claudecode: quoting the pre-tool hook: %w", err)
	}
	type command struct {
		Type    string `json:"type"`
		Command string `json:"command"`
		Timeout int    `json:"timeout"`
	}
	type matcher struct {
		Matcher string    `json:"matcher"`
		Hooks   []command `json:"hooks"`
	}
	b, err := json.Marshal(map[string]any{"hooks": map[string]any{"PreToolUse": []matcher{{
		Matcher: "Bash|mcp__.*",
		Hooks:   []command{{Type: "command", Command: hook, Timeout: hookTimeout}},
	}}}})
	return string(b), err
}

func (h *Harness) env(ws *harness.Workspace) []string {
	return h.Env(Descriptor, ws, map[string]string{
		// Without it a long command becomes a background task mid-turn, and
		// turn boundaries stop meaning "the agent is done for now".
		"CLAUDE_CODE_DISABLE_BACKGROUND_TASKS": "1",
	})
}
