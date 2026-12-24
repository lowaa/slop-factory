package pronounce

import (
	_ "embed"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Entries are pronunciations of someone's own: a word, and how to say it.
// That is either other words that sound like it ("cube control"), or
// phonemes between slashes ("/kjˈuːb/"). A word in small letters, or with a
// capital first, stands for itself in any case. One like "US" is only itself.
type Entries map[string]string

const (
	maxWord  = 64
	maxSound = 200
	// phonemes are what Kokoro has a sound for.
	phonemes = "AIOQSTWYabcdefhijklmnopqrstuvwxyzæðŋœøɐɑɒɔɕəɚɛɜɟɡɣɥɨɪɯɰɲɳɴɸɹɻɽɾʁʂʃʈʊʋʌʎʒʔʝʤʦʧˈˌː̃θχᵊᵻβ "
)

var respelling = regexp.MustCompile(`^[A-Za-z]+(?:['-][A-Za-z]+)*(?: [A-Za-z]+(?:['-][A-Za-z]+)*)*$`)

// Check finds what is wrong with e. Its errors name an entry by its place in
// the order of the words, and never quote it: it can be from a conversation.
func (e Entries) Check() error {
	var problems []error
	for i, w := range slices.Sorted(maps.Keys(e)) {
		if w == "" || len(w) > maxWord || strings.ContainsFunc(w, func(r rune) bool { return r <= ' ' }) {
			problems = append(problems, fmt.Errorf("entry %d: expected one word, of at most %d bytes", i+1, maxWord))
		}
		if !sayable(e[w]) {
			problems = append(problems, fmt.Errorf("entry %d: expected English words, or phonemes between slashes that the voice has", i+1))
		}
	}
	return errors.Join(problems...)
}

func sayable(s string) bool {
	if len(s) > maxSound {
		return false
	}
	if p, ok := phonetic(s); ok {
		return strings.TrimSpace(p) != "" && !strings.ContainsFunc(p, func(r rune) bool { return !strings.ContainsRune(phonemes, r) })
	}
	return respelling.MatchString(s)
}

func phonetic(s string) (string, bool) {
	p, ok := strings.CutPrefix(s, "/")
	if !ok {
		return "", false
	}
	return strings.CutSuffix(p, "/")
}

// find is the entry for w.
func (e Entries) find(w string) (string, bool) {
	if s, ok := e[w]; ok {
		return s, true
	}
	lower := strings.ToLower(w)
	if s, ok := e[lower]; ok {
		return s, true
	}
	s, ok := e[title(lower)]
	return s, ok
}

// index has a word such as GitHub under its small letters too.
func (e Entries) index() Entries {
	all := maps.Clone(e)
	for w, s := range e {
		lower := strings.ToLower(w)
		if _, taken := e[lower]; !taken && w != strings.ToUpper(w) {
			all[lower] = s
		}
	}
	return all
}

//go:embed corrections.yaml
var corrections []byte

// correction is an entry, for both dialects or each.
type correction struct{ both, gb, us string }

// UnmarshalYAML implements yaml.Unmarshaler.
func (c *correction) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		return n.Decode(&c.both)
	}
	var each struct{ GB, US string }
	err := n.Decode(&each)
	c.gb, c.us = each.GB, each.US
	return err
}

// Corrections are the entries this build comes with: technical terms that the
// dictionaries lack and that are guessed badly.
func Corrections(d Dialect) (Entries, error) {
	var all map[string]*correction
	if err := yaml.Unmarshal(corrections, &all); err != nil {
		return nil, fmt.Errorf("pronounce: corrections: %w", err)
	}
	e := Entries{}
	for w, c := range all {
		switch {
		case c.both != "":
			e[w] = c.both
		case d == British:
			e[w] = c.gb
		default:
			e[w] = c.us
		}
	}
	if err := e.Check(); err != nil {
		return nil, fmt.Errorf("pronounce: corrections: %w", err)
	}
	return e, nil
}
