package config_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
)

var (
	sumA = strings.Repeat("a", 64)
	sumB = strings.Repeat("b", 64)
)

func managed() *config.Source {
	return &config.Source{
		Path: "/etc/voice/c.yaml",
		Adapters: map[string]*config.AdapterInfo{
			"engine": {Kinds: config.Kinds(), Local: true, Managed: true},
			"other":  {Kinds: config.Kinds(), Local: true, Managed: true},
		},
		Catalogue: &config.Catalogue{Models: map[string]*config.Model{
			"built-in": {Name: "built-in", Kind: config.Transcription, Adapter: "engine", Devices: []string{"cpu"}},
		}},
	}
}

const file = "{name: w, url: 'https://models.example/w', size: 3, sha256: "

func TestTheConfigAddsToTheCatalogue(t *testing.T) {
	t.Parallel()
	c, err := config.Parse([]byte(`
transcription: {a: {adapter: engine, model: built-in}, b: {adapter: engine, model: mine, device: gpu}}
synthesis: {s: {adapter: engine, model: speaks, voices: [amy]}}
models:
  mine: {kind: transcription, adapter: engine, in_short: "faster, less accurate", files: [`+file+sumA+`}]}
  speaks: {kind: synthesis, adapter: engine, voices: [amy, bob], files: [`+file+sumA+`}]}
`), managed())
	require.NoError(t, err)
	assert.Len(t, c.Catalogue().Models, 3)
	mine := c.Catalogue().Models["mine"]
	assert.Equal(t, "mine", mine.Name)
	assert.Equal(t, []string{"cpu", "gpu"}, mine.Devices, "either, unless it says")
	assert.Equal(t, int64(3), mine.Size())
	assert.Equal(t, "faster, less accurate", c.InShort(c.Transcription["b"]))
	assert.Empty(t, c.InShort(c.Transcription["a"]))
	assert.Empty(t, c.InShort(&config.Profile{Adapter: "far", Model: "mine"}), "another's of that name")

	src := managed()
	c, err = config.Parse([]byte("models: {built-in: {kind: synthesis, adapter: other, voices: [v], files: ["+file+sumA+"}]}}"), src)
	require.NoError(t, err)
	assert.Equal(t, "other", c.Catalogue().Models["built-in"].Adapter, "the user's own wins")
	assert.Equal(t, "engine", src.Catalogue.Models["built-in"].Adapter, "for that config alone")
}

func TestAProfileSuitsItsModel(t *testing.T) {
	t.Parallel()
	const speaks = "\nmodels: {speaks: {kind: synthesis, adapter: engine, voices: [amy], files: [" + file + "%}]}}"
	for name, tc := range map[string]struct{ yaml, want string }{
		"unknown":       {"transcription: {p: {adapter: engine, model: nope}}", "there is no model nope"},
		"other kind":    {"turn_detection: {p: {adapter: engine, model: built-in}}", "built-in is for transcription with the adapter engine"},
		"other adapter": {"transcription: {p: {adapter: other, model: built-in}}", "built-in is for transcription with the adapter engine"},
		"device":        {"transcription: {p: {adapter: engine, model: built-in, device: 'gpu:1'}}", "p.device: built-in runs only on: cpu"},
		"voice":         {"synthesis: {p: {adapter: engine, model: speaks, voices: [amy, eve]}}" + speaks, "speaks has no voice eve"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := config.Parse([]byte(strings.ReplaceAll(tc.yaml, "%", sumA)), managed())
			assert.ErrorContains(t, err, tc.want)
		})
	}
}

