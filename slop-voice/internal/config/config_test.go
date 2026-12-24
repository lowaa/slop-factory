package config_test

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
)

var adapters = map[string]*config.AdapterInfo{
	"remote": {Kinds: []config.Kind{config.Transcription, config.Synthesis}},
	"reader": {Kinds: []config.Kind{config.Transcription, config.Synthesis}, Pronounces: true},
	"engine": {Kinds: []config.Kind{config.Transcription, config.SpeechDetection, config.TurnDetection}, Local: true},
}

func parse(yaml string) (*config.Config, error) {
	return config.Parse([]byte(yaml), &config.Source{Path: "/etc/voice/c.yaml", Home: "/home/me", Adapters: adapters})
}

func TestDefaults(t *testing.T) {
	t.Parallel()
	c, err := parse(`
selected: {transcription: here, speech_detection: vad}
transcription:
  here: {adapter: engine, model: m}
  card: {adapter: engine, model: m, device: "gpu:1", timeout: 2m}
speech_detection:
  vad: {adapter: engine, model: v, device: gpu}
turn_detection:
  eager: {adapter: engine, model: t}
  patient: {adapter: engine, model: t, threshold: 0.8, max_pause: 5s, timeout: 1s}
synthesis:
  say: {adapter: remote, model: s, endpoint: "http://localhost:1/v1", voices: [amy, bob], credential_file: ~/key}
  own: {adapter: reader, model: s, endpoint: "http://localhost:1/v1", voices: [amy], pronunciations: {kubectl: cube control, GIF: /dʒˈɪf/}}
  rel: {adapter: remote, model: s, endpoint: "http://[::1]:1/v1", voices: [amy], credential_file: key}
`)
	require.NoError(t, err)
	assert.True(t, *c.LocalOnly)
	assert.Equal(t, slog.LevelInfo, c.Level())
	here := c.SelectedProfile(config.Transcription)
	assert.Equal(t, "here", here.Name)
	assert.Equal(t, config.CPU, here.Device)
	assert.False(t, here.Device.GPU())
	assert.Equal(t, 30*time.Second, here.Timeout)
	assert.Empty(t, here.Voice())
	assert.Equal(t, &config.Destination{}, here.Destination())
	assert.True(t, c.Transcription["card"].Device.GPU())
	assert.Equal(t, 2*time.Minute, c.Transcription["card"].Timeout)
	assert.Equal(t, "vad", c.SelectedProfile(config.SpeechDetection).Name)
	vad, eager, patient := c.SelectedProfile(config.SpeechDetection), c.TurnDetection["eager"], c.TurnDetection["patient"]
	assert.InDelta(t, 0.5, vad.Threshold, 0)
	assert.Equal(t, 100*time.Millisecond, vad.MinSpeech)
	assert.Equal(t, 200*time.Millisecond, vad.Pause)
	assert.Zero(t, vad.MaxPause)
	assert.Equal(t, 2*time.Second, vad.Timeout)
	assert.InDelta(t, 0.5, eager.Threshold, 0)
	assert.Equal(t, 3*time.Second, eager.MaxPause)
	assert.Zero(t, eager.Pause)
	assert.InDelta(t, 0.8, patient.Threshold, 0)
	assert.Equal(t, 5*time.Second, patient.MaxPause)
	assert.Equal(t, time.Second, patient.Timeout)
	assert.Zero(t, here.Threshold)
	assert.Nil(t, c.SelectedProfile(config.Synthesis))
	assert.Nil(t, c.SelectedProfile(config.TurnDetection))
	say := c.Synthesis["say"]
	assert.Equal(t, "amy", say.Voice())
	assert.Equal(t, "/home/me/key", say.CredentialFile)
	assert.Equal(t, map[string]string{"kubectl": "cube control", "GIF": "/dʒˈɪf/"}, c.Synthesis["own"].Pronunciations)
	assert.Equal(t, "/etc/voice/key", c.Synthesis["rel"].CredentialFile)
	assert.Equal(t, "http://localhost:1/v1/audio/speech", say.Endpoint.URL("audio", "speech"))
	assert.Equal(t, &config.Destination{Host: "localhost:1"}, say.Destination())
	assert.Nil(t, c.Profiles("other"))
	assert.Empty(t, c.SelectedName("other"))
}

func TestAnEmptyConfigIsValid(t *testing.T) {
	t.Parallel()
	c, err := parse("")
	require.NoError(t, err)
	assert.True(t, *c.LocalOnly)
}

func synthesis(profile string) string {
	return "selected: {synthesis: p}\nsynthesis:\n  p: {adapter: remote, model: m, voices: [v], " + profile + "}\n"
}

