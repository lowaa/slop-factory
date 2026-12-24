package config

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// Offered is the profiles that a conversation may choose, besides the
// selected one.
type Offered struct {
	Transcription []string `yaml:"transcription"`
	Synthesis     []string `yaml:"synthesis"`
}

// OfferedNames are kind's offered profiles, as the config lists them.
func (c *Config) OfferedNames(kind Kind) []string {
	switch kind {
	case Transcription:
		return c.Offered.Transcription
	case Synthesis:
		return c.Offered.Synthesis
	case SpeechDetection, TurnDetection, Summary:
	}
	return nil
}

// InUse is kind's profiles that a conversation can use: the selected one
// first, then the others on offer. Only these are loaded.
func (c *Config) InUse(kind Kind) []*Profile {
	var all []*Profile
	for _, name := range append([]string{c.SelectedName(kind)}, c.OfferedNames(kind)...) {
		if p := c.Profiles(kind)[name]; p != nil && !slices.Contains(all, p) {
			all = append(all, p)
		}
	}
	return all
}

// Consent identifies what a user agrees to by letting the profile be used:
// this kind of data going to this host. It is blank if nothing leaves the
// machine. A profile that is pointed elsewhere has another one.
func (p *Profile) Consent() string {
	to := p.Destination()
	if !to.OffHost {
		return ""
	}
	return string(p.Kind) + ">" + to.Host
}

// Agreed reports whether consents, as Consent gives them, let the profile be
// used.
func (p *Profile) Agreed(consents []string) bool {
	c := p.Consent()
	return c == "" || slices.Contains(consents, c)
}

// Defaults are how a conversation is spoken until its user changes that. A
// blank one is the page's own default.
type Defaults struct {
	Preset      string  `yaml:"preset"`
	Verbosity   string  `yaml:"verbosity"`
	Tone        string  `yaml:"tone"`
	Code        string  `yaml:"code"`
	Progress    string  `yaml:"progress"`
	Sensitivity string  `yaml:"sensitivity"`
	Rate        float32 `yaml:"rate"`
	// QuietHours is "22:00-07:00", in the time of whoever listens.
	QuietHours string `yaml:"quiet_hours"`
}

// The slowest and fastest that speech can still be followed.
const (
	SlowestRate = 0.5
	FastestRate = 2
)

var quietHours = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d-([01]\d|2[0-3]):[0-5]\d$`)

// choices are the values of each default that has fixed ones.
func (d *Defaults) choices() map[string]struct {
	value  string
	values []string
} {
	type choice = struct {
		value  string
		values []string
	}
	return map[string]choice{
		"preset":      {d.Preset, []string{"concise", "coach", "pair_programmer", "status_only"}},
		"verbosity":   {d.Verbosity, []string{"brief", "normal", "detailed"}},
		"tone":        {d.Tone, []string{"neutral", "friendly", "formal"}},
		"code":        {d.Code, []string{"cue", "described"}},
		"progress":    {d.Progress, []string{"important", "some", "all"}},
		"sensitivity": {d.Sensitivity, []string{"off", "low", "normal", "high"}},
	}
}

func (v *validation) defaults() {
	d := &v.c.Defaults
	choices := d.choices()
	for _, name := range slices.Sorted(maps.Keys(choices)) {
		if c := choices[name]; c.value != "" && !slices.Contains(c.values, c.value) {
			v.add("defaults.%s: expected one of: %s", name, strings.Join(c.values, ", "))
		}
	}
	if d.Rate != 0 && !(d.Rate >= SlowestRate && d.Rate <= FastestRate) { // NaN too
		v.add("defaults.rate: expected a number from %v to %v", SlowestRate, FastestRate)
	}
	if from, to, _ := strings.Cut(d.QuietHours, "-"); d.QuietHours != "" && (!quietHours.MatchString(d.QuietHours) || from == to) {
		v.add("defaults.quiet_hours: expected two different times such as 22:00-07:00")
	}
}

// offers checks the names under offered. An offer needs a default beside it:
// a conversation that has chosen nothing uses that.
func (v *validation) offers(kind Kind) {
	names := v.c.OfferedNames(kind)
	if len(names) > 0 && v.c.SelectedName(kind) == "" {
		v.add("offered.%s: select one too, for conversations that haven't chosen", kind)
	}
	for i, name := range names {
		at := fmt.Sprintf("offered.%s", kind)
		if slices.Contains(names[:i], name) {
			v.add("%s: %s is listed twice", at, name)
			continue
		}
		if name != v.c.SelectedName(kind) {
			v.use(at, kind, name)
		}
	}
}
