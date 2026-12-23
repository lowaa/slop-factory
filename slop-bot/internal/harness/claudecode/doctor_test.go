package claudecode

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness/registry"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/registry/probetest"
)

func TestProbeReadsTheSignIn(t *testing.T) {
	t.Parallel()
	const signedIn = `{"loggedIn":true,"authMethod":"claude.ai"}`
	for name, tc := range map[string]struct {
		answer *probetest.Answer
		key    bool
		level  string
		detail string
		fix    string
	}{
		"signed in":              {&probetest.Answer{Result: registry.ProbeResult{Stdout: signedIn}}, false, probetest.Pass, "signed in (claude.ai)", ""},
		"signed in, with a key":  {&probetest.Answer{Result: registry.ProbeResult{Stdout: signedIn}}, true, probetest.Pass, "bills it at API rates", ""},
		"a key alone":            {&probetest.Answer{Result: registry.ProbeResult{Stdout: `{}`}}, true, probetest.Warn, "only ANTHROPIC_API_KEY", "give the service ANTHROPIC_API_KEY"},
		"neither":                {&probetest.Answer{Result: registry.ProbeResult{Stdout: `{}`}}, false, probetest.Fail, "not signed in", "claude auth login"},
		"a command that fails":   {&probetest.Answer{Err: errors.New("no such file")}, false, probetest.Fail, "no such file", "claude auth login"},
		"output that isn't JSON": {&probetest.Answer{Result: registry.ProbeResult{Stdout: "?"}}, false, probetest.Fail, "couldn't read `claude auth status`", "claude auth login"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := &probetest.Prober{T: t, Answers: map[string]*probetest.Answer{"auth status": tc.answer}}
			if tc.key {
				p.Keys = []string{apiKey}
			}
			Descriptor.Probe(t.Context(), p)
			row := p.Row("signed in")
			assert.Equal(t, tc.level, row.Level)
			assert.Contains(t, row.Detail, tc.detail)
			assert.Equal(t, tc.fix, row.Fix)
		})
	}
}

func TestProbeChecksTheModelsForm(t *testing.T) {
	t.Parallel()
	for m, want := range map[string]struct{ level, detail string }{
		"":                 {probetest.Pass, "own default"},
		"opus":             {probetest.Pass, "opus (an alias"},
		"claude-haiku-5-5": {probetest.Pass, "claude-haiku-5-5 (an alias"},
		"gpt-x":            {probetest.Warn, "gpt-x isn't a Claude Code alias (fable, opus, sonnet, haiku)"},
	} {
		p := &probetest.Prober{T: t, Configured: m, Answers: map[string]*probetest.Answer{"auth status": {Result: registry.ProbeResult{Stdout: "{}"}}}}
		Descriptor.Probe(t.Context(), p)
		row := p.Row("model")
		assert.Equal(t, want.level, row.Level, m)
		assert.Contains(t, row.Detail, want.detail)
	}
}
