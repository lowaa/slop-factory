package cli_test

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	servicekit "github.com/lowaa/go-service-kit"
	"github.com/lowaa/go-service-kit/servicekittest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/cli"
	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/openaispeech"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/speechtest"
)

const (
	isActive = "systemctl --user is-active slop-voice.service"
	restart  = "systemctl --user restart slop-voice.service"
)

// machine is a user's account with a service manager that runs nothing. What
// a real one does is e2e/install's to test.
type machine struct {
	*servicekittest.Runner
	host *servicekit.Host
	// starts runs as the service is told to start.
	starts func()
}

func newMachine(t *testing.T) *machine {
	t.Helper()
	host := &servicekit.Host{OS: servicekit.Linux, Home: t.TempDir(), UID: 1000}
	m := &machine{Runner: servicekittest.NewHealthyRunner(&servicekit.Service{Name: "slop-voice"}, host), host: host}
	m.down()
	m.Answer("loginctl show-user 1000 -p Linger", &servicekit.Result{Stdout: "Linger=yes\n"})
	return m
}

func (m *machine) down() { m.Answer(isActive, &servicekit.Result{ExitCode: 3, Stdout: "inactive\n"}) }
func (m *machine) up()   { m.Answer(isActive, &servicekit.Result{Stdout: "active\n"}) }

func (m *machine) Run(ctx context.Context, name string, args ...string) (*servicekit.Result, error) {
	res, err := m.Runner.Run(ctx, name, args...)
	if line := strings.Join(args, " "); m.starts != nil && (strings.Contains(line, " restart ") || strings.Contains(line, " start ")) {
		m.starts()
	}
	return res, err
}

func (m *machine) options() *cli.Options {
	return &cli.Options{Host: m.host, Runner: m, AnswerIn: waitFor}
}

func (m *machine) unit(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(m.host.Home, ".config", "systemd", "user", "slop-voice.service"))
	require.NoError(t, err)
	return string(raw)
}

// ready is the config of a service on an address of its own whose voice is
// ready, and has m run it.
func ready(t *testing.T, m *machine) (path string) {
	t.Helper()
	stub := speechtest.New(t)
	return runs(t, m, cli.Registry(t.TempDir()), speechtest.YAML(openaispeech.Name, stub, stub))
}

// runs has m run a service with registry's providers and yaml's config, whose
// path it returns.
func runs(t *testing.T, m *machine, registry provider.Registry, yaml string) (path string) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	address := l.Addr().String()
	require.NoError(t, l.Close())
	yaml = "listen: " + address + "\n" + yaml
	path = write(t, yaml)
	m.starts = func() {
		serve(t, &cli.Options{Listen: address, Registry: registry}, yaml)
		m.up()
	}
	return path
}

func TestInstallingTheService(t *testing.T) {
	m := newMachine(t)
	path := ready(t, m)
	data := filepath.Join(t.TempDir(), "my data")
	t.Setenv("XDG_DATA_HOME", data)
	t.Setenv("PATH", "/usr/bin:bin:/bin")
	out, err := run(t.Context(), m.options(), "service", "install", "--config", path, "--wait")
	require.NoError(t, err, out)
	for _, want := range []string{
		"config: " + path, "models: " + data, "journalctl --user", "isn't absolute: bin", "transcription: ready", "voice is ready",
	} {
		assert.Contains(t, out, want)
	}
	assert.NotContains(t, out, "enable-linger")
	unit := m.unit(t)
	for _, want := range []string{
		`"serve"`, `"PATH=/usr/bin:/bin"`, `"SLOP_VOICE_CONFIG=` + path + `"`, `"XDG_DATA_HOME=` + data + `"`,
		"NoNewPrivileges=yes", "UMask=0077", "StartLimitIntervalSec=0", "TimeoutStopSec=30",
	} {
		assert.Contains(t, unit, want)
	}

	out, err = run(t.Context(), m.options(), "service", "status")
	require.NoError(t, err)
	assert.Contains(t, out, "running: true (active)")
	assert.Contains(t, out, "config: "+path)
	assert.Contains(t, out, "ready: true")
	assert.NotContains(t, out, "models:")

	t.Setenv("XDG_DATA_HOME", "/elsewhere")
	out, err = run(t.Context(), m.options(), "service", "status")
	require.NoError(t, err)
	assert.Contains(t, out, "the service's are in "+data+"/slop-voice/models, and this shell's commands use /elsewhere/")

	out, err = run(t.Context(), m.options(), "service", "uninstall")
	require.NoError(t, err)
	assert.Contains(t, out, "kept: "+path+" and "+data)
	assert.FileExists(t, path)
}