// Nothing selected may send data off the host without both settings.
func TestOffHostNeedsBothSettings(t *testing.T) {
	t.Parallel()
	const both = "local_only: false\n"
	for name, tc := range map[string]struct {
		yaml string
		want []string // nil for accepted
	}{
		"this machine":                 {yaml: synthesis(`endpoint: "http://127.0.0.1:1"`)},
		"this machine, mapped address": {yaml: synthesis(`endpoint: "http://[::ffff:127.0.0.1]:1"`)},
		"cloud, neither":               {yaml: synthesis(`endpoint: "https://api.example/v1"`), want: []string{"local_only: false", "sends_off_host: true"}},
		"cloud, profile only":          {yaml: synthesis(`endpoint: "https://api.example/v1", sends_off_host: true`), want: []string{"local_only: false"}},
		"cloud, global only":           {yaml: both + synthesis(`endpoint: "https://api.example/v1"`), want: []string{"sends_off_host: true"}},
		"cloud, both":                  {yaml: both + synthesis(`endpoint: "https://api.example/v1", sends_off_host: true`)},
		"home network":                 {yaml: synthesis(`endpoint: "http://192.168.1.5:1"`), want: []string{"local_only: false", "sends_off_host: true"}},
		"home network, both":           {yaml: both + synthesis(`endpoint: "http://192.168.1.5:1", sends_off_host: true`)},
		"tailscale, both":              {yaml: both + synthesis(`endpoint: "http://100.100.1.1:1", sends_off_host: true`)},
		"localhost look-alike":         {yaml: synthesis(`endpoint: "https://localhost.example"`), want: []string{"local_only: false"}},
		"local forwarder, declared":    {yaml: synthesis(`endpoint: "http://127.0.0.1:1", sends_off_host: true`), want: []string{"local_only: false"}},
		"cloud, not selected":          {yaml: strings.Replace(synthesis(`endpoint: "https://api.example/v1"`), "{synthesis: p}", "{}", 1)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, err := parse(tc.yaml)
			if tc.want == nil {
				require.NoError(t, err)
				assert.NotNil(t, c)
				return
			}
			require.Error(t, err)
			for _, want := range tc.want {
				assert.ErrorContains(t, err, want)
			}
		})
	}
}

func TestProblems(t *testing.T) {
	t.Parallel()
	transcription := func(profile string) string { return "transcription:\n  p: " + profile + "\n" }
	hearing := func(setting string) string {
		return "speech_detection: {p: {adapter: engine, model: m, " + setting + "}}"
	}
	turns := func(setting string) string {
		return "turn_detection: {p: {adapter: engine, model: m, " + setting + "}}"
	}
	terms := func(n int) string { return "vocabulary: [" + strings.Repeat("a, ", n) + "]" }
	for name, tc := range map[string]struct{ yaml, want string }{
		"unknown key":           {"local_onyl: true", "local_onyl"},
		"two documents":         {"{}\n---\n{}", "single YAML document"},
		"level":                 {"log_level: loud", "log_level"},
		"name":                  {"transcription: {\"A b\": {}}", "a profile's name"},
		"empty profile":         {transcription(""), "the profile is empty"},
		"no model":              {transcription("{adapter: engine}"), "model: required"},
		"no such adapter":       {transcription("{adapter: x, model: m}"), "expected one of: engine, reader, remote"},
		"adapter of other kind": {"turn_detection: {p: {adapter: remote, model: m}}", "remote doesn't do turn_detection"},
		"negative timeout":      {transcription("{adapter: engine, model: m, timeout: -1s}"), "timeout: must be positive"},
		"bad timeout":           {transcription("{adapter: engine, model: m, timeout: soon}"), "time.Duration"},
		"bad device":            {transcription("{adapter: engine, model: m, device: gpu:x}"), "device: expected"},
		"device on endpoint":    {transcription("{adapter: remote, model: m, endpoint: 'http://127.0.0.1', device: gpu}"), "device: only for"},
		"endpoint on engine":    {transcription("{adapter: engine, model: m, endpoint: 'http://127.0.0.1'}"), "takes no endpoint"},
		"key file on engine":    {transcription("{adapter: engine, model: m, credential_file: k}"), "takes no endpoint, credential_file"},
		"voices elsewhere":      {transcription("{adapter: engine, model: m, voices: [a]}"), "voices: only for synthesis"},
		"no voices":             {"synthesis: {p: {adapter: remote, model: m, endpoint: 'http://127.0.0.1'}}", "list at least one"},
		"blank voice":           {"synthesis: {p: {adapter: remote, model: m, endpoint: 'http://127.0.0.1', voices: [a, '']}}", "a voice is blank"},
		"words elsewhere":       {transcription("{adapter: reader, model: m, endpoint: 'http://127.0.0.1', pronunciations: {a: b}}"), "pronunciations: only for synthesis"},
		"words unused":          {"synthesis: {p: {adapter: remote, model: m, endpoint: 'http://127.0.0.1', voices: [a], pronunciations: {a: b}}}", "remote can't be told how"},
		"bad words":             {"synthesis: {p: {adapter: reader, model: m, endpoint: 'http://127.0.0.1', voices: [a], pronunciations: {a: b, b: '3'}}}", "the order of the words: entry 2: expected English words"},
		"no endpoint":           {transcription("{adapter: remote, model: m}"), "endpoint: required"},
		"endpoint not a string": {transcription("{adapter: remote, model: m, endpoint: [a]}"), "expected a URL"},
		"other scheme":          {transcription("{adapter: remote, model: m, endpoint: 'ftp://127.0.0.1'}"), "expected http://"},
		"plain http by name":    {transcription("{adapter: remote, model: m, endpoint: 'http://api.example'}"), "needs https"},
		"plain http, public ip": {transcription("{adapter: remote, model: m, endpoint: 'http://8.8.8.8'}"), "needs https"},
		"threshold elsewhere":   {transcription("{adapter: engine, model: m, threshold: 0.5}"), "threshold: only for speech_detection and turn_detection"},
		"threshold too high":    {hearing("threshold: 1"), "between 0 and 1"},
		"threshold negative":    {turns("threshold: -0.1"), "between 0 and 1"},
		"threshold not one":     {turns("threshold: .nan"), "between 0 and 1"},
		"pause of a turn":       {turns("pause: 1s"), "pause: only for speech_detection"},
		"min_speech of a turn":  {turns("min_speech: 1s"), "min_speech: only for speech_detection"},
		"max_pause of speech":   {hearing("max_pause: 1s"), "max_pause: only for turn_detection"},
		"negative pause":        {hearing("pause: -1s"), "pause: expected a time up to a minute"},
		"endless pause":         {turns("max_pause: 61s"), "max_pause: expected a time up to a minute"},
		"blank term":            {"vocabulary: [a, ' ']", "vocabulary[1]"},
		"term of two lines":     {`vocabulary: ["a\nb"]`, "vocabulary[0]"},
		"long term":             {"vocabulary: [" + strings.Repeat("a", 61) + "]", "vocabulary[0]"},
		"too many terms":        {terms(101), "at most 100"},
		"unknown selection":     {"selected: {synthesis: nobody}", "selected.synthesis: there is no such profile"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := parse(tc.yaml)
			assert.ErrorContains(t, err, tc.want)
		})
	}
}

