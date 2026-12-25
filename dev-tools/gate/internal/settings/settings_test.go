package settings_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/dev-tools/gate/internal/queue"
	"github.com/lowaa/slop-factory/dev-tools/gate/internal/settings"
)

func machine(t *testing.T, env map[string]string) *settings.Machine {
	t.Helper()
	return &settings.Machine{Getenv: func(k string) string { return env[k] }, Home: t.TempDir(), CPUs: 20, MemGB: 64}
}

func write(t *testing.T, path, text string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
}

func TestDefaultsComeFromTheMachine(t *testing.T) {
	t.Parallel()
	m := machine(t, nil)
	s, err := settings.Load(m)
	require.NoError(t, err)
	assert.Equal(t, &settings.Settings{
		Rules:   queue.Rules{Budget: queue.Need{CPUs: 16, MemGB: 40}, Pass: 5 * time.Minute, Hold: 10 * time.Minute},
		Default: queue.Need{CPUs: 4, MemGB: 4},
		Cap:     settings.Cap{Factor: 3, MinGB: 8},
		Dir:     filepath.Join(m.Home, ".cache"),
		Log:     filepath.Join(m.Home, ".local/state/slop-gate/runs.jsonl"),
	}, s)

	m.CPUs, m.MemGB = 1, 0
	s, err = settings.Load(m)
	require.NoError(t, err)
	assert.Equal(t, queue.Need{CPUs: 1, MemGB: 8}, s.Rules.Budget, "one core, and memory that can't be told")
}

func TestTheConfigThenTheEnvironment(t *testing.T) {
	t.Parallel()
	env := map[string]string{"GATE_CPUS": "3", "GATE_HOLD_SECONDS": "0", "GATE_DIR": "/d", "GATE_LOG": "/l"}
	m := machine(t, env)
	write(t, filepath.Join(m.Home, ".config/slop-gate/config"), `
# This machine also runs a database.
cpus = 12   # of 20
mem_gb=30.5
default_cpus = 2
default_mem_gb = 3
mem_limit_factor = 2.5
mem_limit_min_gb = 6
pass_seconds = 60
hold_seconds = 90
`)
	s, err := settings.Load(m)
	require.NoError(t, err)
	assert.Equal(t, &settings.Settings{
		Rules:   queue.Rules{Budget: queue.Need{CPUs: 3, MemGB: 30.5}, Pass: time.Minute},
		Default: queue.Need{CPUs: 2, MemGB: 3}, Cap: settings.Cap{Factor: 2.5, MinGB: 6}, Dir: "/d", Log: "/l",
	}, s)

	env["XDG_CONFIG_HOME"] = "relative"
	s, err = settings.Load(m)
	require.NoError(t, err)
	assert.Equal(t, 30.5, s.Rules.Budget.MemGB, "a relative XDG_CONFIG_HOME is ignored in favour of the home default")

	env["XDG_CONFIG_HOME"] = filepath.Join(m.Home, "xdg")
	write(t, filepath.Join(m.Home, "xdg/slop-gate/config"), "mem_gb = 7")
	s, err = settings.Load(m)
	require.NoError(t, err)
	assert.Equal(t, 7.0, s.Rules.Budget.MemGB)

	env["GATE_CONFIG"] = filepath.Join(m.Home, "mine")
	write(t, env["GATE_CONFIG"], "mem_gb = 8")
	s, err = settings.Load(m)
	require.NoError(t, err)
	assert.Equal(t, 8.0, s.Rules.Budget.MemGB)
}

func TestTheLimitIsWithinTheBudget(t *testing.T) {
	t.Parallel()
	c := &settings.Cap{Factor: 3, MinGB: 8}
	for reserved, want := range map[float64]float64{1: 8, 4: 12, 10: 30, 20: 40, 40: 40} {
		assert.Equal(t, want, c.Of(reserved, 40), "%g GB", reserved)
	}
	assert.Equal(t, 5.0, c.Of(1, 5), "a small machine")

	_, err := settings.Load(machine(t, map[string]string{"GATE_MEM_LIMIT_FACTOR": "0.5"}))
	require.ErrorContains(t, err, "mem_limit_factor")
	s, err := settings.Load(machine(t, map[string]string{"GATE_MEM_LIMIT_FACTOR": "0"}))
	require.NoError(t, err)
	assert.Zero(t, s.Cap.Factor)
}

func TestUrgentFromTheEnvironment(t *testing.T) {
	t.Parallel()
	for value, want := range map[string]bool{"1": true, "true": true, "0": false, "": false} {
		s, err := settings.Load(machine(t, map[string]string{"GATE_URGENT": value}))
		require.NoError(t, err)
		assert.Equal(t, want, s.Urgent, "%q", value)
	}
	_, err := settings.Load(machine(t, map[string]string{"GATE_URGENT": "very"}))
	require.ErrorContains(t, err, "GATE_URGENT")
}

func TestAWrongSettingIsAnError(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]string{
		"cpus = many":      `:1: cpus: "many"`,
		"\ncpus = 0":       `:2: cpus: "0"`,
		"mem_gb = -1":      `mem_gb: "-1"`,
		"mem_gb = NaN":     `mem_gb: "NaN"`,
		"mem_gb = Inf":     `mem_gb: "Inf"`,
		"cpus":             `cpus: ""`,
		"cores = 4":        `no setting is called "cores"`,
		"pass_seconds = -": `pass_seconds: "-"`,
	} {
		m := machine(t, nil)
		write(t, filepath.Join(m.Home, ".config/slop-gate/config"), text)
		_, err := settings.Load(m)
		assert.ErrorContains(t, err, want, "%q", text)
	}
	_, err := settings.Load(machine(t, map[string]string{"GATE_MEM_GB": "0"}))
	require.ErrorContains(t, err, "GATE_MEM_GB")
	_, err = settings.Load(machine(t, map[string]string{"GATE_CONFIG": "/no/such/file"}))
	require.ErrorContains(t, err, "/no/such/file", "a config asked for by name must be there")
	_, err = settings.Load(&settings.Machine{Getenv: func(string) string { return "" }, CPUs: 4})
	require.ErrorContains(t, err, "HOME")
}
