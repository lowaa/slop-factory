package cli_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/cli"
	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/control"
	"github.com/lowaa/slop-factory/slop-voice/internal/modeltest"
	"github.com/lowaa/slop-factory/slop-voice/internal/openaispeech"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/speechtest"
)

// shop is a slop-voice with made-up models to install.
type shop struct {
	t      *testing.T
	server *modeltest.Server
	engine *modeltest.Engine
	o      *cli.Options
	config string
}

const wants = `
selected: {transcription: %s, synthesis: say}
transcription:
  hear: {adapter: test-engine, model: ears}
  better: {adapter: test-engine, model: big-ears}
  away: {adapter: openai-compatible, model: theirs, endpoint: "http://127.0.0.1:1"}
synthesis:
  say: {adapter: test-engine, model: mouth, voices: [amy]}
`

func newShop(t *testing.T) *shop {
	t.Helper()
	s := &shop{t: t, server: modeltest.NewServer(t), engine: &modeltest.Engine{}}
	cat := modeltest.Catalogue(
		s.server.Model("ears", config.Transcription, "ears"),
		s.server.Model("big-ears", config.Transcription, "big-ears"),
		s.server.Model("mouth", config.Synthesis, "mouth"),
	)
	cat.Presets["basic"] = &config.Preset{Description: "a small set", Models: []string{"ears", "mouth"}}
	registry := s.engine.Registry()
	registry[openaispeech.Name] = openaispeech.Adapter(&openaispeech.Options{})
	s.o = &cli.Options{Registry: registry, Catalogue: cat, Sys: t.TempDir()}
	s.config = write(t, fmt.Sprintf(wants, "hear"))
	return s
}

func (s *shop) run(args ...string) (string, error) {
	return run(s.t.Context(), s.o, append(args, "--config", s.config)...)
}

func (s *shop) must(args ...string) string {
	s.t.Helper()
	out, err := s.run(args...)
	require.NoError(s.t, err, out)
	return out
}

func (s *shop) configure(yaml string) {
	s.t.Helper()
	require.NoError(s.t, os.WriteFile(s.config, []byte(yaml), 0o600))
}

func TestInstallAPresetThenLookAfterIt(t *testing.T) {
	s := newShop(t)
	out := s.must("model", "list")
	assert.Regexp(t, `ears +transcription +1 kB +cpu, gpu +MIT +not installed +transcription\.hear`, out)
	assert.Regexp(t, `basic +ears, mouth +a small set`, out)

	out = s.must("model", "install", "basic", "ears")
	assert.Contains(t, out, "ears: installed\n")
	assert.Contains(t, out, "mouth: installed\n")
	assert.Contains(t, out, "downloading weights.bin, 1 kB, from 127.0.0.1:")
	assert.Contains(t, out, "licence MIT")
	assert.NotContains(t, out, "to use", "both are in the config")
	assert.Len(t, s.server.Asked(), 2)
	assert.Contains(t, s.must("model", "install", "ears"), "ears: already installed")
	assert.Regexp(t, `MIT +installed`, s.must("model", "list"))

	out = s.must("model", "install", "big-ears")
	assert.Contains(t, out, "to use big-ears, select transcription.better")
	configured := s.config
	s.config = filepath.Join(t.TempDir(), "none")
	out = s.must("model", "install", "big-ears")
	s.config = configured
	assert.Contains(t, out, "selected:\n  transcription: big-ears\ntranscription:\n  big-ears:\n    adapter: test-engine\n    model: big-ears\n    device: cpu\n")
	assert.Contains(t, s.must("model", "verify"), "big-ears: intact")

	// A new release of slop-voice has other files for it.
	s.o.Catalogue.Models["ears"] = s.server.Model("ears", config.Transcription, "new ears")
	assert.Contains(t, s.must("model", "list"), "update available")
	out = s.must("model", "update")
	assert.Contains(t, out, "ears: updated, from the next")
	assert.Contains(t, out, "mouth: up to date")
	assert.Contains(t, s.must("model", "verify", "ears"), "ears: intact")

	out, err := s.run("model", "remove", "basic", "big-ears")
	require.EqualError(t, err, "2 of 3 failed")
	assert.Contains(t, out, "ears: used by transcription.hear")
	assert.Contains(t, out, "mouth: used by synthesis.say")
	assert.Contains(t, out, "big-ears: removed")

	s.must("model", "install", "big-ears")
	s.configure(`
selected: {transcription: hear}
offered: {transcription: [better]}
transcription: {hear: {adapter: test-engine, model: ears}, better: {adapter: test-engine, model: big-ears}}`)
	out, err = s.run("model", "remove", "big-ears")
	require.Error(t, err)
	assert.Contains(t, out, "big-ears: used by transcription.better")
}