func TestModelProblems(t *testing.T) {
	t.Parallel()
	good := "kind: transcription, adapter: engine, files: "
	for name, tc := range map[string]struct{ model, want string }{
		"empty":            {"", "the model is empty"},
		"kind":             {"{kind: singing, adapter: engine, files: [" + file + sumA + "}]}", "m.kind: expected one of"},
		"adapter":          {"{kind: transcription, files: [" + file + sumA + "}]}", "m.adapter: required"},
		"device":           {"{devices: [tpu], " + good + "[" + file + sumA + "}]}", "expected cpu, gpu or both"},
		"no voices":        {"{kind: synthesis, adapter: engine, files: [" + file + sumA + "}]}", "a synthesis model lists its voices"},
		"voices elsewhere": {"{voices: [a], " + good + "[" + file + sumA + "}]}", "no other has any"},
		"long in short":    {"{in_short: " + strings.Repeat("a", 41) + ", " + good + "[" + file + sumA + "}]}", "m.in_short: at most 40 characters"},
		"lines in short":   {`{in_short: "a\nb", ` + good + "[" + file + sumA + "}]}", "m.in_short: at most 40 characters, on one line"},
		"no files":         {"{" + good + "[]}", "list at least one"},
		"empty file":       {"{" + good + "[null]}", "files[0]: empty"},
		"leaves its place": {"{" + good + "[{name: ../w, url: 'https://a.example/w', size: 1, sha256: " + sumA + "}]}", "files[0].name: expected a plain"},
		"hidden":           {"{" + good + "[{name: .lock, url: 'https://a.example/w', size: 1, sha256: " + sumA + "}]}", "files[0].name"},
		"our own":          {"{" + good + "[{name: manifest.json, url: 'https://a.example/w', size: 1, sha256: " + sumA + "}]}", "files[0].name"},
		"twice":            {"{" + good + "[" + file + sumA + "}, " + file + sumB + "}]}", "files[1].name"},
		"no size":          {"{" + good + "[{name: w, url: 'https://a.example/w', sha256: " + sumA + "}]}", "size: required"},
		"no checksum":      {"{" + good + "[{name: w, url: 'https://a.example/w', size: 1}]}", "sha256: required"},
		"plain http":       {"{" + good + "[{name: w, url: 'http://a.example/w', size: 1, sha256: " + sumA + "}]}", "needs https"},
		"password":         {"{" + good + "[{name: w, url: 'https://me:SECRET@a.example/w', size: 1, sha256: " + sumA + "}]}", "without a user name"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := config.Parse([]byte("models:\n  m: "+tc.model+"\n"), managed())
			require.ErrorContains(t, err, tc.want)
			assert.NotContains(t, err.Error(), "SECRET")
		})
	}
	_, err := config.Parse([]byte("models: {'A/b': {}}"), managed())
	assert.ErrorContains(t, err, "a model's name is lowercase")
}

func TestAVersionIsTheFiles(t *testing.T) {
	t.Parallel()
	one := &config.File{Name: "one", URL: "https://a.example", SHA256: sumA, Size: 1}
	two := &config.File{Name: "two", SHA256: sumB, Size: 2}
	v := (&config.Model{Files: []*config.File{one, two}}).Version()
	moved := *one
	moved.URL = "https://b.example"
	assert.Equal(t, v, (&config.Model{Files: []*config.File{two, &moved}}).Version())
	changed := *one
	changed.SHA256 = sumB
	assert.NotEqual(t, v, (&config.Model{Files: []*config.File{&changed, two}}).Version())
	renamed := *one
	renamed.Name = "three"
	assert.NotEqual(t, v, (&config.Model{Files: []*config.File{&renamed, two}}).Version())
}

func TestParseCatalogue(t *testing.T) {
	t.Parallel()
	m := "models: {m: {licence: MIT, kind: transcription, adapter: engine, files: [" + file + sumA + "}]}}\n"
	c, err := config.ParseCatalogue([]byte(m + "presets: {p: {description: d, models: [m]}}"))
	require.NoError(t, err)
	assert.Equal(t, []string{"m"}, c.Presets["p"].Models)
	for yaml, want := range map[string]string{
		"nope: 1": "nope",
		strings.Replace(m, "licence: MIT, ", "", 1): "m.licence: required",
		m + "presets: {p: {models: [x]}}":           "there is no model x",
		m + "presets: {p: {}}":                      "at least one model",
		m + "presets: {m: {models: [m]}}":           "a model has that name too",
	} {
		_, err := config.ParseCatalogue([]byte(yaml))
		assert.ErrorContains(t, err, want)
	}
}

func TestWhereThingsAre(t *testing.T) {
	t.Parallel()
	set := func(string) (string, bool) { return "/x", true }
	unset := func(string) (string, bool) { return "", false }
	assert.Equal(t, "/x/slop-voice/models", config.ModelsDir(set, "/home/me"))
	assert.Equal(t, "/home/me/.local/share/slop-voice/models", config.ModelsDir(unset, "/home/me"))
	assert.Equal(t, "/x/slop-voice/control.sock", config.SocketPath(set, "/home/me"))
	assert.Equal(t, "/home/me/.local/state/slop-voice/control.sock", config.SocketPath(unset, "/home/me"))
	relative := func(string) (string, bool) { return "rel", true }
	assert.Equal(t, "/home/me/.local/share/slop-voice/models", config.ModelsDir(relative, "/home/me"))
	assert.Equal(t, "/home/me/.local/state/slop-voice/control.sock", config.SocketPath(relative, "/home/me"))
	empty := func(string) (string, bool) { return "", true }
	assert.Equal(t, "/home/me/.local/state/slop-voice/control.sock", config.SocketPath(empty, "/home/me"))
}

func TestDeviceNumber(t *testing.T) {
	t.Parallel()
	n, ok := config.Device("gpu:12").Number()
	assert.True(t, ok)
	assert.Equal(t, 12, n)
	_, ok = config.Device("gpu").Number()
	assert.False(t, ok)
}
