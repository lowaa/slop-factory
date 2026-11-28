package agentproc

import (
	"slices"
	"sort"
	"strings"
)

// providerKeys are the well-known variables that switch a harness from the
// user's subscription login to per-token API billing (`claude -p` silently
// prefers ANTHROPIC_API_KEY when it is set). Each harness's descriptor
// names its own (APIKeys.Known); these are dropped whatever a caller
// passes, so a caller that knows of no harness still never leaks one.
var providerKeys = []string{
	"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN",
	"OPENAI_API_KEY", "CODEX_API_KEY",
	"GEMINI_API_KEY", "GOOGLE_API_KEY",
}

// leakPrefixes are variables a parent harness sets for its own children.
// An agent launched from inside a Claude Code session (tests, manual runs)
// would otherwise think it is that session's child.
var leakPrefixes = []string{"CLAUDE_CODE_", "CLAUDECODE"}

// userClaudeVars match leakPrefixes but are the user's own login and provider
// choice, not a parent session's: dropping them would leave an agent on
// Bedrock, Vertex or a long-lived OAuth token unable to authenticate. The
// parent-session variables (entrypoint, session id, IDE ports) can't be
// listed in advance, so the prefix stays the rule and these are the exceptions.
var userClaudeVars = []string{
	"CLAUDE_CODE_OAUTH_TOKEN",
	"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY",
	"CLAUDE_CODE_SKIP_BEDROCK_AUTH", "CLAUDE_CODE_SKIP_VERTEX_AUTH", "CLAUDE_CODE_SKIP_FOUNDRY_AUTH",
}

func isParentSessionVar(name string) bool {
	if slices.Contains(userClaudeVars, name) {
		return false
	}
	for _, p := range leakPrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// APIKeys is which API key variables reach an agent: none of Known (nor
// providerKeys) but those in Allowed.
type APIKeys struct {
	// Known are every registered harness's key variables.
	Known []string
	// Allowed are the agent's own harness's, when its config opts in: a
	// harness never gets another's.
	Allowed []string
}

func (k *APIKeys) dropped(name string) bool {
	if k != nil && slices.Contains(k.Allowed, name) {
		return false
	}
	return slices.Contains(providerKeys, name) || (k != nil && slices.Contains(k.Known, name))
}

// EnvOptions shapes an agent's environment.
type EnvOptions struct {
	// Base is the daemon's environment, as os.Environ gives it.
	Base []string
	// Keys says which API keys pass; nil passes none.
	Keys *APIKeys
	// Drop are further variables to remove, e.g. another agent's token.
	Drop []string
	// Set overrides or adds variables.
	Set map[string]string
}

// AgentEnv builds an agent's environment from the daemon's.
//
// It removes known-bad variables rather than allowing a fixed list: an agent
// works with the user's own toolchains (go, node, nvm, gh, ssh-agent), whose
// variables can't be enumerated in advance, and the user's configuration is
// the point (minimal setup). The daemon's own environment is the one the
// installer wrote into the service unit.
func AgentEnv(opts *EnvOptions) []string {
	drop := func(name string) bool {
		if slices.Contains(opts.Drop, name) {
			return true
		}
		if opts.Keys.dropped(name) {
			return true
		}
		if isParentSessionVar(name) {
			return true
		}
		_, overridden := opts.Set[name]
		return overridden
	}
	out := make([]string, 0, len(opts.Base))
	for _, kv := range opts.Base {
		name, _, ok := strings.Cut(kv, "=")
		if !ok || drop(name) {
			continue
		}
		out = append(out, kv)
	}
	keys := make([]string, 0, len(opts.Set))
	for k := range opts.Set {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		out = append(out, k+"="+opts.Set[k])
	}
	return out
}