func TestModelTroubles(t *testing.T) {
	s := newShop(t)
	for _, tc := range []struct{ args, want string }{
		{"install nope", "no such model"},
		{"install theirs", "belongs to the server at 127.0.0.1:1"},
		{"verify ears", "not installed"},
		{"verify nope", "no such model"},
		{"update ears", "not installed. To install it: slop-voice model install ears"},
		{"update theirs", "belongs to the server"},
		{"remove big-ears", "not installed"},
		{"remove theirs", "belongs to the server"},
	} {
		out, err := s.run(append([]string{"model"}, strings.Fields(tc.args)...)...)
		require.EqualError(t, err, "1 of 1 failed", tc.args)
		assert.Contains(t, out, tc.want, tc.args)
	}
	s.must("model", "install", "ears")
	modeltest.Damage(t, filepath.Join(os.Getenv("XDG_DATA_HOME"), "slop-voice", "models"), s.o.Catalogue.Models["ears"])
	out, err := s.run("model", "verify")
	require.Error(t, err)
	assert.Contains(t, out, "ears: damaged: weights.bin doesn't match its checksum. To replace it: slop-voice model install ears")
	assert.Contains(t, s.must("model", "install", "ears"), "ears: installed")
	s.must("model", "verify")

	delete(s.o.Catalogue.Models, "ears")
	delete(s.o.Catalogue.Presets, "basic")
	s.configure("")
	assert.Contains(t, s.must("model", "list"), "no longer in the catalogue")
	assert.Contains(t, s.must("model", "update"), "ears: no longer in the catalogue")
	assert.Contains(t, s.must("model", "verify"), "ears: intact")
	assert.Contains(t, s.must("model", "remove", "ears"), "ears: removed")

	s.configure("nope: 1")
	for _, args := range []string{"list", "install ears", "verify", "update", "remove ears"} {
		_, err := s.run(append([]string{"model"}, strings.Fields(args)...)...)
		require.ErrorContains(t, err, "nope", args)
	}
	require.NoError(t, os.Remove(s.config))
	assert.Contains(t, s.must("model", "install", "mouth"), "voices: [amy, bob]", "before there is a config")
}

func TestAnOlderVersionThatStays(t *testing.T) {
	s := newShop(t)
	s.must("model", "install", "ears")
	at := filepath.Join(os.Getenv("XDG_DATA_HOME"), "slop-voice", "models", "ears")
	was := s.o.Catalogue.Models["ears"].Version()
	require.NoError(t, os.Chmod(filepath.Join(at, was), 0o500))                   // #nosec G302 -- its files can't be deleted
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(at, ".tmp-old-"+was), 0o700) }) // #nosec G302 -- a directory
	s.o.Catalogue.Models["ears"] = s.server.Model("ears", config.Transcription, "new ears")
	out, err := s.run("model", "update")
	require.EqualError(t, err, "1 of 1 failed")
	assert.Contains(t, out, "ears: updated, from the next `slop-voice config reload` or restart, but its older version is still there: ")
	assert.Contains(t, s.must("model", "list"), " installed")
}

