package claudecode

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness/registry"
)

// apiKey is the key Claude Code bills at API rates when it is set.
const apiKey = "ANTHROPIC_API_KEY" // #nosec G101 -- a variable's name, not a credential

// probe is doctor's check of Claude Code.
func probe(ctx context.Context, p registry.Prober) {
	signIn(ctx, p)
	model(p)
}

// signIn reads `claude auth status`, which prints the login as JSON from
// local state without a request to the model.
func signIn(ctx context.Context, p registry.Prober) {
	res, err := p.Run(ctx, &registry.ProbeCommand{Args: []string{"auth", "status"}})
	var st struct {
		LoggedIn   bool   `json:"loggedIn"`
		AuthMethod string `json:"authMethod"`
	}
	if err == nil {
		err = json.Unmarshal([]byte(res.Stdout), &st)
	}
	key := p.KeyOptIn(apiKey)
	switch {
	case err != nil && !key:
		p.Fail("signed in", "couldn't read `claude auth status`: "+err.Error(), "claude auth login")
	case st.LoggedIn && key:
		p.Pass("signed in", "signed in ("+st.AuthMethod+"), but ANTHROPIC_API_KEY is passed to agents "+
			"(api_key_opt_in) and claude bills it at API rates instead")
	case st.LoggedIn:
		p.Pass("signed in", "signed in ("+st.AuthMethod+")")
	case key:
		p.Warn("signed in", "only ANTHROPIC_API_KEY (api_key_opt_in), billed at API rates, and it is in this "+
			"shell: the service gets it only if its own environment has it", p.ServiceKeyFix(apiKey))
	default:
		p.Fail("signed in", "not signed in", "claude auth login")
	}
}

// aliases are the aliases claude --help documents, and "default".
var aliases = []string{"default", "fable", "opus", "sonnet", "haiku", "opusplan"}

// model can only check the form: Claude Code has no model list that
// doesn't spend a request.
func model(p registry.Prober) {
	m := p.Model()
	switch {
	case m == "":
		p.Pass("model", "Claude Code's own default (harnesses.claude-code.model is blank)")
	case slices.Contains(aliases, m) || strings.HasPrefix(m, "claude-"):
		p.Pass("model", m+" (an alias or a full name: Claude Code has no model list to check without a request)")
	default:
		p.Warn("model", fmt.Sprintf("%s isn't a Claude Code alias (%s) or a claude-* name", m,
			strings.Join(aliases[1:5], ", ")), "set harnesses.claude-code.model to an alias or a full model name")
	}
}
