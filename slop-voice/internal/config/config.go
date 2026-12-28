// Package config loads and validates slop-voice-config.yaml. Every other
// package receives the parsed, defaulted Config; none reads the file itself.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	servicekit "github.com/lowaa/go-service-kit"
	"go.yaml.in/yaml/v3"

	"github.com/lowaa/slop-factory/slop-voice/internal/pronounce"
)

const (
	app = "slop-voice"
	// FileName is the config's, in slop-voice's config directory.
	FileName = "slop-voice-config.yaml"
	// DefaultListen is this machine alone.
	DefaultListen = "127.0.0.1:7440"
	// DefaultMetricsListen isn't the voice API's address: a gateway in front
	// of that one passes on whatever is there.
	DefaultMetricsListen = "127.0.0.1:7442"

	defaultTimeout = 30 * time.Second
	summaryTimeout = 10 * time.Second
	// The two kinds of detection run while someone talks, so a slow answer
	// is worth no more than none.
	detectionTimeout = 2 * time.Second

	defaultThreshold = 0.5
	defaultMinSpeech = 100 * time.Millisecond
	defaultPause     = 200 * time.Millisecond
	defaultMaxPause  = 3 * time.Second

	maxVocabulary, maxTerm = 100, 60
)

// Config is slop-voice-config.yaml after defaults and validation.
type Config struct {
	// LocalOnly refuses every selected or offered profile that sends data off
	// this machine. Default true.
	LocalOnly *bool `yaml:"local_only"`
	// LogLevel is debug, info, warn or error.
	LogLevel string `yaml:"log_level"`
	// Listen is the IP address and port the service answers on.
	Listen string `yaml:"listen"`
	// AllowedOrigins are the addresses Console is opened at. A page from
	// anywhere else is refused.
	AllowedOrigins []Origin `yaml:"allowed_origins"`
	// SecretFile holds a secret that every call must then carry. Blank, the
	// default, asks for none.
	SecretFile string `yaml:"secret_file"`
	// AdminSecretFile holds the key that administering the service over its
	// API needs. Blank, the default, turns that off.
	AdminSecretFile string `yaml:"admin_secret_file"`
	// Metrics is the page that monitoring reads.
	Metrics Metrics `yaml:"metrics"`

	// Vocabulary is names and terms that transcription should expect.
	Vocabulary []string `yaml:"vocabulary"`

	// Selected names the profile each kind uses. A blank one is off.
	Selected Selected `yaml:"selected"`
	// Offered names more profiles, which a conversation may choose instead.
	Offered Offered `yaml:"offered"`
	// Defaults are how conversations are spoken unless they say otherwise.
	Defaults Defaults `yaml:"defaults"`

	Transcription   map[string]*Profile `yaml:"transcription"`
	Synthesis       map[string]*Profile `yaml:"synthesis"`
	SpeechDetection map[string]*Profile `yaml:"speech_detection"`
	TurnDetection   map[string]*Profile `yaml:"turn_detection"`
	Summary         map[string]*Profile `yaml:"summary"`

	// Models are the user's own additions to the built-in catalogue.
	Models    map[string]*Model `yaml:"models"`
	catalogue *Catalogue
}

// Selected is one profile name for each kind.
type Selected struct {
	Transcription   string `yaml:"transcription"`
	Synthesis       string `yaml:"synthesis"`
	SpeechDetection string `yaml:"speech_detection"`
	TurnDetection   string `yaml:"turn_detection"`
	Summary         string `yaml:"summary"`
}

// Profile is one configured provider.
type Profile struct {
	Name string `yaml:"-"`
	Kind Kind   `yaml:"-"`

	Adapter string `yaml:"adapter"`
	Model   string `yaml:"model"`
	// Endpoint is the base URL of an endpoint adapter's API.
	Endpoint Endpoint `yaml:"endpoint"`
	// CredentialFile holds the endpoint's key. The key isn't in the config
	// itself, which gets shown, copied and backed up.
	CredentialFile string `yaml:"credential_file"`
	// SendsOffHost is the user's word that this profile may send voice or
	// conversation data to another machine.
	SendsOffHost bool `yaml:"sends_off_host"`
	// Device is where a local model runs. Default cpu.
	Device Device `yaml:"device"`
	// Voices are the output voices on offer, the first being the default.
	Voices []string `yaml:"voices"`
	// Pronunciations say how to say words that the voice gets wrong, as
	// pronounce.Entries.
	Pronunciations map[string]string `yaml:"pronunciations"`
	// Pronounces is the adapter's: a request can bring pronunciations too.
	Pronounces bool `yaml:"-"`
	// InShort is the model's, if it is one that runs here.
	InShort string `yaml:"-"`
	// Timeout is the longest wait for the provider: for a transcript or a
	// summary, or for the next of the speech. Default 30s, and 10s for a
	// summary, which a listener waits for in silence.
	Timeout time.Duration `yaml:"timeout"`

	// Threshold is how sure a detector must be, between 0 and 1: that
	// someone is speaking, or that they have finished. Default 0.5.
	Threshold float64 `yaml:"threshold"`
	// MinSpeech is how long a sound must last to be speech, and Pause how
	// long a silence must be to ask whether the turn is over. They are
	// speech detection's.
	MinSpeech time.Duration `yaml:"min_speech"`
	Pause     time.Duration `yaml:"pause"`
	// MaxPause is the silence that ends a turn whatever turn detection says.
	MaxPause time.Duration `yaml:"max_pause"`
}

