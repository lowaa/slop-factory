package config_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
)

const voices = `
synthesis:
  here: {adapter: remote, model: m, voices: [v], endpoint: "http://127.0.0.1:1"}
  spare: {adapter: remote, model: m, voices: [v], endpoint: "http://127.0.0.1:1"}
  relay: {adapter: remote, model: m, voices: [v], endpoint: "http://127.0.0.1:4000", sends_off_host: true}
  cloud: {adapter: remote, model: m, voices: [v], endpoint: "https://api.example/v1", sends_off_host: true}
  undeclared: {adapter: remote, model: m, voices: [v], endpoint: "https://api.example/v1"}
`

func names(all []*config.Profile) (names []string) {
	for _, p := range all {
		names = append(names, p.Name)
	}
	return names
}

func TestWhatIsOffered(t *testing.T) {
	t.Parallel()
	c, err := parse("selected: {synthesis: here}\noffered: {synthesis: [spare, here]}" + voices)
	require.NoError(t, err)
	assert.Equal(t, []string{"here", "spare"}, names(c.InUse(config.Synthesis)), "the selected one first, and once")
	assert.Empty(t, c.InUse(config.Transcription))
	assert.Empty(t, c.OfferedNames(config.Summary))

	for name, tc := range map[string]struct{ yaml, want string }{
		"unknown":           {"selected: {synthesis: here}\noffered: {synthesis: [nobody]}", "offered.synthesis: there is no such profile"},
		"twice":             {"selected: {synthesis: here}\noffered: {synthesis: [spare, spare]}", "spare is listed twice"},
		"none selected":     {"offered: {synthesis: [here]}", "offered.synthesis: select one too"},
		"cloud, local only": {"selected: {synthesis: here}\noffered: {synthesis: [cloud]}", "offered.synthesis: cloud sends data to api.example"},
		"cloud, undeclared": {"local_only: false\nselected: {synthesis: here}\noffered: {synthesis: [undeclared]}", "sends_off_host: true"},
		"another kind":      {"offered: {summary: [here]}", "summary"},
	} {
		_, err := parse(tc.yaml + voices)
		require.ErrorContains(t, err, tc.want, name)
	}
}

func TestConsentIsToOneDestination(t *testing.T) {
	t.Parallel()
	c, err := parse(voices)
	require.NoError(t, err)
	here, relay, cloud := c.Synthesis["here"], c.Synthesis["relay"], c.Synthesis["cloud"]
	assert.Empty(t, here.Consent())
	assert.True(t, here.Agreed(nil))
	assert.Equal(t, "synthesis>api.example", cloud.Consent())
	assert.Equal(t, "synthesis>127.0.0.1:4000", relay.Consent())
	assert.False(t, cloud.Agreed(nil))
	assert.False(t, cloud.Agreed([]string{"", relay.Consent(), "transcription>api.example"}))
	assert.True(t, cloud.Agreed([]string{relay.Consent(), cloud.Consent()}))
}

func TestSpokenDefaults(t *testing.T) {
	t.Parallel()
	c, err := parse("defaults: {preset: coach, verbosity: brief, tone: formal, code: described, progress: some, sensitivity: low, rate: 1.25, quiet_hours: '22:00-07:00'}")
	require.NoError(t, err)
	assert.Equal(t, config.Defaults{
		Preset: "coach", Verbosity: "brief", Tone: "formal", Code: "described", Progress: "some", Sensitivity: "low", Rate: 1.25, QuietHours: "22:00-07:00",
	}, c.Defaults)
	for _, bad := range []string{
		"preset: x", "verbosity: x", "tone: x", "code: x", "progress: x", "sensitivity: x", "rate: 3", "rate: .nan",
		"quiet_hours: '24:00-07:00'", "quiet_hours: '7:00-8:00'", "quiet_hours: '07:00-07:00'", "quiet_hours: late",
	} {
		_, err := parse("defaults: {" + bad + "}")
		assert.ErrorContains(t, err, "defaults.", bad)
	}
}
