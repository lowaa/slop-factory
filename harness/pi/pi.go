// Package pi is the pi/rpc harness: pi run as `pi --mode rpc`, one
// long-lived process per conversation, speaking JSONL commands and events.
//
// It runs on the user's own pi configuration (~/.pi/agent: login, settings,
// extensions, skills, trust decisions). The rpc protocol covers turns,
// steering, abort and state, and the agent reaches slop-bot through its
// CLI; the one extension of slop-bot's own is the merge guard's
// (merge_guard.ts), loaded with -e, which project trust doesn't gate.
package pi

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/adapter"
	"github.com/lowaa/slop-factory/harness/rpcdriver"
)

// Name and Driver, as the config and tickets spell them.
const (
	Name   = "pi"
	Driver = "rpc"
)

// DefaultModel is the model used when neither the workspace nor the Harness
// names one. --model is always passed because pi's own configured default
// can be one the user's login doesn't serve (the spike's gpt-5.5 was
// rejected on this ChatGPT plan), and an agent that fails its first request
// is worse than one on a known-good model.
const DefaultModel = "openai/gpt-6.2-sol"

// Harness runs pi.
type Harness struct {
	adapter.Base
	// DefaultModel overrides the package's DefaultModel for workspaces that
	// name none, e.g. from the user's config.
	DefaultModel string
	// AgentDir, when set, is pi's config directory (PI_CODING_AGENT_DIR)
	// instead of the user's ~/.pi/agent. It is the hook for tier 2: a temp
	// directory whose models.json defines a custom provider pointing at the
	// scripted model server, e.g.
	//
	//	{"providers":{"scripted":{"baseUrl":"http://127.0.0.1:<port>/v1",
	//	  "api":"openai-completions","apiKey":"not-a-real-key",
	//	  "models":[{"id":"scripted-model-1","reasoning":true,"input":["text"],
	//	    "contextWindow":128000,"maxTokens":8192,
	//	    "cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0}}]}}}
	//
	// with the workspace's Model set to "scripted/scripted-model-1". Sessions
	// then live under that directory too. Production leaves it blank.
	AgentDir string
	// answered, when set, hears each of pi's answers to a prompt: the text
	// and its disposition ("started", "queued", ...). A test seam: a test
	// that must know pi has taken a steer before it lets the run go on has
	// nothing else to wait on, as pi shows a steer to nobody until its next
	// model call.
	answered func(text, disposition string)
	// PreToolHook, when set, is the command (an argv) pi runs before each
	// bash or MCP tool call, through slop-bot's extension: the merge guard,
	// `slop-bot hook pre-tool`. The extension is written beside the
	// briefing file, outside the worktree.
	PreToolHook []string
	// PromptTimeout bounds how long pi takes to answer a prompt (its
	// response record, before any model work) before the session is treated
	// as broken: the process is killed, its exit reported and slop-bot
	// recovers the agent. While pi is compacting before answering, the timer
	// is suspended and a fresh full bound starts at compaction_end; a
	// compaction that never ends has no bound. Zero uses DefaultPromptTimeout.
	PromptTimeout time.Duration
}

//go:embed merge_guard.ts
var mergeGuardExtension []byte

// hookEnv names the hook's argv, as JSON, for the extension.
const hookEnv = "SLOP_BOT_PRE_TOOL_HOOK"

// Name implements harness.AIHarness.
func (h *Harness) Name() string { return Name }

// Driver implements harness.AIHarness.
func (h *Harness) Driver() string { return Driver }

// Capabilities implements harness.AIHarness. A steer lands in the running
// run, after the current tool calls and before the next model call.
func (h *Harness) Capabilities() harness.Capabilities {
	caps := h.SteeringCapabilities()
	caps.ToolFree = h.toolFreeConflict() == nil
	caps.Ephemeral, caps.SystemPrompt = true, true
	return caps
}

// Features implements harness.AIHarness.
func (h *Harness) Features() *harness.Features {
	return &harness.Features{Transcripts: h.Transcripts, Adopt: adapter.Adopter(&h.Base, Descriptor, Driver, h.bareCodec)}
}