func TestInstallSaysWhenLingerIsOff(t *testing.T) {
	m := newMachine(t)
	path := ready(t, m)
	m.Answer("loginctl show-user 1000 -p Linger", &servicekit.Result{Stdout: "Linger=no\n"})
	out, err := run(t.Context(), m.options(), "service", "install", "--config", path)
	require.NoError(t, err)
	assert.Contains(t, out, "loginctl enable-linger")
}

// Nothing is touched when the service couldn't start: systemd would try it
// for ever, or a working one would be lost.
func TestWhatCouldntStartIsntInstalledOrRestarted(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = taken.Close() }()
	for name, tc := range map[string]struct{ yaml, want string }{
		"a bad config":     {"nope: 1", "nope"},
		"no secret":        {"secret_file: none", "secret_file"},
		"an address taken": {"listen: " + taken.Addr().String(), "something else is listening"},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMachine(t)
			good := ready(t, m)
			_, err := run(t.Context(), m.options(), "service", "install", "--config", write(t, tc.yaml))
			require.ErrorContains(t, err, tc.want)
			assert.NoFileExists(t, filepath.Join(m.host.Home, ".config", "systemd", "user", "slop-voice.service"))

			_, err = run(t.Context(), m.options(), "service", "install", "--config", good)
			require.NoError(t, err)
			m.down()
			m.Reset()
			require.NoError(t, os.WriteFile(good, []byte(tc.yaml), 0o600))
			_, err = run(t.Context(), m.options(), "service", "restart")
			require.ErrorContains(t, err, tc.want)
			assert.NotContains(t, m.Calls(), restart)
		})
	}
	m := newMachine(t)
	m.Fail("systemctl --user show-environment", errors.New("no bus"))
	_, err = run(t.Context(), m.options(), "service", "install", "--config", write(t, ""))
	require.ErrorIs(t, err, servicekit.ErrNoServiceManager)
}

// A service that runs is left running when the address it is to move to is
// another program's.
func TestARunningServiceIsntMovedToATakenAddress(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = taken.Close() }()
	m := newMachine(t)
	path := ready(t, m)
	_, err = run(t.Context(), m.options(), "service", "install", "--config", path)
	require.NoError(t, err)
	unit := m.unit(t)
	m.Reset()
	require.NoError(t, os.WriteFile(path, []byte("listen: "+taken.Addr().String()), 0o600))
	for _, args := range [][]string{{"restart"}, {"install", "--config", path}} {
		_, err = run(t.Context(), m.options(), append([]string{"service"}, args...)...)
		require.ErrorContains(t, err, "something else is listening")
	}
	assert.NotContains(t, m.Calls(), restart)
	assert.Equal(t, unit, m.unit(t))
}

