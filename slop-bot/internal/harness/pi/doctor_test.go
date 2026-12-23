package pi

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness/registry"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/registry/probetest"
)

const modelTable = "provider  model    context\nopenai  gpt-x  128k\n\nlocal  tiny  8k\n"

func answers(model, auth string, list *probetest.Answer) map[string]*probetest.Answer {
	return map[string]*probetest.Answer{
		"auth check --model " + model + " --json --no-refresh": {Result: registry.ProbeResult{Stdout: auth}},
		"--list-models": list,
	}
}

func listed() *probetest.Answer {
	return &probetest.Answer{Result: registry.ProbeResult{Stdout: modelTable}}
}

func TestProbeReadsTheSignInForTheModelAgentsRunOn(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ auth, level, detail string }{
		"ready":        {`{"status":"ready","provider":"openai","authType":"oauth"}`, probetest.Pass, "ready for openai/gpt-x (openai, oauth)"},
		"expired":      {`{"status":"no","provider":"openai","reason":"token expired"}`, probetest.Warn, "openai's login has expired (token expired)"},
		"not ready":    {`{"status":"no","provider":"openai","reason":"no credentials"}`, probetest.Fail, "not ready for openai/gpt-x: no credentials (openai)"},
		"not readable": {`?`, probetest.Fail, "couldn't read `pi auth check`"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := &probetest.Prober{T: t, Configured: "openai/gpt-x", Answers: answers("openai/gpt-x", tc.auth, listed())}
			Descriptor.Probe(t.Context(), p)
			row := p.Row("signed in")
			assert.Equal(t, tc.level, row.Level)
			assert.Contains(t, row.Detail, tc.detail)
		})
	}
}

func TestProbeChecksTheModelAgainstPisList(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		configured    string
		list          *probetest.Answer
		level, detail string
	}{
		"listed":              {"local/tiny", listed(), probetest.Pass, "local/tiny (in pi's model list)"},
		"not listed":          {"local/huge", listed(), probetest.Fail, "local/huge isn't in pi's model list"},
		"the table's header":  {"provider/model", listed(), probetest.Fail, "provider/model isn't in pi's model list"},
		"blank":               {"", listed(), probetest.Warn, DefaultModel + " (not in pi's model list)"},
		"a list that fails":   {"local/tiny", &probetest.Answer{Result: registry.ProbeResult{ExitCode: 2, Stderr: "broken\nmore"}}, probetest.Warn, "couldn't list pi's models: exited 2: broken"},
		"a pi that won't run": {"local/tiny", &probetest.Answer{Err: errors.New("no such file")}, probetest.Warn, "no such file"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			runs := tc.configured
			if runs == "" {
				runs = DefaultModel
			}
			p := &probetest.Prober{T: t, Configured: tc.configured, Answers: answers(runs, `{"status":"ready"}`, tc.list)}
			Descriptor.Probe(t.Context(), p)
			row := p.Row("model")
			assert.Equal(t, tc.level, row.Level)
			assert.Contains(t, row.Detail, tc.detail)
		})
	}
}

func TestABlankModelsFallbackMayBeListed(t *testing.T) {
	t.Parallel()
	provider, model, ok := strings.Cut(DefaultModel, "/")
	require.True(t, ok)
	list := &probetest.Answer{Result: registry.ProbeResult{Stdout: "provider model\n" + provider + " " + model + "\n"}}
	p := &probetest.Prober{T: t, Answers: answers(DefaultModel, `{"status":"ready"}`, list)}
	Descriptor.Probe(t.Context(), p)
	assert.Contains(t, p.Row("model").Detail, DefaultModel+" (in pi's model list)")
}
