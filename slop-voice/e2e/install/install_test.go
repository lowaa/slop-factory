// Package install tests the installed service. run.sh runs it, with the
// containers it needs: without them it skips.
package install

import (
	"bufio"
	"bytes"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// bound is far longer than anything here takes: it ends a wait for
	// something that will never come.
	bound = 60 * time.Second
	tick  = 200 * time.Millisecond

	console   = "http://192.0.2.20:7842"
	tailnet   = "https://desk.example.test:8443"
	configAt  = ".config/slop-voice/slop-voice-config.yaml"
	secretAt  = ".config/slop-voice/secret"
	unitAt    = ".config/systemd/user/slop-voice.service"
	modelAt   = ".local/share/slop-voice/models/mine/model.bin"
	providers = `
allowed_origins: ["` + console + `", "` + tailnet + `"]
selected: {transcription: hear, synthesis: say}
transcription: {hear: {adapter: openai-compatible, model: stub-model, endpoint: "http://` + speechAt + `/v1"}}
synthesis: {say: {adapter: openai-compatible, model: stub-model, endpoint: "http://` + speechAt + `/v1", voices: [amy]}}
`
)

// host is a machine: one of run.sh's containers.
type host struct {
	t  *testing.T
	id string
	// since is where the journal was as the test began.
	since string
}

func machines(t *testing.T) (voice, desk *host) {
	t.Helper()
	if os.Getenv("VOICE") == "" {
		t.Skip("needs run.sh's containers")
	}
	voice, desk = &host{t: t, id: os.Getenv("VOICE")}, &host{t: t, id: os.Getenv("DESK")}
	t.Cleanup(func() {
		if t.Failed() {
			t.Log(voice.journal())
		}
		_, _ = voice.try("slop-voice service uninstall; rm -rf ~/voice.yaml ~/.config/slop-voice ~/.local/share/slop-voice ~/.local/bin")
	})
	_, voice.since, _ = strings.Cut(voice.do("journalctl --user --lines 0 --show-cursor"), "cursor: ")
	voice.do("mkdir -p ~/.local/bin && ln -s /e2e/slop-voice ~/.local/bin/slop-voice")
	return voice, desk
}

func (h *host) command(user string, env []string, args ...string) *exec.Cmd {
	docker := []string{"exec", "--interactive", "--user", user, "--workdir", "/home/ada"}
	for _, e := range append(env, "HOME=/home/ada", "XDG_RUNTIME_DIR=/run/user/1000", "PATH=/home/ada/.local/bin:/usr/sbin:/usr/bin") {
		docker = append(docker, "--env", e)
	}
	return exec.Command("docker", append(append(docker, h.id), args...)...)
}

// try runs a shell command as the user.
func (h *host) try(script string) (string, error) {
	out, err := h.command("ada", nil, "sh", "-c", script).CombinedOutput()
	return string(out), err
}

func (h *host) do(script string) string {
	h.t.Helper()
	out, err := h.try(script)
	require.NoError(h.t, err, "%s\n%s", script, out)
	return out
}

func (h *host) root(args ...string) {
	h.t.Helper()
	out, err := h.command("root", nil, args...).CombinedOutput()
	require.NoError(h.t, err, "%s\n%s", args, out)
}

func (h *host) write(path, text string) {
	h.t.Helper()
	c := h.command("ada", nil, "sh", "-c", "umask 077; mkdir -p \"$(dirname '"+path+"')\"; cat > '"+path+"'")
	c.Stdin = strings.NewReader(text)
	out, err := c.CombinedOutput()
	require.NoError(h.t, err, string(out))
}

func (h *host) journal() string {
	script := "journalctl --user --no-pager -u slop-voice"
	if h.since != "" {
		script += " --after-cursor '" + strings.TrimSpace(h.since) + "'"
	}
	out, _ := h.try(script)
	return out
}

// pid is the running service's process.
func (h *host) pid() string {
	h.t.Helper()
	pid := strings.TrimSpace(h.do("systemctl --user show -p MainPID --value slop-voice"))
	require.NotEqual(h.t, "0", pid, "it isn't running")
	return pid
}