func TestStartingAndStoppingTheService(t *testing.T) {
	m := newMachine(t)
	for _, command := range []string{"start", "restart", "stop", "uninstall"} {
		_, err := run(t.Context(), m.options(), "service", command)
		require.ErrorIs(t, err, servicekit.ErrNotInstalled, command)
		require.ErrorContains(t, err, "service install", command)
	}
	out, err := run(t.Context(), m.options(), "service", "status")
	require.NoError(t, err)
	assert.Contains(t, out, "installed: false")

	path := ready(t, m)
	_, err = run(t.Context(), m.options(), "service", "install", "--config", path)
	require.NoError(t, err)
	// It runs now, so its own address isn't something else's.
	m.starts = nil
	for _, command := range []string{"start", "restart"} {
		out, err = run(t.Context(), m.options(), "service", command, "--wait")
		require.NoError(t, err)
		assert.Contains(t, out, "voice is ready")
	}
	_, err = run(t.Context(), m.options(), "service", "restart", "--config", "/another.yaml")
	require.ErrorContains(t, err, "the service uses "+path)
	out, err = run(t.Context(), m.options(), "service", "stop")
	require.NoError(t, err)
	assert.Equal(t, "stopped\n", out)
	assert.Contains(t, m.Calls(), "systemctl --user stop slop-voice.service")

	m.Fail("systemctl --user restart slop-voice.service", errors.New("refused"))
	_, err = run(t.Context(), m.options(), "service", "restart")
	require.ErrorContains(t, err, "refused")
}

func TestAStartedServiceThatDoesntAnswer(t *testing.T) {
	m := newMachine(t)
	path := ready(t, m)
	m.starts = nil
	o := m.options()
	o.AnswerIn = time.Millisecond
	_, err := run(t.Context(), o, "service", "install", "--config", path)
	require.ErrorContains(t, err, "doesn't answer at 127.0.0.1:")
	require.ErrorContains(t, err, "journalctl")

	m.up()
	out, err := run(t.Context(), o, "service", "status", "--json")
	require.NoError(t, err)
	var got struct {
		Running   bool
		Problem   string
		Readiness any
	}
	require.NoError(t, json.Unmarshal([]byte(out), &got))
	assert.True(t, got.Running)
	assert.Contains(t, got.Problem, "no service at")
	assert.Nil(t, got.Readiness)

	require.NoError(t, os.WriteFile(path, []byte("nope: 1"), 0o600))
	out, err = run(t.Context(), o, "service", "status")
	require.NoError(t, err)
	assert.Contains(t, out, "problem: config:")
}

// Started and ready are different things: a model can take minutes to load.
func TestStartedButNotReady(t *testing.T) {
	load := make(chan struct{})
	registry := provider.Registry{"slow": {
		Info: config.AdapterInfo{Kinds: config.Kinds(), Local: true},
		New: func(ctx context.Context, _ *config.Profile) (provider.Provider, error) {
			select {
			case <-load:
			case <-ctx.Done():
			}
			return nil, ctx.Err()
		},
	}}
	defer close(load)
	m := newMachine(t)
	path := runs(t, m, registry, "selected: {transcription: a}\ntranscription: {a: {adapter: slow, model: m}}")
	o := m.options()
	o.Registry = registry
	out, err := run(t.Context(), o, "service", "install", "--config", path)
	require.NoError(t, err)
	assert.Contains(t, out, "transcription: loading")
	assert.Contains(t, out, "isn't ready yet")
	m.starts = nil
	out, err = run(t.Context(), o, "service", "install", "--config", path, "--wait", "--timeout", "300ms")
	require.ErrorContains(t, err, "not ready after 300ms")
	assert.Contains(t, out, "transcription: loading")
}