// Voice is the profile's default voice.
func (p *Profile) Voice() string {
	if len(p.Voices) == 0 {
		return ""
	}
	return p.Voices[0]
}

// Destination is where a profile's data goes, fit to show to a user.
type Destination struct {
	OffHost bool
	// Host is the endpoint's host and port alone; blank for a local model.
	Host string
}

// Destination reports where the profile sends data.
func (p *Profile) Destination() *Destination {
	return &Destination{OffHost: p.SendsOffHost || p.Endpoint.OffHost(), Host: p.Endpoint.Host()}
}

// Describe says what the profile uses and where data goes, for a person.
func (p *Profile) Describe() string {
	to := p.Destination()
	switch {
	case to.OffHost:
		return fmt.Sprintf("%s, model %s. SENDS DATA OFF THIS MACHINE, to or through %s", p.Name, p.Model, to.Host)
	case to.Host != "":
		return fmt.Sprintf("%s, model %s, on this machine at %s", p.Name, p.Model, to.Host)
	}
	return fmt.Sprintf("%s, model %s, on this machine's %s", p.Name, p.Model, p.Device)
}

// Profiles are the profiles of kind, by name.
func (c *Config) Profiles(kind Kind) map[string]*Profile {
	switch kind {
	case Transcription:
		return c.Transcription
	case Synthesis:
		return c.Synthesis
	case SpeechDetection:
		return c.SpeechDetection
	case TurnDetection:
		return c.TurnDetection
	case Summary:
		return c.Summary
	}
	return nil
}

// SelectedName is the name of kind's selected profile, or "".
func (c *Config) SelectedName(kind Kind) string {
	switch kind {
	case Transcription:
		return c.Selected.Transcription
	case Synthesis:
		return c.Selected.Synthesis
	case SpeechDetection:
		return c.Selected.SpeechDetection
	case TurnDetection:
		return c.Selected.TurnDetection
	case Summary:
		return c.Selected.Summary
	}
	return ""
}

// SelectedProfile is kind's selected profile, or nil.
func (c *Config) SelectedProfile(kind Kind) *Profile { return c.Profiles(kind)[c.SelectedName(kind)] }

// Level is LogLevel for slog.
func (c *Config) Level() slog.Level {
	l, _ := parseLevel(c.LogLevel) // validated by Parse
	return l
}

func parseLevel(s string) (slog.Level, error) {
	levels := map[string]slog.Level{"debug": slog.LevelDebug, "info": slog.LevelInfo, "warn": slog.LevelWarn, "error": slog.LevelError}
	l, ok := levels[s]
	if !ok {
		return 0, errors.New("log_level: expected debug, info, warn or error")
	}
	return l, nil
}

// PathVariable names the environment variable that has the config's path. The
// installed service is told its config this way.
const PathVariable = "SLOP_VOICE_CONFIG"

// DefaultPath is where the config is unless a flag says otherwise.
func DefaultPath(lookup func(string) (string, bool), home string) string {
	if path, ok := lookup(PathVariable); ok && path != "" {
		return path
	}
	return filepath.Join(under(lookup, "XDG_CONFIG_HOME", filepath.Join(home, ".config")), FileName)
}

// ModelsDir is where models are installed.
func ModelsDir(lookup func(string) (string, bool), home string) string {
	return filepath.Join(under(lookup, "XDG_DATA_HOME", filepath.Join(home, ".local", "share")), "models")
}

// EnginesDir is where the engines that run models are installed.
func EnginesDir(lookup func(string) (string, bool), home string) string {
	return filepath.Join(under(lookup, "XDG_DATA_HOME", filepath.Join(home, ".local", "share")), "engines")
}

// SocketPath is where the running service takes commands. The runtime
// directory isn't always there, for a system service say.
func SocketPath(lookup func(string) (string, bool), home string) string {
	return filepath.Join(under(lookup, "XDG_RUNTIME_DIR", filepath.Join(home, ".local", "state")), "control.sock")
}