// becomesReady waits, without the service commands' help.
func (h *host) becomesReady(flags string) {
	h.t.Helper()
	require.EventuallyWithT(h.t, func(c *assert.CollectT) {
		out, err := h.try("slop-voice health " + flags)
		assert.NoError(c, err, out)
	}, bound, tick)
}

// runs has the machine play a role until stop is called, or the test ends.
func (h *host) runs(name string, env ...string) (stop func()) {
	h.t.Helper()
	c := h.command("ada", append(env, "ROLE="+name), "/e2e/install.test", "-test.run", "^"+name+"$", "-test.v")
	in, err := c.StdinPipe()
	require.NoError(h.t, err)
	out, err := c.StdoutPipe()
	require.NoError(h.t, err)
	require.NoError(h.t, c.Start())
	stopped := false
	stop = func() {
		if stopped {
			return
		}
		stopped = true
		_ = in.Close()
		_, _ = io.Copy(io.Discard, out)
		assert.NoError(h.t, c.Wait(), name)
	}
	h.t.Cleanup(stop)
	lines := bufio.NewScanner(out)
	for lines.Scan() {
		if strings.Contains(lines.Text(), up) {
			return stop
		}
	}
	require.FailNow(h.t, name+" didn't start")
	return stop
}

// visit has a page on the machine use voice at url, and is what came of
// asking whether it is ready and of talking.
func (h *host) visit(url string, env ...string) (readiness, stream string) {
	h.t.Helper()
	c := h.command("ada", append(env, "ROLE="+pageRole, "URL="+url), "/e2e/install.test", "-test.run", "^"+pageRole+"$", "-test.v")
	out, err := c.CombinedOutput()
	require.NoError(h.t, err, string(out))
	for line := range bytes.Lines(out) {
		if _, v, ok := strings.Cut(strings.TrimSpace(string(line)), outcome); ok {
			if r, ok := strings.CutPrefix(v, "readiness "); ok {
				readiness = r
			}
			if s, ok := strings.CutPrefix(v, "stream "); ok {
				stream = s
			}
		}
	}
	return readiness, stream
}

func (h *host) works(url string, env ...string) {
	h.t.Helper()
	readiness, stream := h.visit(url, env...)
	assert.Equal(h.t, "ready: true", readiness)
	assert.Equal(h.t, "heard: "+said, stream)
}

func (h *host) refused(code, url string, env ...string) {
	h.t.Helper()
	readiness, stream := h.visit(url, env...)
	assert.Equal(h.t, "refused: "+code, readiness)
	assert.Equal(h.t, "refused: "+code, stream)
}

func TestLifecycle(t *testing.T) {
	voice, _ := machines(t)
	const url = "http://127.0.0.1:7440"
	out, err := voice.try("slop-voice service install")
	require.Error(t, err, "there is no config")
	assert.Contains(t, out, "no such file")
	_, err = voice.try("test -e " + unitAt)
	require.Error(t, err, "nothing is installed")

	voice.write(configAt, providers)
	voice.write(modelAt, "weights")
	out = voice.do("slop-voice service install")
	assert.Contains(t, out, "transcription: failed unreachable", "the service runs, though its model's server doesn't")
	assert.NotContains(t, out, "enable-linger")
	first := voice.pid()

	stopSpeech := voice.runs(speechRole)
	assert.Contains(t, voice.do("slop-voice service install --wait"), "voice is ready")
	second := voice.pid()
	assert.NotEqual(t, first, second, "installing again restarts it")
	voice.works(url, "ORIGIN="+console)
	out = voice.do("slop-voice service status")
	assert.Contains(t, out, "enabled: true")
	assert.Contains(t, out, "ready: true")
	assert.Contains(t, voice.do("slop-voice config reload"), "transcription: unchanged", "commands reach the service")

	voice.do("slop-voice service restart --wait")
	third := voice.pid()
	assert.NotEqual(t, second, third)
	voice.works(url, "ORIGIN="+console)

	voice.do("kill -KILL " + third)
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		now, err := voice.try("systemctl --user show -p MainPID --value slop-voice")
		assert.NoError(c, err)
		assert.NotContains(c, []string{"0", third}, strings.TrimSpace(now))
	}, bound, tick)
	voice.becomesReady("")
	voice.works(url, "ORIGIN="+console)

	// What a boot does, with nobody logged in.
	voice.root("systemctl", "restart", "user@1000.service")
	voice.becomesReady("")

	voice.do("slop-voice service stop")
	out, err = voice.try("slop-voice health")
	require.Error(t, err)
	assert.Contains(t, out, "no service at")
	assert.Contains(t, voice.do("slop-voice service status"), "running: false")
	voice.do("slop-voice service start --wait")

	stopSpeech()
	out, err = voice.try("slop-voice service restart --wait --timeout 1s")
	require.Error(t, err)
	assert.Contains(t, out, "unreachable")
	assert.Contains(t, out, "not ready after 1s")

	journal := voice.journal()
	assert.Contains(t, journal, "msg=serving", "the journal has its log")
	assert.NotContains(t, journal, said)

	last := voice.pid()
	voice.do("slop-voice service uninstall")
	_, err = voice.try("test -e /proc/" + last + " || test -e " + unitAt)
	require.Error(t, err, "the process and the unit are gone")
	assert.Equal(t, "weights", voice.do("cat "+modelAt))
	assert.Equal(t, providers, voice.do("cat "+configAt))
}

