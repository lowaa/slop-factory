package config

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Model is one that Slop Voice installs and runs itself.
type Model struct {
	Name string `yaml:"-"`
	// Kind is the job it does, and Adapter the engine that runs it.
	Kind    Kind   `yaml:"kind"`
	Adapter string `yaml:"adapter"`
	// Description and Licence are for whoever chooses what to install.
	Description string `yaml:"description"`
	Licence     string `yaml:"licence"`
	// InShort is how it differs from others of its kind, in a few words, for
	// whoever chooses between them in Console.
	InShort string `yaml:"in_short"`
	// Devices are what it can run on: cpu, gpu or both, the default.
	Devices []string `yaml:"devices"`
	// Voices are those of a synthesis model.
	Voices []string `yaml:"voices"`
	Files  []*File  `yaml:"files"`
}

// File is one of a model's files and what proves it is the right one.
type File struct {
	Name   string `yaml:"name" json:"name"`
	URL    string `yaml:"url" json:"-"`
	Size   int64  `yaml:"size" json:"size"`
	SHA256 string `yaml:"sha256" json:"sha256"`
}

// Version identifies the model's exact files. Where they are downloaded
// from doesn't matter.
func (m *Model) Version() string {
	files := slices.SortedFunc(slices.Values(m.Files), func(a, b *File) int { return strings.Compare(a.Name, b.Name) })
	h := sha256.New()
	for _, f := range files {
		_, _ = fmt.Fprintf(h, "%s %s\n", f.SHA256, f.Name)
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// Size is that of all its files, in bytes.
func (m *Model) Size() int64 {
	var n int64
	for _, f := range m.Files {
		n += f.Size
	}
	return n
}

// Preset is a set of models to install together.
type Preset struct {
	Description string   `yaml:"description"`
	Models      []string `yaml:"models"`
}

// Catalogue is the models that can be installed.
type Catalogue struct {
	Models  map[string]*Model  `yaml:"models"`
	Presets map[string]*Preset `yaml:"presets"`
}

// ParseCatalogue reads and checks the catalogue built into the program.
func ParseCatalogue(raw []byte) (*Catalogue, error) {
	c := &Catalogue{}
	if err := decodeStrict(raw, c); err != nil {
		return nil, fmt.Errorf("catalogue: %w", err)
	}
	var problems []error
	for _, name := range slices.Sorted(maps.Keys(c.Models)) {
		problems = append(problems, checkModel(name, c.Models[name])...)
		if m := c.Models[name]; m != nil && m.Licence == "" {
			problems = append(problems, fmt.Errorf("models.%s.licence: required", name))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(c.Presets)) {
		problems = append(problems, c.checkPreset(name)...)
	}
	if err := errors.Join(problems...); err != nil {
		return nil, fmt.Errorf("catalogue: %w", err)
	}
	return c, nil
}

func (c *Catalogue) checkPreset(name string) []error {
	p := c.Presets[name]
	if !profileName.MatchString(name) || p == nil || len(p.Models) == 0 {
		return []error{fmt.Errorf("presets.%s: needs a lowercase name and at least one model", name)}
	}
	var problems []error
	if c.Models[name] != nil {
		problems = append(problems, fmt.Errorf("presets.%s: a model has that name too", name))
	}
	for _, m := range p.Models {
		if c.Models[m] == nil {
			problems = append(problems, fmt.Errorf("presets.%s: there is no model %s", name, m))
		}
	}
	return problems
}

// with is c with own added. One of the user's own replaces a built-in one of
// the same name, so that an upgrade that adds a name can't break a config.
func (c *Catalogue) with(own map[string]*Model) *Catalogue {
	all := &Catalogue{Models: map[string]*Model{}}
	if c != nil {
		maps.Copy(all.Models, c.Models)
		all.Presets = c.Presets
	}
	maps.Copy(all.Models, own)
	return all
}

var (
	fileName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	sum256   = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// ValidName reports whether name can be a model's: it is also a directory's.
func ValidName(name string) bool { return profileName.MatchString(name) }

func checkModel(name string, m *Model) (problems []error) {
	at := "models." + name
	add := func(format string, a ...any) { problems = append(problems, fmt.Errorf(at+format, a...)) }
	if !ValidName(name) {
		add(": a model's name is lowercase letters, digits, dots, dashes and underscores, at most 64")
		return problems
	}
	if m == nil {
		add(": the model is empty")
		return problems
	}
	m.Name = name
	if !slices.Contains(Kinds(), m.Kind) {
		add(".kind: expected one of: %s, %s, %s, %s", Transcription, Synthesis, SpeechDetection, TurnDetection)
	}
	if m.Adapter == "" {
		add(".adapter: required")
	}
	if len(m.Devices) == 0 {
		m.Devices = []string{string(CPU), gpu}
	}
	for _, d := range m.Devices {
		if d != string(CPU) && d != gpu {
			add(".devices: expected cpu, gpu or both")
		}
	}
	if (m.Kind == Synthesis) != (len(m.Voices) > 0) || slices.Contains(m.Voices, "") {
		add(".voices: a synthesis model lists its voices, and no other has any")
	}
	if utf8.RuneCountInString(m.InShort) > maxInShort || strings.ContainsFunc(m.InShort, unicode.IsControl) {
		add(".in_short: at most %d characters, on one line", maxInShort)
	}
	return append(problems, checkFiles(at, m.Files)...)
}

func checkFiles(at string, files []*File) (problems []error) {
	if len(files) == 0 {
		return []error{fmt.Errorf("%s.files: list at least one", at)}
	}
	seen := map[string]bool{ManifestName: true}
	for i, f := range files {
		add := func(format string, a ...any) {
			problems = append(problems, fmt.Errorf("%s.files[%d]"+format, append([]any{at, i}, a...)...))
		}
		if f == nil {
			add(": empty")
			continue
		}
		if !fileName.MatchString(f.Name) || seen[f.Name] {
			add(".name: expected a plain file name of its own")
		}
		seen[f.Name] = true
		if f.Size <= 0 {
			add(".size: required, in bytes")
		}
		if !sum256.MatchString(f.SHA256) {
			add(".sha256: required, as 64 lowercase hex digits")
		}
		if err := CheckDownload(f.URL); err != nil {
			add(".url: %w", err)
		}
	}
	return problems
}

// maxInShort leaves room for a profile's name beside it in a phone's list.
const maxInShort = 40

// ManifestName is the file that Slop Voice adds to a model's own.
const ManifestName = "manifest.json"

// CheckDownload refuses an address that a model may not come from. The
// error doesn't quote it: a redirect's can hold a signature.
func CheckDownload(address string) error {
	u, err := url.Parse(address)
	if err != nil || u.Hostname() == "" || u.Opaque != "" || u.User != nil || u.Fragment != "" {
		return errors.New("expected https://host/path, without a user name, password or fragment")
	}
	here := &Endpoint{url: u}
	if u.Scheme != "https" && (u.Scheme != "http" || here.OffHost()) {
		return errors.New("needs https, except from this machine")
	}
	return nil
}

// Catalogue is the models a profile may name: the built-in ones and the
// config's own.
func (c *Config) Catalogue() *Catalogue { return c.catalogue }

// InShort is that of p's model, if it is one that runs here. It isn't in the
// profile, whose every change loads the model again.
func (c *Config) InShort(p *Profile) string {
	if m := c.catalogue.Models[p.Model]; m != nil && m.Adapter == p.Adapter {
		return m.InShort
	}
	return ""
}

// model holds a local profile to what its model can do.
func (v *validation) model(at string, p *Profile) {
	m := v.c.catalogue.Models[p.Model]
	if m == nil {
		if p.Model != "" { // reported already
			v.add("%s.model: there is no model %s: `slop-voice model list` shows them", at, p.Model)
		}
		return
	}
	if m.Kind != p.Kind || m.Adapter != p.Adapter {
		v.add("%s.model: %s is for %s with the adapter %s", at, p.Model, m.Kind, m.Adapter)
	}
	device := string(CPU)
	if p.Device.GPU() {
		device = gpu
	}
	if len(m.Devices) > 0 && !slices.Contains(m.Devices, device) {
		v.add("%s.device: %s runs only on: %s", at, p.Model, strings.Join(m.Devices, ", "))
	}
	for _, voice := range p.Voices {
		if voice != "" && !slices.Contains(m.Voices, voice) {
			v.add("%s.voices: %s has no voice %s", at, p.Model, voice)
		}
	}
}