func under(lookup func(string) (string, bool), name, otherwise string) string {
	// go-service-kit ignores a relative value, as the XDG spec says.
	d := servicekit.ResolveXDG(name, func(name string) string {
		v, _ := lookup(name)
		return v
	}, otherwise)
	return filepath.Join(d.Path, app)
}

// Source is where a config comes from and what it may refer to.
type Source struct {
	Path string
	// Home expands "~".
	Home     string
	Adapters map[string]*AdapterInfo
	// Catalogue is the built-in models. Nil is none.
	Catalogue *Catalogue
}

// Load reads, defaults and validates the config at src.Path. Every error is an
// *InvalidError.
func Load(src *Source) (*Config, error) {
	raw, err := os.ReadFile(src.Path)
	if err != nil {
		return nil, &InvalidError{Problems: []*Problem{{}}, err: err}
	}
	return Parse(raw, src)
}

// Parse is Load on bytes. It reports every problem it finds, not the first,
// as an *InvalidError.
func Parse(raw []byte, src *Source) (*Config, error) {
	c := &Config{}
	if err := decodeStrict(raw, c); err != nil {
		return nil, unreadable(err)
	}
	v := &validation{c: c, src: src}
	v.run()
	if len(v.problems) > 0 {
		return nil, invalid(v.problems)
	}
	return c, nil
}

// decodeStrict reads one YAML document. A misspelt key is an error: ignored,
// it would be a setting that silently doesn't apply.
func decodeStrict(raw []byte, into any) error {
	docs := yaml.NewDecoder(bytes.NewReader(raw))
	docs.KnownFields(true)
	err := docs.Decode(into)
	if errors.Is(err, io.EOF) {
		return nil // an empty file: all defaults
	}
	if err != nil {
		return err
	}
	if err := docs.Decode(&yaml.Node{}); !errors.Is(err, io.EOF) {
		return errors.New("expected a single YAML document")
	}
	return nil
}

type validation struct {
	c        *Config
	src      *Source
	problems []error
}

func (v *validation) add(format string, a ...any) {
	v.problems = append(v.problems, fmt.Errorf(format, a...))
}

func (v *validation) run() {
	if v.c.LocalOnly == nil {
		v.c.LocalOnly = new(bool)
		*v.c.LocalOnly = true
	}
	if v.c.LogLevel == "" {
		v.c.LogLevel = "info"
	}
	if _, err := parseLevel(v.c.LogLevel); err != nil {
		v.problems = append(v.problems, err)
	}
	v.access()
	v.vocabulary()
	v.defaults()
	for _, name := range slices.Sorted(maps.Keys(v.c.Models)) {
		v.problems = append(v.problems, checkModel(name, v.c.Models[name])...)
	}
	v.c.catalogue = v.src.Catalogue.with(v.c.Models)
	for _, kind := range Kinds() {
		profiles := v.c.Profiles(kind)
		for _, name := range slices.Sorted(maps.Keys(profiles)) {
			v.profile(kind, name, profiles[name])
		}
		if name := v.c.SelectedName(kind); name != "" {
			v.use("selected."+string(kind), kind, name)
		}
		v.offers(kind)
	}
}

// Names end up in logs and, later, metric labels.
var profileName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

func (v *validation) profile(kind Kind, name string, p *Profile) {
	at := fmt.Sprintf("%s.%s", kind, name)
	if !profileName.MatchString(name) {
		v.add("%s: a profile's name is lowercase letters, digits, dots, dashes and underscores, at most 64", kind)
		return
	}
	if p == nil {
		v.add("%s: the profile is empty", at)
		return
	}
	p.Name, p.Kind = name, kind
	if p.Timeout == 0 {
		switch kind {
		case Summary:
			p.Timeout = summaryTimeout
		case SpeechDetection, TurnDetection:
			p.Timeout = detectionTimeout
		default:
			p.Timeout = defaultTimeout
		}
	}
	if p.Timeout < 0 {
		v.add("%s.timeout: must be positive", at)
	}
	if p.Model == "" {
		v.add("%s.model: required", at)
	}
	v.voices(at, p)
	v.detection(at, p)
	info := v.src.Adapters[p.Adapter]
	p.Pronounces = info != nil && info.Pronounces && kind == Synthesis
	v.pronunciations(at, p, info)
	switch {
	case info == nil:
		v.add("%s.adapter: expected one of: %s", at, strings.Join(slices.Sorted(maps.Keys(v.src.Adapters)), ", "))
	case !slices.Contains(info.Kinds, kind):
		v.add("%s.adapter: %s doesn't do %s", at, p.Adapter, kind)
	case info.Local:
		v.localModel(at, p)
		if info.Managed {
			v.model(at, p)
		}
	default:
		v.endpoint(at, p)
	}
}