// Start implements harness.AIHarness. pi's --session-id opens the session
// with that id in the cwd's project, creating it if it is missing, so a new
// conversation and a resumed one launch the same way.
func (h *Harness) Start(ctx context.Context, ws *harness.Workspace, resume *harness.ConversationRef) (harness.Conversation, error) {
	if ws.Ephemeral && resume != nil {
		return nil, fmt.Errorf("%w: pi can't resume a conversation without saving it", harness.ErrUnsupported)
	}
	bin, err := h.LookPath(Descriptor)
	if err != nil {
		return nil, err
	}
	env := h.env(ws)
	if ws.ToolFree {
		if err := h.checkToolFree(ctx, bin, ws, env); err != nil {
			return nil, err
		}
	}
	flags, err := h.common(ws)
	if err != nil {
		return nil, err
	}
	id := uuid.NewString()
	if resume != nil {
		id = resume.ID
	}
	args := append([]string{"--mode", "rpc", "--session-id", id}, flags...)
	spec := &harness.LaunchSpec{Path: bin, Args: args, Env: env, Dir: ws.Dir}
	h.Logger.Info("pi: starting", "agent", ws.Agent, "session", id, "model", h.model(ws), "resume", resume != nil)
	codec := h.newCodec(id, resume != nil)
	codec.toolFree = ws.ToolFree
	opts := &rpcdriver.Options{
		Harness: Name, Driver: Driver,
		Codec: codec,
		Spec:  spec, Logger: h.Logger, Clock: h.Clock, Tested: Descriptor.Tested, Launch: h.Launcher(ws.Agent),
	}
	if !ws.ToolFree && !ws.Ephemeral {
		opts.Attach = func(id string) *harness.LaunchSpec {
			return &harness.LaunchSpec{Path: bin, Args: append([]string{"--session", id}, flags...), Env: env, Dir: ws.Dir}
		}
	}
	return rpcdriver.Start(ctx, opts)
}

// model is the workspace's model, or the configured default.
func (h *Harness) model(ws *harness.Workspace) string {
	switch {
	case ws.Model != "":
		return ws.Model
	case h.DefaultModel != "":
		return h.DefaultModel
	default:
		return Descriptor.DefaultModel
	}
}

// common are the flags the rpc session and its TUI hand-over share, so an
// attached person runs the same agent: same model, thinking and briefing.
// pi has no permission prompts and no directory allowlist, so Permissive and
// ExtraDirs need no flag.
func (h *Harness) common(ws *harness.Workspace) ([]string, error) {
	args := []string{"--model", h.model(ws)}
	if ws.Effort != "" {
		if !slices.Contains(Descriptor.Efforts, ws.Effort) {
			return nil, fmt.Errorf("pi: effort %q is not a thinking level (%v)", ws.Effort, Descriptor.Efforts)
		}
		args = append(args, "--thinking", ws.Effort)
	}
	if ws.SystemPrompt != "" {
		args = append(args, "--system-prompt", ws.SystemPrompt)
	}
	if b := briefingArg(ws); b != "" {
		args = append(args, "--append-system-prompt", b)
	}
	if len(h.PreToolHook) > 0 {
		ext, err := writeGuardExtension(ws)
		if err != nil {
			return nil, err
		}
		args = append(args, "--extension", ext)
	}
	if ws.ToolFree {
		args = append(args, toolFreeFlags...)
	}
	if ws.Ephemeral {
		args = append(args, "--no-session")
	}
	return args, nil
}

// writeGuardExtension writes the merge guard's extension beside the
// briefing file, the agent's own directory, and returns its path.
func writeGuardExtension(ws *harness.Workspace) (string, error) {
	if ws.BriefingFile == "" {
		return "", errors.New("pi: the merge guard's extension goes beside the briefing file, and the workspace has none")
	}
	path := filepath.Join(filepath.Dir(ws.BriefingFile), "merge-guard.ts")
	if err := os.WriteFile(path, mergeGuardExtension, 0o600); err != nil {
		return "", fmt.Errorf("pi: writing the merge guard's extension: %w", err)
	}
	return path, nil
}

// briefingArg prefers the briefing file: pi reads an argument that names an
// existing file as that file's contents, which keeps a long briefing clear
// of the kernel's 128KiB limit on one argument. The file is outside the
// worktree, so nothing is written there.
func briefingArg(ws *harness.Workspace) string {
	if ws.BriefingFile != "" {
		if _, err := os.Stat(ws.BriefingFile); err == nil {
			return ws.BriefingFile
		}
	}
	return ws.Briefing
}

func (h *Harness) env(ws *harness.Workspace) []string {
	set := map[string]string{}
	if h.AgentDir != "" {
		set["PI_CODING_AGENT_DIR"] = h.AgentDir
	}
	if len(h.PreToolHook) > 0 {
		b, _ := json.Marshal(h.PreToolHook) // a []string always encodes
		set[hookEnv] = string(b)
	}
	return h.Env(Descriptor, ws, set)
}

func (h *Harness) newCodec(id string, resumed bool) *codec {
	c := h.bareCodec()
	c.id, c.resumed = id, resumed
	return c
}

// bareCodec is a codec with the harness's parts of its configuration: a
// start or a handoff gives it the rest.
func (h *Harness) bareCodec() *codec {
	c := newCodec("", false, h.Logger)
	c.answered = h.answered
	if h.Clock != nil {
		c.clock = h.Clock
	}
	if h.PromptTimeout > 0 {
		c.promptTimeout = h.PromptTimeout
	}
	return c
}
