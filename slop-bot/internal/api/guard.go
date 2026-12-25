package api

import "github.com/lowaa/slop-factory/harness"

// PreTool is a tool call about to run, in the guard's canonical form
// (harness.Call): the hook reads the harness's own naming into it.
type PreTool struct {
	// Kind is "shell", "mcp" or "other"; "" from a hook older than the
	// canonical form, whose Tool is the harness's own name.
	//
	// compat-shim: remove after 2027-02-01: make Kind required and drop
	// Call's legacy path (debt 147).
	Kind    string `json:"kind,omitempty"`
	Server  string `json:"server,omitempty"`
	Tool    string `json:"tool"`
	Command string `json:"command,omitempty"`
	Cwd     string `json:"cwd,omitempty"`
}

// PreToolOf is call on the wire.
func PreToolOf(call *harness.Call) *PreTool {
	return &PreTool{Kind: string(call.Kind), Server: call.Server, Tool: call.Tool, Command: call.Command, Cwd: call.Cwd}
}

// Call is p as the guard takes it. legacy reads one with no Kind, by the
// harness's own tool name.
func (p *PreTool) Call(legacy func(tool, command, cwd string) *harness.Call) *harness.Call {
	if p.Kind == "" {
		return legacy(p.Tool, p.Command, p.Cwd)
	}
	return &harness.Call{Kind: harness.CallKind(p.Kind), Server: p.Server, Tool: p.Tool, Command: p.Command, Cwd: p.Cwd}
}

// PreToolVerdict is the guard's answer.
type PreToolVerdict struct {
	Allow bool `json:"allow"`
	// Merge says what merge the call was found to be, when it is one.
	Merge  string `json:"merge,omitempty"`
	Reason string `json:"reason,omitempty"`
}