func TestVocabulary(t *testing.T) {
	t.Parallel()
	c, err := parse("vocabulary: [Slop Voice, Wagga Wagga]")
	require.NoError(t, err)
	assert.Equal(t, []string{"Slop Voice", "Wagga Wagga"}, c.Vocabulary)
	_, err = parse("vocabulary: [" + strings.Repeat(strings.Repeat("a", 60)+", ", 100) + "]")
	require.NoError(t, err)
}

func TestEveryProblemIsReportedAtOnce(t *testing.T) {
	t.Parallel()
	_, err := parse("log_level: loud\nselected: {synthesis: a, turn_detection: b}\n")
	for _, want := range []string{"log_level", "selected.synthesis", "selected.turn_detection"} {
		assert.ErrorContains(t, err, want)
	}
}

func TestAKeyInAnEndpointIsntRepeated(t *testing.T) {
	t.Parallel()
	for _, url := range []string{"https://me:sk-SECRET@api.example", "https://api.example?key=sk-SECRET", "https://api.example#sk-SECRET", "sk-SECRET", "http://%zz-sk-SECRET"} {
		_, err := parse(synthesis("endpoint: '" + url + "'"))
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "SECRET")
	}
}

func TestLoad(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), config.FileName)
	src := &config.Source{Path: path, Adapters: adapters}
	_, err := config.Load(src)
	require.ErrorIs(t, err, os.ErrNotExist)
	require.NoError(t, os.WriteFile(path, []byte("log_level: debug"), 0o600))
	c, err := config.Load(src)
	require.NoError(t, err)
	assert.Equal(t, slog.LevelDebug, c.Level())
}

func TestDefaultPath(t *testing.T) {
	t.Parallel()
	for xdg, want := range map[string]string{
		"/x":  "/x/slop-voice/slop-voice-config.yaml",
		"":    "/home/me/.config/slop-voice/slop-voice-config.yaml",
		"rel": "/home/me/.config/slop-voice/slop-voice-config.yaml",
	} {
		assert.Equal(t, want, config.DefaultPath(func(name string) (string, bool) { return xdg, name == "XDG_CONFIG_HOME" && xdg != "" }, "/home/me"))
	}
	named := map[string]string{config.PathVariable: "/etc/voice.yaml", "XDG_CONFIG_HOME": "/x"}
	assert.Equal(t, "/etc/voice.yaml", config.DefaultPath(func(name string) (string, bool) { v, ok := named[name]; return v, ok }, "/home/me"))
}

func TestEnginesDir(t *testing.T) {
	t.Parallel()
	xdg := func(string) (string, bool) { return "/x", true }
	none := func(string) (string, bool) { return "", false }
	assert.Equal(t, "/x/slop-voice/engines", config.EnginesDir(xdg, "/home/me"))
	assert.Equal(t, "/home/me/.local/share/slop-voice/engines", config.EnginesDir(none, "/home/me"))
}
