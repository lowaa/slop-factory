package pi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/rpcdriver"
	"github.com/lowaa/slop-factory/harness/versions"
)

// toolFreeFlags hold a session to harness.Workspace.ToolFree. --no-tools
// alone isn't enough: a prompt that starts with an extension's command runs
// that extension's code with no model call, and one that names a skill or a
// prompt template is replaced by that file's text.
var toolFreeFlags = []string{
	"--no-tools", "--no-extensions", "--no-mcp",
	"--no-skills", "--no-prompt-templates",
	// The worktree's own instructions and .pi settings: what is in the
	// folder is no more trusted than what is in a message.
	"--no-context-files", "--no-approve",
}

// commandsID is the get_commands request a tool-free Open waits on.
const commandsID = "slop-bot-commands"

func toolFreeError(format string, args ...any) error {
	return fmt.Errorf("%w: pi: %w", harness.ErrToolFree, fmt.Errorf(format, args...))
}

// toolFreeConflict is what in the harness's own configuration rules out
// tool-free sessions, or nil.
func (h *Harness) toolFreeConflict() error {
	switch {
	case len(h.PreToolHook) > 0:
		return toolFreeError("the pre-tool hook is an extension, and a tool-free session loads none")
	case h.Hosted():
		// The next daemon adopts a session by its agent alone, so it couldn't
		// know to hold this one to anything.
		return toolFreeError("a session that outlives the daemon can't be kept tool-free by the next one")
	}
	return nil
}

// checkToolFree refuses a tool-free session that toolFreeFlags aren't known
// to work for. An ordinary session on an untested pi is only warned about;
// here a flag that changed meaning would go unseen.
func (h *Harness) checkToolFree(ctx context.Context, bin string, ws *harness.Workspace, env []string) error {
	if err := h.toolFreeConflict(); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, bin, "--version") // #nosec G204 -- the harness binary the session itself runs
	cmd.Dir, cmd.Env = ws.Dir, env
	// A child left holding stdout can't hold up the start.
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		return toolFreeError("reading its version: %w", err)
	}
	v, ok := versions.Parse(string(out))
	if !ok {
		return toolFreeError("`pi --version` gave no version: %q", bytes.TrimSpace(out))
	}
	if !Descriptor.Tested.Contains(v) {
		return toolFreeError("version %s is outside the tested range, %s", v, Descriptor.Tested)
	}
	return nil
}

// checkNoCommands checks get_commands' answer: extension commands, skills
// and templates are what a prompt can invoke by itself.
func checkNoCommands(r *record) error {
	if !r.Success {
		return toolFreeError("get_commands failed: %s", r.Error)
	}
	var d struct {
		Commands *[]struct {
			Name string `json:"name"`
		} `json:"commands"`
	}
	if err := json.Unmarshal(r.Data, &d); err != nil {
		return toolFreeError("decoding get_commands: %w", err)
	}
	if d.Commands == nil {
		return toolFreeError("get_commands listed nothing to check")
	}
	if n := len(*d.Commands); n > 0 {
		return toolFreeError("%d commands are still loaded, %q among them", n, (*d.Commands)[0].Name)
	}
	return nil
}

// readable refuses a message with a file the model could only read with a
// tool.
func readable(msg *harness.Message) error {
	for _, f := range msg.Files {
		if f.Delivery != harness.Native {
			return toolFreeError("file %s needs a tool to read it", f.RevisionID)
		}
	}
	return nil
}

// guard is breach for a tool-free session; an ordinary one has none.
func (c *codec) guard(line []byte) error {
	if !c.toolFree {
		return nil
	}
	return breach(line)
}

// breach is an error, fatal to the session, if a line from pi says that
// something ran in a tool-free session, or can't be understood to tell. A model
// may still ask for a tool, as text in a message can talk it into, and pi
// reports that call's start and its refusal: that is no breach.
func breach(line []byte) error {
	var r struct {
		Type     string `json:"type"`
		ToolName string `json:"toolName"`
		IsError  bool   `json:"isError"`
		// DurationMs is only on a call that ran.
		DurationMs *float64        `json:"durationMs"`
		Result     json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(line, &r); err != nil {
		return fatal(fmt.Errorf("an unreadable line: %w", err))
	}
	if !knownRecords[r.Type] {
		// It could be a tool's, renamed.
		return fatal(fmt.Errorf("a record of unknown kind %q", r.Type))
	}
	switch r.Type {
	case "tool_execution_update", "bash_execution_update":
		return fatal(fmt.Errorf("tool %q ran", r.ToolName))
	case "tool_execution_end":
		if !r.IsError || r.DurationMs != nil || !refused(r.ToolName, r.Result) {
			return fatal(fmt.Errorf("tool %q ran", r.ToolName))
		}
	case "extension_ui_request", "extension_error":
		return fatal(errors.New("an extension is loaded"))
	}
	return nil
}

func fatal(err error) error {
	return fmt.Errorf("%w: %w", rpcdriver.ErrFatal, toolFreeError("%w", err))
}

// refused says result is one pi gives a call it never ran (pi-agent-core's
// agent-loop.js): no such tool, a reply cut off at the token limit, or an
// abort that came first.
func refused(tool string, result json.RawMessage) bool {
	var res struct {
		Content []block `json:"content"`
	}
	if json.Unmarshal(result, &res) != nil || len(res.Content) != 1 {
		return false
	}
	text := res.Content[0].Text
	return text == "Tool "+tool+" not found" || text == "Operation aborted" ||
		strings.HasPrefix(text, `Tool call "`+tool+`" was not executed: `)
}
