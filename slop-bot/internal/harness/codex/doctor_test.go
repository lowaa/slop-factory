package codex

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness/registry"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/registry/probetest"
)

const (
	initializeReply = `{"id":1,"result":{"userAgent":"codex/0.172.0"}}` + "\n"
	signedIn        = "Logged in using ChatGPT\n"
)

// probed runs the probe on a Codex whose app-server prints replies in turn.
func probed(t *testing.T, login *probetest.Answer, appServer *probetest.Answer) *probetest.Prober {
	t.Helper()
	p := &probetest.Prober{T: t, Answers: map[string]*probetest.Answer{"login status": login, "app-server": appServer}}
	Descriptor.Probe(t.Context(), p)
	return p
}

func TestProbeReadsTheSignInFromTheExitCode(t *testing.T) {
	t.Parallel()
	server := &probetest.Answer{Err: errors.New("not this test's")}
	p := probed(t, &probetest.Answer{Result: registry.ProbeResult{Stderr: signedIn}}, server)
	assert.Equal(t, probetest.Row{Level: probetest.Pass, Name: "signed in", Detail: "Logged in using ChatGPT"}, p.Row("signed in"))

	p = probed(t, &probetest.Answer{Result: registry.ProbeResult{ExitCode: 1, Stderr: "Not logged in\n"}}, server)
	assert.Equal(t, probetest.Row{Level: probetest.Fail, Name: "signed in", Detail: "not signed in: Not logged in", Fix: "codex login"}, p.Row("signed in"))

	p = probed(t, &probetest.Answer{Err: errors.New("no such file")}, server)
	assert.Contains(t, p.Row("signed in").Detail, "couldn't run `codex login status`: no such file")
}

func TestProbeAsksTheAppServerForItsModels(t *testing.T) {
	t.Parallel()
	p := probed(t, &probetest.Answer{}, &probetest.Answer{Replies: []string{
		"a log line\n",
		initializeReply,
		`{"method":"some/notification"}` + "\n",
		`{"id":2,"result":{"data":[{"id":"gpt-x"},{"id":"gpt-y","isDefault":true}],"nextCursor":"more"}}` + "\n",
		"never read",
	}})
	assert.Equal(t, &registry.ModelList{IDs: []string{"gpt-x", "gpt-y"}, Default: "gpt-y", Partial: true}, p.List)
	in := p.Inputs["app-server"]
	require.Len(t, in, 2, "initialize, then the rest once it has answered, once")
	assert.Contains(t, in[0], `"method":"initialize"`)
	assert.Contains(t, in[1], `"method":"initialized"`)
	assert.Contains(t, in[1], `"method":"model/list"`)
}

func TestProbeSaysWhyItHasNoModels(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		answer *probetest.Answer
		detail string
	}{
		"it doesn't start":       {&probetest.Answer{Err: errors.New("no such file")}, "no such file"},
		"it exits early":         {&probetest.Answer{Result: registry.ProbeResult{Stderr: "bad config\nmore"}, Replies: []string{initializeReply}}, "gave no model list: bad config"},
		"initialize is refused":  {&probetest.Answer{Replies: []string{`{"id":1,"error":{"message":"too old"}}` + "\n"}}, "codex app-server: too old"},
		"a list it can't decode": {&probetest.Answer{Replies: []string{initializeReply, `{"id":2,"result":[]}` + "\n"}}, "codex app-server's model list"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := probed(t, &probetest.Answer{}, tc.answer)
			assert.Equal(t, probetest.Warn, p.Row("model").Level)
			assert.Contains(t, p.Row("model").Detail, tc.detail)
			assert.Nil(t, p.List)
		})
	}
}
