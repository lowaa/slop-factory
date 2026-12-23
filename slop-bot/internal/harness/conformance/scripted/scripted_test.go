package scripted_test

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/conformance"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/conformance/scripted"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake/faketest"
	"github.com/lowaa/slop-factory/slop-bot/internal/scriptedmodel"
	"github.com/lowaa/slop-factory/slop-bot/internal/testwait"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// Tier 2: the conformance suite against the real harness CLIs, each pointed
// at an in-process scripted model. Opt-in, since it needs the CLIs installed
// (tier2.sh runs it, in Docker or natively); it spends no tokens.

func TestMain(m *testing.M) {
	scripted.ExecIfLauncher()
	// As the fake harness, this binary is agy's hook relay (scripted.Agy).
	faketest.ExecIfFake()
	os.Exit(m.Run())
}

func optIn(t *testing.T) {
	t.Helper()
	scripted.OptIn(t)
}

func binary(t *testing.T, name string) string {
	t.Helper()
	return scripted.Binary(t, name)
}

func TestClaudeCodeConformance(t *testing.T) {
	t.Parallel()
	optIn(t)
	bin := binary(t, "claude")
	conformance.Run(t, func(t *testing.T) *conformance.Subject {
		return scripted.NewSubject(t, "claude", bin, &scripted.Options{Shell: scripted.ClaudeCodeShell}, scripted.ClaudeCode, &scripted.TargetOptions{})
	})
}

func TestCodexConformance(t *testing.T) {
	t.Parallel()
	optIn(t)
	bin := binary(t, "codex")
	conformance.Run(t, func(t *testing.T) *conformance.Subject {
		// Guarded, as the daemon runs it: every command goes through an
		// approval, which must not slow or break anything else.
		return scripted.NewSubject(t, "codex", bin, &scripted.Options{Shell: scripted.CodexShell}, scripted.Codex, &scripted.TargetOptions{Guard: allowAll{}})
	})
}

// allowAll is a guard that lets every call run.
type allowAll struct{}

func (allowAll) Check(context.Context, ident.Principal, *harness.Call) *harness.ToolVerdict {
	return &harness.ToolVerdict{Allow: true}
}

func TestAgyConformance(t *testing.T) {
	t.Parallel()
	optIn(t)
	bin := binary(t, "agy")
	conformance.Run(t, func(t *testing.T) *conformance.Subject {
		s := scripted.NewSubject(t, "agy", bin, &scripted.Options{Shell: scripted.AgyShell, BootReply: scripted.AgyBootReply, CrashResumeReply: scripted.AgyBootReply}, scripted.Agy, &scripted.TargetOptions{})
		s.NoTextEvents = true
		return s
	})
}

func TestPiConformance(t *testing.T) {
	t.Parallel()
	optIn(t)
	bin := binary(t, "pi")
	conformance.Run(t, func(t *testing.T) *conformance.Subject {
		// pi takes one queued steer per model call, by default.
		return scripted.NewSubject(t, "pi", bin, &scripted.Options{Shell: scripted.PiShell, OneSteerPerCall: true}, scripted.Pi, &scripted.TargetOptions{})
	})
}

// The scenarios pass on a machine with internet too, so this is what says
// the container's lockdown is really there: the scripted model is reachable,
// and the internet is not.
func TestContainerNetworkIsolation(t *testing.T) {
	t.Parallel()
	optIn(t)
	if os.Getenv(scripted.ContainerEnv) != "1" {
		t.Skipf("%s=1 is the container, whose network is cut", scripted.ContainerEnv)
	}
	server, err := scriptedmodel.New(nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = server.Close() })
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL()+"/healthz", nil)
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	// Addresses, not names: nothing here depends on DNS being cut off too.
	dialer := &net.Dialer{Timeout: testwait.Limit}
	for _, addr := range []string{"1.1.1.1:443", "8.8.8.8:443", "[2606:4700:4700::1111]:443"} {
		conn, err := dialer.DialContext(t.Context(), "tcp", addr)
		if err == nil {
			_ = conn.Close()
		}
		assert.Error(t, err, "%s is reachable from the tier 2 container", addr)
	}
	_, err = net.DefaultResolver.LookupHost(t.Context(), "api.anthropic.com")
	assert.Error(t, err, "names resolve in the tier 2 container")
}

// The image installs each harness at its pin (tier2/harness_versions.env),
// and the run checks the pin took: a version that silently differs would
// make tier 2 test something else.
func TestContainerHarnessVersions(t *testing.T) {
	t.Parallel()
	optIn(t)
	if os.Getenv(scripted.ContainerEnv) != "1" {
		t.Skipf("%s=1 is the container, which installs the pinned versions", scripted.ContainerEnv)
	}
	for name, pin := range map[string]string{
		"claude": os.Getenv("CLAUDE_CODE_VERSION"),
		"codex":  os.Getenv("CODEX_VERSION"),
		"pi":     os.Getenv("PI_VERSION"),
		"agy":    os.Getenv("AGY_VERSION"),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			require.NotEmpty(t, pin, "tier2.sh passes the pins in")
			if pin == "latest" {
				t.Skip("HARNESS_LATEST=1 runs whatever is latest")
			}
			ctx := testwait.Context(t, "the version command")
			out, err := exec.CommandContext(ctx, binary(t, name), "--version").CombinedOutput() // #nosec G204 -- the harness names above
			require.NoError(t, err, string(out))
			assert.Contains(t, string(out), pin, fmt.Sprintf("%s --version", name))
		})
	}
}

// The TUI harnesses run under the image's tmux, which must be one slop-bot
// supports (the tested minimum, internal/harness/versions): Debian
// bookworm's own is 3.3a, so the image takes backports'.
func TestContainerTmuxIsSupported(t *testing.T) {
	t.Parallel()
	optIn(t)
	if os.Getenv(scripted.ContainerEnv) != "1" {
		t.Skipf("%s=1 is the container, which installs tmux", scripted.ContainerEnv)
	}
	ctx := testwait.Context(t, "the version command")
	out, err := exec.CommandContext(ctx, binary(t, "tmux"), "-V").CombinedOutput() // #nosec G204 -- a fixed command
	require.NoError(t, err, string(out))
	var major, minor int
	_, err = fmt.Sscanf(string(out), "tmux %d.%d", &major, &minor)
	require.NoError(t, err, string(out))
	assert.True(t, major > 3 || major == 3 && minor >= 4, "tmux %d.%d is below 3.4", major, minor)
}
