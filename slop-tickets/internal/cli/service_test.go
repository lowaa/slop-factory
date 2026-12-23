package cli_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	servicekit "github.com/lowaa/go-service-kit"
	"github.com/lowaa/go-service-kit/servicekittest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-tickets/internal/cli"
)

// serviceHost is a machine whose service manager only records what it is asked.
type serviceHost struct {
	kit    *servicekit.Options
	runner *servicekittest.Runner
	unit   string
}

func newServiceHost(t *testing.T) *serviceHost {
	t.Helper()
	host := &servicekit.Host{OS: servicekit.Linux, Home: t.TempDir(), UID: 1000}
	runner := servicekittest.NewHealthyRunner(&servicekit.Service{Name: "slop-tickets"}, host)
	return &serviceHost{
		kit: &servicekit.Options{Host: host, Runner: runner}, runner: runner,
		unit: filepath.Join(host.Home, ".config", "systemd", "user", "slop-tickets.service"),
	}
}

func (h *serviceHost) run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	c := cli.New(h.kit)
	var out bytes.Buffer
	c.SetOut(&out)
	c.SetErr(&out)
	c.SetArgs(append([]string{"service"}, args...))
	err := c.ExecuteContext(t.Context())
	return out.String(), err
}

func TestServiceInstallTakesOverACopiedUnit(t *testing.T) {
	t.Parallel()
	h := newServiceHost(t)
	require.NoError(t, os.MkdirAll(filepath.Dir(h.unit), 0o700))
	require.NoError(t, os.WriteFile(h.unit, []byte("[Service]\nExecStart=%h/.local/bin/slop-tickets serve\n"), 0o600))
	h.runner.Answer("loginctl show-user 1000 -p Linger", &servicekit.Result{Stdout: "Linger=no\n"})

	out, err := h.run(t, "install")
	require.NoError(t, err)
	assert.Contains(t, out, "installed "+h.unit)
	assert.Contains(t, out, "loginctl enable-linger")
	self, err := os.Executable()
	require.NoError(t, err)
	unit, err := os.ReadFile(h.unit)
	require.NoError(t, err)
	for _, line := range []string{
		`ExecStart="` + self + `" "serve"`, "StartLimitIntervalSec=0", "Restart=on-failure", "RestartSec=5000ms",
		"EnvironmentFile=-%h/.config/slop-tickets/env", "UMask=0077", "NoNewPrivileges=yes",
	} {
		assert.Contains(t, string(unit), "\n"+line+"\n")
	}
	assert.NotContains(t, string(unit), "%h/.local/bin", "the copied unit is replaced, not added to")
	assert.NotContains(t, string(unit), "\nEnvironment=", "settings come from the env file alone")
	assert.Subset(t, h.runner.Calls(), []string{
		"systemctl --user daemon-reload", "systemctl --user enable slop-tickets.service", "systemctl --user restart slop-tickets.service",
	})

	h.runner.Answer("loginctl show-user 1000 -p Linger", &servicekit.Result{Stdout: "Linger=yes\n"})
	out, err = h.run(t, "install")
	require.NoError(t, err)
	assert.NotContains(t, out, "enable-linger", "it is on already")
}

func TestServiceControl(t *testing.T) {
	t.Parallel()
	h := newServiceHost(t)
	for _, action := range []string{"start", "stop", "restart", "uninstall"} {
		_, err := h.run(t, action)
		require.ErrorIs(t, err, servicekit.ErrNotInstalled, action)
	}
	out, err := h.run(t, "status")
	require.NoError(t, err)
	assert.Regexp(t, `false +false +false +not installed`, out)

	_, err = h.run(t, "install")
	require.NoError(t, err)
	h.runner.Answer("systemctl --user is-active slop-tickets.service", &servicekit.Result{Stdout: "failed\n", ExitCode: 3})
	out, err = h.run(t, "status")
	require.NoError(t, err)
	assert.Regexp(t, `true +true +false +failed`, out)

	for _, action := range []string{"start", "stop", "restart"} {
		h.runner.Reset()
		out, err = h.run(t, action)
		require.NoError(t, err)
		assert.Equal(t, action+": done\n", out)
		assert.Equal(t, []string{"systemctl --user " + action + " slop-tickets.service"}, h.runner.Calls())
	}
	h.runner.Reset()
	_, err = h.run(t, "uninstall")
	require.NoError(t, err)
	assert.Contains(t, h.runner.Calls(), "systemctl --user disable --now slop-tickets.service")
	assert.NoFileExists(t, h.unit)
}

func TestServiceRefusals(t *testing.T) {
	t.Parallel()
	all := []string{"install", "uninstall", "start", "stop", "restart", "status"}
	h := newServiceHost(t)
	for _, action := range all {
		_, err := h.run(t, action, "--db", "/elsewhere.db")
		require.ErrorContains(t, err, "SLOP_TICKETS_DB", action)
	}
	assert.Empty(t, h.runner.Calls())

	h.kit.Host.OS = servicekit.Darwin
	for _, action := range all {
		_, err := h.run(t, action)
		require.ErrorIs(t, err, servicekit.ErrUnsupported, action)
	}
	assert.Empty(t, h.runner.Calls())

	h = newServiceHost(t)
	h.runner.Fail("systemctl --user show-environment", errors.New("no bus"))
	_, err := h.run(t, "install")
	require.ErrorIs(t, err, servicekit.ErrNoServiceManager)
	assert.NoFileExists(t, h.unit)
	h.runner.Fail("loginctl show-user 1000 -p Linger", errors.New("no logind"))
	h.runner.AnswerOK("systemctl --user show-environment")
	_, err = h.run(t, "install")
	require.NoError(t, err)
	h.runner.Fail("systemctl --user is-active slop-tickets.service", errors.New("no bus"))
	_, err = h.run(t, "status")
	require.ErrorContains(t, err, "no bus")
}