// A Tailscale address may turn up after the service has started, at boot.
func TestAnAddressThatTurnsUpLate(t *testing.T) {
	voice, _ := machines(t)
	voice.runs(speechRole)
	voice.write("voice.yaml", "listen: 198.51.100.7:7440"+providers)
	out, err := voice.try("slop-voice service install --config voice.yaml")
	require.Error(t, err)
	assert.Contains(t, out, "doesn't answer at 198.51.100.7:7440")
	voice.root("ip", "address", "add", "198.51.100.7/32", "dev", "lo")
	t.Cleanup(func() { voice.root("ip", "address", "del", "198.51.100.7/32", "dev", "lo") })
	voice.becomesReady("--config voice.yaml")
}

// Each deployment that docs/deployment.md describes. "Console" is the machine
// whose address the page is opened at, and so the one that has any gateway.
func TestDeployments(t *testing.T) {
	const secret = "open-sesame"
	for name, separate := range map[string]bool{"same machine": false, "separate machine": true} {
		t.Run(name, func(t *testing.T) {
			voice, desk := machines(t)
			voice.runs(speechRole)
			from, listen, direct := voice, "127.0.0.1:7440", "http://127.0.0.1:7440"
			if separate {
				voice.write(configAt, "listen: 127.0.0.1:7440"+providers)
				voice.do("slop-voice service install --wait")
				desk.refused("unavailable", "http://voice:7440", "ORIGIN="+console)
				from, listen, direct = desk, "0.0.0.0:7440", "http://voice:7440"
			}

			// No gateway and no secret.
			voice.write(configAt, "listen: "+listen+providers)
			voice.do("slop-voice service install --wait")
			from.works(direct, "ORIGIN="+console)
			from.works(direct, "ORIGIN="+tailnet)
			from.refused("permission_denied", direct, "ORIGIN=https://elsewhere.example.test")
			warned := strings.Count(voice.journal(), "anyone who can reach this address")
			assert.Equal(t, separate, warned > 0)

			// A gateway with a sign-in, which adds the secret.
			voice.write(secretAt, secret)
			voice.write(configAt, "secret_file: secret\nlisten: "+listen+providers)
			from.runs(gatewayRole, "BACKEND="+direct, "SECRET="+secret)
			voice.do("slop-voice service restart --wait")
			const gateway = "https://127.0.0.1:8443"
			from.works(gateway, "ORIGIN="+tailnet, "COOKIE="+cookie)
			from.refused("unauthenticated", gateway, "ORIGIN="+tailnet)
			from.refused("permission_denied", gateway, "ORIGIN=https://elsewhere.example.test", "COOKIE="+cookie)
			from.refused("unauthenticated", direct, "ORIGIN="+tailnet)
			from.refused("unauthenticated", direct, "ORIGIN="+tailnet, "SECRET=wrong")
			voice.do("slop-voice service restart --wait")
			from.works(gateway, "ORIGIN="+tailnet, "COOKIE="+cookie)
			assert.NotContains(t, voice.journal(), secret)
		})
	}
}