// --wait outlasts a provider that comes up later than the service.
func TestWaitingForAProvider(t *testing.T) {
	stub := speechtest.New(t)
	load := make(chan struct{})
	registry := cli.Registry(t.TempDir())
	usual := registry[openaispeech.Name]
	late := *usual
	late.New = func(ctx context.Context, p *config.Profile) (provider.Provider, error) {
		select {
		case <-load:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return usual.New(ctx, p)
	}
	registry[openaispeech.Name] = &late
	m := newMachine(t)
	path := runs(t, m, registry, speechtest.YAML(openaispeech.Name, stub, stub))
	start := m.starts
	m.starts = func() {
		start()
		out, err := run(t.Context(), m.options(), "health", "--config", path)
		assert.EqualError(t, err, "not ready")
		assert.Contains(t, out, "transcription: loading")
		close(load)
	}
	out, err := run(t.Context(), m.options(), "service", "install", "--config", path, "--wait")
	require.NoError(t, err)
	assert.Contains(t, out, "voice is ready")

	ctx, cancel := context.WithCancel(t.Context())
	m.starts = cancel
	_, err = run(ctx, m.options(), "service", "install", "--config", path, "--wait")
	require.ErrorIs(t, err, context.Canceled, "Ctrl-C ends the wait")
}

func TestTheServiceIsForLinuxOnly(t *testing.T) {
	m := newMachine(t)
	m.host.OS = servicekit.Darwin
	for _, command := range []string{"install", "status", "stop"} {
		_, err := run(t.Context(), m.options(), "service", command, "--config", write(t, ""))
		require.ErrorContains(t, err, "Linux only")
	}
}

// A unit written by hand, or by a version that didn't say which config.
func TestAUnitThatDoesntSayItsConfig(t *testing.T) {
	m := newMachine(t)
	path := ready(t, m)
	_, err := run(t.Context(), m.options(), "service", "install", "--config", path)
	require.NoError(t, err)
	file := filepath.Join(m.host.Home, ".config", "systemd", "user", "slop-voice.service")
	require.NoError(t, os.WriteFile(file, []byte(strings.ReplaceAll(m.unit(t), "SLOP_VOICE_CONFIG", "OTHER")), 0o600))
	_, err = run(t.Context(), m.options(), "service", "restart")
	require.ErrorContains(t, err, "run `slop-voice service install` again")
	for _, command := range []string{"stop", "uninstall"} {
		_, err = run(t.Context(), m.options(), "service", command)
		require.NoError(t, err, "it needs no config")
	}
	assert.NoFileExists(t, file)
}

func TestTheConfigComesFromTheEnvironment(t *testing.T) {
	path := write(t, "listen: 127.0.0.1:7999")
	t.Setenv(config.PathVariable, path)
	out, err := run(t.Context(), &cli.Options{}, "config", "check")
	require.NoError(t, err)
	assert.Contains(t, out, "127.0.0.1:7999")
	out, err = run(t.Context(), &cli.Options{}, "config", "check", "--config", write(t, ""))
	require.NoError(t, err)
	assert.Contains(t, out, config.DefaultListen, "the flag wins")
}

func TestWhatTheServiceManagerRefusesIsReported(t *testing.T) {
	m := newMachine(t)
	path := ready(t, m)
	refused := errors.New("refused")
	service := func(args ...string) error {
		_, err := run(t.Context(), m.options(), append([]string{"service"}, args...)...)
		return err
	}
	m.Fail("systemctl --user enable slop-voice.service", refused)
	require.ErrorIs(t, service("install", "--config", path), refused)
	m.AnswerOK("systemctl --user enable slop-voice.service")
	require.NoError(t, service("install", "--config", path))

	m.Fail("systemctl --user stop slop-voice.service", refused)
	require.ErrorIs(t, service("stop"), refused)
	m.Fail("systemctl --user disable --now slop-voice.service", refused)
	require.ErrorIs(t, service("uninstall"), refused)
	assert.NotEmpty(t, m.unit(t), "it is still there")
	require.ErrorContains(t, service("status", "--config", "/another.yaml"), "the service uses "+path)
	m.Fail(isActive, refused)
	require.ErrorIs(t, service("status"), refused)
	require.ErrorIs(t, service("restart"), refused)
}

// With no home there is nowhere to install to.
func TestAnAccountWithNoHome(t *testing.T) {
	path := write(t, "")
	t.Setenv("HOME", "")
	_, err := run(t.Context(), &cli.Options{}, "service", "status", "--config", path)
	require.ErrorContains(t, err, "HOME")
}