func (v *validation) voices(at string, p *Profile) {
	switch {
	case p.Kind != Synthesis:
		if len(p.Voices) > 0 {
			v.add("%s.voices: only for %s", at, Synthesis)
		}
	case len(p.Voices) == 0:
		v.add("%s.voices: list at least one, the default first", at)
	case slices.Contains(p.Voices, ""):
		v.add("%s.voices: a voice is blank", at)
	}
}

// detection defaults and checks the settings that only detectors have.
func (v *validation) detection(at string, p *Profile) {
	hears, judges := p.Kind == SpeechDetection, p.Kind == TurnDetection
	switch {
	case !hears && !judges:
		if p.Threshold != 0 {
			v.add("%s.threshold: only for %s and %s", at, SpeechDetection, TurnDetection)
		}
	case p.Threshold == 0:
		p.Threshold = defaultThreshold
	case !(p.Threshold > 0 && p.Threshold < 1): // NaN too
		v.add("%s.threshold: expected a number between 0 and 1", at)
	}
	for _, d := range []struct {
		name      string
		value     *time.Duration
		has       bool
		only      Kind
		otherwise time.Duration
	}{
		{"min_speech", &p.MinSpeech, hears, SpeechDetection, defaultMinSpeech},
		{"pause", &p.Pause, hears, SpeechDetection, defaultPause},
		{"max_pause", &p.MaxPause, judges, TurnDetection, defaultMaxPause},
	} {
		switch {
		case !d.has:
			if *d.value != 0 {
				v.add("%s.%s: only for %s", at, d.name, d.only)
			}
		case *d.value == 0:
			*d.value = d.otherwise
		case *d.value < 0 || *d.value > time.Minute:
			v.add("%s.%s: expected a time up to a minute", at, d.name)
		}
	}
}

func (v *validation) vocabulary() {
	if len(v.c.Vocabulary) > maxVocabulary {
		v.add("vocabulary: at most %d entries", maxVocabulary)
	}
	for i, term := range v.c.Vocabulary {
		if strings.TrimSpace(term) == "" || len(term) > maxTerm || strings.ContainsFunc(term, unicode.IsControl) {
			v.add("vocabulary[%d]: expected a name or term on one line, of at most %d bytes", i, maxTerm)
		}
	}
}

func (v *validation) pronunciations(at string, p *Profile, info *AdapterInfo) {
	switch {
	case len(p.Pronunciations) == 0 || info == nil:
	case p.Kind != Synthesis:
		v.add("%s.pronunciations: only for %s", at, Synthesis)
	case !info.Pronounces:
		v.add("%s.pronunciations: %s can't be told how to say a word", at, p.Adapter)
	default:
		if err := pronounce.Entries(p.Pronunciations).Check(); err != nil {
			v.add("%s.pronunciations, in the order of the words: %w", at, err)
		}
	}
}

func (v *validation) localModel(at string, p *Profile) {
	if p.Endpoint.set() || p.CredentialFile != "" || p.SendsOffHost {
		v.add("%s: %s runs on this machine, so it takes no endpoint, credential_file or sends_off_host", at, p.Adapter)
	}
	if p.Device == "" {
		p.Device = CPU
	}
	if !p.Device.valid() {
		v.add("%s.device: expected cpu, gpu or gpu:<number>", at)
	}
}

func (v *validation) endpoint(at string, p *Profile) {
	if p.Device != "" {
		v.add("%s.device: only for models that Slop Voice runs itself", at)
	}
	if err := p.Endpoint.check(); err != nil {
		v.add("%s.endpoint: %w", at, err)
	}
	if p.CredentialFile == "" {
		return
	}
	p.CredentialFile = v.file(at+".credential_file", p.CredentialFile)
}

// file is the whole path of a file the config names.
func (v *validation) file(at, path string) string {
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		path = filepath.Join(v.src.Home, rest)
	}
	if filepath.IsAbs(path) {
		return path
	}
	// Relative to the config, not to wherever the service was started.
	dir, err := filepath.Abs(filepath.Dir(v.src.Path))
	if err != nil {
		v.add("%s: %w", at, err)
	}
	return filepath.Join(dir, path)
}

// use holds a profile that can be used to the off-host rules. A cloud profile
// that is only defined sends nothing, so it may stay in a local-only config.
func (v *validation) use(at string, kind Kind, name string) {
	p := v.c.Profiles(kind)[name]
	if p == nil {
		v.add("%s: there is no such profile under %s", at, kind)
		return
	}
	to := p.Destination()
	if !to.OffHost {
		return
	}
	if *v.c.LocalOnly {
		v.add("%s: %s sends data to %s, off this machine: set local_only: false to allow that", at, name, to.Host)
	}
	if !p.SendsOffHost {
		v.add("%s.%s: sends data to %s, off this machine: set sends_off_host: true to allow that", kind, name, to.Host)
	}
}
