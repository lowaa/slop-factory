// Package pronounce turns text into the phonemes that Kokoro was trained on,
// those of Misaki (https://github.com/hexgrad/misaki, Apache-2.0). It uses
// Misaki's dictionaries, and follows its rules for endings and stress.
package pronounce

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"unicode"
)

// Dialect is an English that Kokoro speaks.
type Dialect string

// The dialects, as Misaki's file names have them.
const (
	British  Dialect = "gb"
	American Dialect = "us"
)

const (
	primary   = "ˈ"
	secondary = "ˌ"
	vowels    = "AIOQWYaiuæɑɒɔəɛɜɪʊʌᵻɐ"
	// tapped are the sounds after which an American t turns into ɾ.
	tapped = "AIOWYiuæɑəɛɪɹʊʌ"
)

// entry is a word's pronunciation, with those for its other parts of speech.
type entry struct {
	usual string
	as    map[string]string
}

// UnmarshalJSON takes a pronunciation, or several by part of speech, where
// null means the word isn't said as one then.
func (e *entry) UnmarshalJSON(raw []byte) error {
	if raw[0] == '"' {
		return json.Unmarshal(raw, &e.usual)
	}
	if err := json.Unmarshal(raw, &e.as); err != nil {
		return err
	}
	e.usual = e.as["DEFAULT"]
	return nil
}

func (e *entry) sound(part string) string {
	if s := e.as[part]; s != "" {
		return s
	}
	return e.usual
}

// Lexicon is the dictionaries of one dialect. It doesn't change.
type Lexicon struct {
	dialect Dialect
	words   map[string]*entry
}

// NewLexicon reads Misaki's dictionaries, the most trusted first.
func NewLexicon(d Dialect, dictionaries ...io.Reader) (*Lexicon, error) {
	l := &Lexicon{dialect: d, words: map[string]*entry{}}
	for i, r := range dictionaries {
		var all map[string]*entry
		if err := json.NewDecoder(r).Decode(&all); err != nil {
			return nil, fmt.Errorf("pronounce: dictionary %d: %w", i+1, err)
		}
		for w, e := range all {
			if e != nil && l.words[w] == nil {
				l.words[w] = e
			}
		}
	}
	for letter := 'A'; letter <= 'Z'; letter++ {
		if l.words[string(letter)] == nil {
			return nil, fmt.Errorf("pronounce: the dictionaries have no letter %c", letter)
		}
	}
	return l, nil
}

// find is w's entry, however it is capitalised.
func (l *Lexicon) find(w string) *entry {
	if e := l.words[w]; e != nil {
		return e
	}
	lower := strings.ToLower(w)
	if e := l.words[lower]; e != nil {
		return e
	}
	return l.words[title(lower)]
}

func title(lower string) string {
	for i, r := range lower {
		return string(unicode.ToUpper(r)) + lower[i+len(string(r)):]
	}
	return lower
}

// spell says w's letters.
func (l *Lexicon) spell(w string) string {
	var all strings.Builder
	for _, r := range strings.ToUpper(w) {
		if e := l.words[string(r)]; e != nil {
			all.WriteString(e.usual)
		}
	}
	// The last letter has the main stress.
	s := strings.ReplaceAll(all.String(), secondary, "")
	last := strings.LastIndex(s, primary)
	if last < 0 {
		return s
	}
	return strings.ReplaceAll(s[:last], primary, secondary) + s[last:]
}

// word is how w is said as the part of speech given, or "" if neither it nor
// what it is formed from is in the dictionaries.
func (l *Lexicon) word(w, part string) string {
	if e := l.find(w); e != nil {
		return e.sound(part)
	}
	for _, form := range []func(string) string{l.plural, l.past, l.ongoing} {
		if s := form(w); s != "" {
			return s
		}
	}
	return ""
}

// stem is the first of the words given that is known.
func (l *Lexicon) stem(words ...string) string {
	for _, w := range words {
		if len(w) > 1 {
			if e := l.find(w); e != nil {
				return e.sound("VERB")
			}
		}
	}
	return ""
}

func (l *Lexicon) plural(w string) string {
	if base, ok := strings.CutSuffix(w, "s'"); ok {
		w = base + "s"
	}
	if base, ok := strings.CutSuffix(w, "'s"); ok {
		return l.withS(l.word(base, ""))
	}
	if !strings.HasSuffix(w, "s") || strings.HasSuffix(w, "ss") {
		return ""
	}
	words := []string{strings.TrimSuffix(w, "s")}
	if base, ok := strings.CutSuffix(w, "ies"); ok {
		words = append(words, base+"y")
	} else if base, ok := strings.CutSuffix(w, "es"); ok {
		words = append(words, base)
	}
	return l.withS(l.stem(words...))
}

func (l *Lexicon) weak() string {
	if l.dialect == British {
		return "ɪ"
	}
	return "ᵻ"
}

func (l *Lexicon) withS(stem string) string {
	switch {
	case stem == "":
		return ""
	case ends(stem, "ptkfθ"):
		return stem + "s"
	case ends(stem, "szʃʒʧʤ"):
		return stem + l.weak() + "z"
	}
	return stem + "z"
}

func (l *Lexicon) past(w string) string {
	base, ok := strings.CutSuffix(w, "ed")
	if !ok {
		return ""
	}
	stem := l.stem(base+"e", base, undoubled(base), unY(base))
	switch {
	case stem == "":
		return ""
	case ends(stem, "pkfθʃsʧ"):
		return stem + "t"
	case ends(stem, "d"):
		return stem + l.weak() + "d"
	case !ends(stem, "t"):
		return stem + "d"
	case l.dialect == American && ends(strings.TrimSuffix(stem, "t"), tapped):
		return strings.TrimSuffix(stem, "t") + "ɾᵻd"
	}
	return stem + l.weak() + "d"
}

func (l *Lexicon) ongoing(w string) string {
	base, ok := strings.CutSuffix(w, "ing")
	if !ok || !strings.ContainsAny(base, "aeiouy") { // "thing" isn't from "the"
		return ""
	}
	stem := l.stem(base, base+"e", undoubled(base))
	switch {
	case stem == "":
		return ""
	case l.dialect == British && ends(stem, "əː") && strings.HasSuffix(strings.TrimSuffix(base, "e"), "r"):
		return stem + "ɹɪŋ" // the r that is silent in "monitor" is heard in "monitoring"
	case l.dialect == American && ends(stem, "t") && ends(strings.TrimSuffix(stem, "t"), tapped):
		return strings.TrimSuffix(stem, "t") + "ɾɪŋ"
	}
	return stem + "ɪŋ"
}

// undoubled is "stop" for "stopp", and "" for a word without a double end.
func undoubled(w string) string {
	if n := len(w); n > 2 && w[n-1] == w[n-2] {
		return w[:n-1]
	}
	return ""
}

func unY(w string) string {
	if base, ok := strings.CutSuffix(w, "i"); ok {
		return base + "y"
	}
	return ""
}

func ends(s, set string) bool {
	last := lastRune(s)
	return last != 0 && strings.ContainsRune(set, last)
}

func lastRune(s string) (last rune) {
	for _, r := range s {
		last = r
	}
	return last
}

// startsWithVowel tells what is said of the word before it: "the apple".
func startsWithVowel(sound string) bool {
	for _, r := range sound {
		if !strings.ContainsRune(primary+secondary, r) {
			return strings.ContainsRune(vowels, r)
		}
	}
	return false
}
