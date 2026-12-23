package agy

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness/registry"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/registry/probetest"
)

func TestProbeListsTheModelsOfTheSignIn(t *testing.T) {
	t.Parallel()
	p := &probetest.Prober{T: t, Configured: "gemini-x", Answers: map[string]*probetest.Answer{
		"models": {Result: registry.ProbeResult{Stdout: "gemini-x\tGemini X\nnot a model\ngemini-y\tGemini Y\n"}},
	}}
	Descriptor.Probe(t.Context(), p)
	assert.Equal(t, probetest.Row{Level: probetest.Pass, Name: "signed in", Detail: "agy lists 2 models for this login"}, p.Row("signed in"))
	assert.Equal(t, &registry.ModelList{IDs: []string{"gemini-x", "gemini-y"}}, p.List)
	assert.Contains(t, p.Row("terms").Detail, "Google's consumer terms", "on a sign-in, the caveat")
}

func TestProbeWithoutASignIn(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		answer *probetest.Answer
		detail string
	}{
		"refused":        {&probetest.Answer{Result: registry.ProbeResult{ExitCode: 1, Stderr: "sign in first"}}, "exited 1: sign in first"},
		"no agy":         {&probetest.Answer{Err: errors.New("no such file")}, "no such file"},
		"nothing listed": {&probetest.Answer{}, "agy models listed nothing"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := &probetest.Prober{T: t, Configured: "gemini-x", Answers: map[string]*probetest.Answer{"models": tc.answer}}
			Descriptor.Probe(t.Context(), p)
			assert.Equal(t, probetest.Fail, p.Row("signed in").Level)
			assert.Contains(t, p.Row("signed in").Detail, tc.detail)
			assert.Equal(t, probetest.Skip, p.Row("model").Level, "with no list the model is unknown, not absent")
			assert.Nil(t, p.List)
		})
	}
}

// With an opted-in key the list is fetched in API-key mode, as a session
// runs, so the key is what is checked.
func TestProbeChecksTheAPIKeyAgentsUse(t *testing.T) {
	t.Parallel()
	p := &probetest.Prober{T: t, Environ: []string{apiKeyVar + "=k"}, Keys: []string{apiKeyVar}, Answers: map[string]*probetest.Answer{
		`--settings {"modelProvider":"gemini"} models`: {Result: registry.ProbeResult{Stdout: "gemini-x\tX\n"}},
	}}
	Descriptor.Probe(t.Context(), p)
	assert.Equal(t, probetest.Pass, p.Row("signed in").Level)
	assert.Contains(t, p.Row("terms").Detail, "billed per token")
	assert.Equal(t, "give the service "+apiKeyVar, p.Row("terms").Fix)
}