func TestStoppingAnInstall(t *testing.T) {
	s := newShop(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	out, err := run(ctx, s.o, "model", "install", "basic", "--config", s.config)
	require.ErrorIs(t, err, context.Canceled)
	assert.NotContains(t, out, "mouth: ", "it doesn't go on to the next")
}

func TestModelsAsJSON(t *testing.T) {
	s := newShop(t)
	var results []map[string]any
	// Progress is on stderr, which run mixes in.
	out := s.must("model", "install", "ears", "--json")
	require.NoError(t, json.Unmarshal([]byte(out[strings.Index(out, "["):]), &results))
	assert.Equal(t, []map[string]any{{"model": "ears", "result": "installed"}}, results)
	var list struct {
		Models  []map[string]any
		Presets map[string]any
	}
	require.NoError(t, json.Unmarshal([]byte(s.must("model", "list", "--json")), &list))
	assert.Equal(t, "installed", list.Models[1]["state"])
	assert.Contains(t, list.Presets, "basic")
	out, err := s.run("model", "verify", "mouth", "--json")
	require.Error(t, err)
	assert.Contains(t, out, `"error": "not installed"`)
	assert.JSONEq(t, "[]", s.must("model", "devices", "--json"))
}

func TestDevices(t *testing.T) {
	s := newShop(t)
	assert.Contains(t, s.must("model", "devices"), "no graphics card")
	add := func(name, address, memory string) {
		at := filepath.Join(s.o.Sys, "devices", address)
		require.NoError(t, os.MkdirAll(filepath.Join(at, "drm", "renderD1"), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(at, "vendor"), []byte("0x1002"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(at, "device"), []byte("0x7550"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(at, "mem_info_vram_total"), []byte(memory), 0o600))
		require.NoError(t, os.MkdirAll(filepath.Join(s.o.Sys, "class", "drm", name), 0o700))
		require.NoError(t, os.Symlink(at, filepath.Join(s.o.Sys, "class", "drm", name, "device")))
	}
	add("card0", "0000:03:00.0", "17179869184")
	assert.Equal(t, "gpu:0  AMD 1002:7550, 16.0 GiB, at 0000:03:00.0, which plain gpu means\n", s.must("model", "devices"))
	add("card1", "0000:12:00.0", "")
	out := s.must("model", "devices")
	assert.Contains(t, out, "gpu:1  AMD 1002:7550, memory unknown, at 0000:12:00.0\n")
	assert.Contains(t, out, "plain gpu is refused here")
}

func TestThisBuildsOwnCatalogue(t *testing.T) {
	isolate(t)
	out, err := run(t.Context(), &cli.Options{}, "model", "list", "--config", filepath.Join(t.TempDir(), "none"))
	require.NoError(t, err)
	assert.NotEmpty(t, out)
}

// The whole of it through the commands: install, reload, fail to reload.
func TestReloadingARunningService(t *testing.T) {
	s := newShop(t)
	s.must("model", "install", "basic")
	r := serve(t, s.o, fmt.Sprintf(wants, "hear"))
	s.config, s.o.Listen = r.config, r.address
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		out, err := s.run("health")
		assert.NoError(c, err)
		assert.Contains(c, out, "transcription: ready")
	}, waitFor, tick)

	s.configure(fmt.Sprintf(wants, "better"))
	out, err := s.run("config", "reload")
	require.ErrorContains(t, err, "not reloaded, so the service goes on as it was")
	require.ErrorContains(t, err, "model_not_installed")
	require.ErrorContains(t, err, "slop-voice model install big-ears")
	assert.NotContains(t, out, "now ")

	s.must("model", "install", "big-ears")
	assert.Zero(t, s.engine.Loads("big-ears"), "installing doesn't use it")
	out = s.must("config", "reload")
	assert.Contains(t, out, "transcription: now better, model big-ears, on this machine's cpu")
	assert.Contains(t, out, "synthesis: unchanged, say, model mouth")
	assert.Contains(t, out, "turn_detection: off")
	assert.Zero(t, s.engine.Open("ears"))
	assert.Equal(t, 1, s.engine.Loads("mouth"))

	s.configure("selected: {synthesis: say}\nsynthesis: {say: {adapter: test-engine, model: mouth, voices: [amy]}}")
	_, err = s.run("model", "remove", "big-ears")
	require.Error(t, err, "the config no longer has it, but the service does")
	s.configure(strings.Replace(fmt.Sprintf(wants, "better"), "model: big-ears", "model: big-ears, device: gpu", 1))
	_, err = s.run("config", "reload")
	require.ErrorContains(t, err, "slop-voice model devices")

	s.configure("local_only: false\nselected: {transcription: away}\ntranscription: {away: {adapter: openai-compatible, model: m, endpoint: 'http://127.0.0.1:1'}}")
	_, err = s.run("config", "reload")
	require.ErrorContains(t, err, "transcription provider away: unreachable\nput the configuration right")

	s.configure("log_level: debug\nnope: 1")
	_, err = s.run("config", "reload")
	require.ErrorContains(t, err, "nope")
	out, err = s.run("config", "reload", "--json")
	require.Error(t, err)
	assert.Contains(t, out, `"error": "config: `)

	other := s.config
	s.config = filepath.Join(t.TempDir(), "other.yaml")
	_, err = s.run("config", "reload")
	require.ErrorContains(t, err, "the running service uses "+other)

	r.stop()
	require.NoError(t, <-r.done)
	assert.Zero(t, s.engine.Open("big-ears"))
	_, err = run(t.Context(), s.o, "config", "reload")
	require.ErrorIs(t, err, control.ErrNotRunning)
}

func TestAReloadSaysWhatLeavesTheMachineAndWhatIsDown(t *testing.T) {
	s := newShop(t)
	s.must("model", "install", "ears")
	s.engine.OnReady = func(p *config.Profile) error { return provider.NewError(p, provider.ReasonTimeout) }
	const one = "selected: {transcription: hear}\ntranscription: {hear: {adapter: test-engine, model: ears}}\n"
	r := serve(t, s.o, one)
	s.config, s.o.Listen = r.config, r.address
	var out string
	require.EventuallyWithT(t, func(c *assert.CollectT) { // it may still be loading
		var err error
		out, err = s.run("config", "reload")
		assert.NoError(c, err)
	}, waitFor, tick)
	assert.Contains(t, out, "transcription: unchanged, hear, model ears, on this machine's cpu (not ready: timeout)")

	stub := speechtest.New(t)
	s.configure("local_only: false\n" + strings.Replace(one, "hear}", "hear, synthesis: away}", 1) +
		"synthesis: {away: {adapter: openai-compatible, model: stub-model, endpoint: '" + stub.URL + "', sends_off_host: true, voices: [amy]}}")
	assert.Contains(t, s.must("config", "reload"), "synthesis: now away, model stub-model. SENDS DATA OFF THIS MACHINE, to or through 127.0.0.1:")
	r.stop()
	require.NoError(t, <-r.done)
}

func TestTheSocketMustBeFree(t *testing.T) {
	r := serve(t, &cli.Options{}, "")
	_, err := run(t.Context(), &cli.Options{Listen: "127.0.0.1:0"}, "serve", "--config", r.config)
	require.ErrorContains(t, err, "already running")
}

func TestModelsThatCantBeRead(t *testing.T) {
	s := newShop(t)
	data := filepath.Join(os.Getenv("XDG_DATA_HOME"), "slop-voice")
	require.NoError(t, os.MkdirAll(data, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(data, "models"), nil, 0o600))
	for _, args := range []string{"list", "install ears", "verify", "verify ears", "update", "update ears", "remove big-ears"} {
		_, err := s.run(append([]string{"model"}, strings.Fields(args)...)...)
		require.Error(t, err, args)
	}
	require.NoError(t, os.MkdirAll(filepath.Join(s.o.Sys, "class"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(s.o.Sys, "class", "drm"), nil, 0o600))
	_, err := s.run("model", "devices")
	require.Error(t, err)
}

func TestARelativeConfigWithoutACurrentDirectory(t *testing.T) {
	isolate(t)
	gone := t.TempDir()
	t.Chdir(gone)
	require.NoError(t, os.WriteFile("c.yaml", nil, 0o600))
	require.NoError(t, os.Remove("c.yaml"))
	require.NoError(t, os.Remove(gone))
	_, err := run(t.Context(), &cli.Options{}, "config", "reload", "--config", "c.yaml")
	require.ErrorIs(t, err, os.ErrNotExist)
}
