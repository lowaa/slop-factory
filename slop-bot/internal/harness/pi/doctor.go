package pi

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness/registry"
)

// probe is doctor's check of pi.
func probe(ctx context.Context, p registry.Prober) {
	signIn(ctx, p)
	model(ctx, p)
}

// runModel is the model pi's agents run on: the configured one, else the
// adapter's fallback, which it always passes.
func runModel(p registry.Prober) string {
	if m := p.Model(); m != "" {
		return m
	}
	return DefaultModel
}

// signIn runs `pi auth check` for the model agents will use. It reads pi's
// auth.json and the provider's key variables; --no-refresh keeps it from
// rotating an OAuth token a running agent holds.
func signIn(ctx context.Context, p registry.Prober) {
	m := runModel(p)
	res, err := p.Run(ctx, &registry.ProbeCommand{Args: []string{"auth", "check", "--model", m, "--json", "--no-refresh"}})
	var st struct {
		Status   string `json:"status"`
		Provider string `json:"provider"`
		AuthType string `json:"authType"`
		Reason   string `json:"reason"`
	}
	if err == nil {
		err = json.Unmarshal([]byte(res.Stdout), &st)
	}
	fix := "run pi and sign in with /login, or set harnesses.pi.model to a model whose provider you're signed in to"
	switch {
	case err != nil:
		p.Fail("signed in", "couldn't read `pi auth check`: "+err.Error(), fix)
	case st.Status == "ready":
		p.Pass("signed in", fmt.Sprintf("ready for %s (%s, %s)", m, st.Provider, st.AuthType))
	case strings.Contains(st.Reason, "expired"):
		p.Warn("signed in", fmt.Sprintf("%s's login has expired (%s)", st.Provider, st.Reason),
			"pi refreshes it on next use; if that fails, sign in again with /login")
	default:
		p.Fail("signed in", fmt.Sprintf("not ready for %s: %s (%s)", m, st.Reason, st.Provider), fix)
	}
}

// model checks the model against `pi --list-models`, pi's local catalogue
// of provider/model pairs. A blank model warns: the adapter then runs a
// fallback, because the spike found pi's own configured default rejected
// for the account.
func model(ctx context.Context, p registry.Prober) {
	res, err := p.Run(ctx, &registry.ProbeCommand{Args: []string{"--list-models"}})
	if err != nil || res.ExitCode != 0 {
		p.Warn("model", "couldn't list pi's models: "+registry.ErrText(err, res), "check `pi --list-models` runs")
		return
	}
	ids := parseModels(res.Stdout)
	m := runModel(p)
	inList := slices.Contains(ids, m)
	switch {
	case p.Model() == "":
		where := "in pi's model list"
		if !inList {
			where = "not in pi's model list"
		}
		p.Warn("model", fmt.Sprintf("harnesses.pi.model is blank: agents run on slop-bot's fallback, %s (%s)", m, where),
			"set harnesses.pi.model to a provider/model your login serves (pi --list-models); pi's own default "+
				"was rejected for a ChatGPT login in testing")
	case inList:
		p.Pass("model", m+" (in pi's model list)")
	default:
		p.Fail("model", m+" isn't in pi's model list", "set harnesses.pi.model to a provider/model from `pi --list-models`")
	}
}

// parseModels reads pi's table (provider, model, then columns) into
// provider/model ids.
func parseModels(out string) []string {
	var ids []string
	for i, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if i == 0 || len(f) < 2 {
			continue
		}
		ids = append(ids, f[0]+"/"+f[1])
	}
	return ids
}
