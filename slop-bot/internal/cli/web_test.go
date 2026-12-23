//go:build !cli_only

package cli

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/execx"
	"github.com/lowaa/slop-factory/slop-bot/internal/platform"
	"github.com/lowaa/slop-factory/slop-bot/internal/service/servicetest"
)

func TestInstallWeb(t *testing.T) {
	t.Parallel()
	for _, goos := range []platform.OS{platform.Linux, platform.Darwin} {
		t.Run(string(goos), func(t *testing.T) {
			h := newInstallHarness(t)
			h.deps.Env.OS = goos
			h.deps.healthWait = time.Nanosecond
			h.runner.AnswerHealthy(goos, installUID)
			if goos == platform.Darwin {
				h.vars["XDG_RUNTIME_DIR"] = h.runtime
			}
			require.Zero(t, h.run(t, "install", "--web"), h.err.String()+h.out.String())
			cfg := readFile(t, h.configFile())
			assert.Contains(t, cfg, "enabled: true")
			assert.Contains(t, h.out.String(), "127.0.0.1:7842")
			assert.Contains(t, h.out.String(), h.configFile())
			unit := h.unit()
			if goos == platform.Darwin {
				unit = filepath.Join(h.home, "Library", "LaunchAgents", "dev.slop-bot.daemon.plist")
			}
			assert.Contains(t, readFile(t, unit), "daemon")
			for _, web := range []string{"", "web: {enabled: false, listen: '0.0.0.0:9999'}\n", "web: {enabled: true, listen: '[::]:9999'}\n"} {
				mine := "# keep\nworkspace_dir: ~/mine\n" + web
				require.NoError(t, os.WriteFile(h.configFile(), []byte(mine), 0o600))
				require.Zero(t, h.run(t, "install", "--web"), h.err.String())
				updated := readFile(t, h.configFile())
				switch {
				case web == "":
					assert.True(t, strings.HasPrefix(updated, mine))
					assert.Contains(t, updated, "enabled: true")
				case strings.Contains(web, "false"):
					assert.Contains(t, h.out.String(), "disabled")
					assert.Equal(t, mine, updated)
				default:
					assert.Contains(t, h.out.String(), "NO LOGIN")
					assert.Equal(t, mine, updated)
				}
				require.Zero(t, h.run(t, "install"), h.err.String())
				assert.Equal(t, updated, readFile(t, h.configFile()))
			}
		})
	}
}

func TestWebOpen(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	stop := startDaemon(t, h)
	require.NotZero(t, h.run(t, "web", "open"))
	assert.Contains(t, h.err.String(), "disabled")
	stop()
	require.NoError(t, os.WriteFile(h.config, []byte("user: ada\nweb: {enabled: true, listen: '127.0.0.1:0'}\n"), 0o600))
	startDaemon(t, h)
	require.Zero(t, h.run(t, "health"))
	_, rest, ok := strings.Cut(h.out.String(), "http://")
	require.True(t, ok)
	base, _, ok := strings.Cut(rest, "\n")
	require.True(t, ok)
	_, port, err := net.SplitHostPort(base)
	require.NoError(t, err)
	assert.NotEqual(t, "0", port)
	runner := servicetest.NewRunner()
	h.deps.Commands = runner
	for _, bin := range []string{"xdg-open", "open"} {
		if bin == "open" {
			h.deps.Env.OS = platform.Darwin
		}
		command := bin + " http://" + base
		runner.AnswerOK(command)
		require.Zero(t, h.run(t, "web", "open"), h.err.String())
		assert.Contains(t, h.out.String(), h.config)
		assert.Contains(t, h.out.String(), "http://"+base)
		assert.Contains(t, runner.Calls(), command)
		runner.Answer(command, &execx.Result{ExitCode: 1})
		assert.NotZero(t, h.run(t, "web", "open"))
	}
}

func TestWebURL(t *testing.T) {
	t.Parallel()
	for addr, url := range map[string]string{"0.0.0.0:80": "http://127.0.0.1", "[::]:8342": "http://[::1]:8342", "192.0.2.1:80": "http://192.0.2.1", "[::1]:80": "http://[::1]", "bad": ""} {
		assert.Equal(t, url, webURL(addr))
	}
}

func TestInstallReportsActualPort(t *testing.T) {
	t.Parallel()
	h := newInstallHarness(t)
	h.deps.Env.OS = platform.Darwin
	h.vars["XDG_RUNTIME_DIR"] = h.runtime
	h.runner.AnswerHealthy(platform.Darwin, installUID)
	h.deps.healthWait = time.Nanosecond
	require.NoError(t, os.WriteFile(h.config, []byte("user: ada\nweb: {enabled: true, listen: '127.0.0.1:0'}\n"), 0o600))
	// Stand in for the already-started service with the real isolated daemon.
	startDaemon(t, h.harness)
	require.Zero(t, h.run(t, "--config", h.config, "install", "--web"), h.err.String())
	assert.Regexp(t, `web http://127\.0\.0\.1:[1-9][0-9]+ `, h.out.String())
}

func TestHealthReportsBothAddresses(t *testing.T) {
	t.Parallel()
	report := func(addr, origin string) string {
		var out strings.Builder
		require.NoError(t, writeHealth(&out, &api.Health{WebAddr: addr, WebExternalOrigin: origin, ConfigFile: "c.yaml"}, time.Time{}))
		return out.String()
	}
	assert.Contains(t, report("0.0.0.0:7842", "https://desk.test"),
		"web http://127.0.0.1:7842 (and this machine's network addresses)\nweb https://desk.test\nconfig c.yaml\n")
	assert.Contains(t, report("192.0.2.1:7842", "https://desk.test"), "web http://192.0.2.1:7842\nweb https://desk.test\n")
	assert.Contains(t, report("127.0.0.1:7842", ""), "web http://127.0.0.1:7842\nconfig c.yaml\n")

	h := newHarness(t)
	require.NoError(t, os.WriteFile(h.config, []byte("user: ada\nweb: {enabled: true, listen: '127.0.0.1:0', external_origin: 'https://desk.test'}\n"), 0o600))
	startDaemon(t, h)
	require.Zero(t, h.run(t, "health"))
	assert.Contains(t, h.out.String(), "\nweb https://desk.test\n")
}
