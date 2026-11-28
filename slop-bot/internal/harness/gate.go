package harness

import (
	"context"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/ident"
)

// ToolGate decides whether one of an agent's tool calls may run: slop-bot's
// merge guard. However a harness reaches it (a pre-tool hook, a TUI hook,
// Codex's approvals), its adapter puts the call in the one canonical form,
// so the gate knows nothing of harnesses.
type ToolGate interface {
	Check(ctx context.Context, by ident.Principal, call *Call) *ToolVerdict
}

// callerKey carries the principal a relayed hook ran as.
type callerKey struct{}

// WithCaller is ctx carrying by, the principal a hook relayed to a driver
// ran as (its agent token's), for the driver to put its tool calls to the
// gate as.
func WithCaller(ctx context.Context, by ident.Principal) context.Context {
	return context.WithValue(ctx, callerKey{}, by)
}

// CallerFrom is the principal WithCaller put on ctx. Without one it is the
// zero Principal, which is neither the user nor a known agent, so a gate
// treats it as an agent with no ticket and refuses its merges.
func CallerFrom(ctx context.Context) ident.Principal {
	by, _ := ctx.Value(callerKey{}).(ident.Principal)
	return by
}

// ToolVerdict is a gate's answer.
type ToolVerdict struct {
	Allow bool
	// Reason is what a refused agent is told.
	Reason string
}

// CallKind is what sort of tool a Call is.
type CallKind string

// Kinds of tool call.
const (
	// CallShell runs Command in a shell.
	CallShell CallKind = "shell"
	// CallMCP is Tool of the MCP server Server.
	CallMCP CallKind = "mcp"
	// CallOther is any other tool: a file edit, a search.
	CallOther CallKind = "other"
)

// Call is one tool call, as every harness's adapter reports it to the gate.
type Call struct {
	Kind CallKind
	// Server is the MCP server, for CallMCP.
	Server string
	// Tool is the tool's own name: the harness's shell tool, an MCP tool's
	// name on its server (without the harness's prefix), or another tool.
	Tool string
	// Command is the shell command line, for CallShell.
	Command string
	// Cwd is where it runs, for resolving the current branch.
	Cwd string
}

// MCPNaming reads a harness's name for an MCP server's tool into the
// server and the tool's own name; ok is false for a name that isn't one.
type MCPNaming func(tool string) (server, name string, ok bool)

// MCPUnderscored is the mcp__<server>__<tool> naming (Claude Code, pi). A
// server name may hold "__" itself, so the tool is what follows the last.
func MCPUnderscored(tool string) (server, name string, ok bool) {
	const prefix = "mcp__"
	if len(tool) <= len(prefix) || !strings.EqualFold(tool[:len(prefix)], prefix) {
		return "", "", false
	}
	return cutLast(tool[len(prefix):], "__")
}

// MCPSlashed is the <server>/<tool> naming (Codex).
func MCPSlashed(tool string) (server, name string, ok bool) {
	return cutLast(tool, "/")
}

func cutLast(s, sep string) (before, after string, ok bool) {
	i := strings.LastIndex(s, sep)
	if i <= 0 || i+len(sep) == len(s) {
		return "", "", false
	}
	return s[:i], s[i+len(sep):], true
}
