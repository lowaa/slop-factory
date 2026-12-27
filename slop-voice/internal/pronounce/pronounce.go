package pronounce

import (
	"context"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/lowaa/slop-factory/slop-voice/internal/spoken"
)

// Guesser says words that no dictionary has.
type Guesser interface {
	// Guess is how a word of small letters may be said, or "" if it can't tell.
	Guess(ctx context.Context, d Dialect, word string) (string, error)
}

// Sound is a word's phonemes, or a mark between words.
type Sound struct {
	Word     string // as it is written
	Phonemes string
	Mark     rune
}

// Voice pronounces one dialect. It can be used from several goroutines.
type Voice struct {
	words   *Lexicon
	guess   Guesser
	entries []Entries // the first that has a word decides
}

// NewVoice looks words up in own first, which has passed Check.
func NewVoice(words *Lexicon, guess Guesser, own Entries) (*Voice, error) {
	built, err := Corrections(words.dialect)
	if err != nil {
		return nil, err
	}
	return &Voice{words: words, guess: guess, entries: []Entries{own.index(), built.index()}}, nil
}

// With is v for one request, whose own entries come before all others.
func (v *Voice) With(own Entries) *Voice {
	if len(own) == 0 {
		return v
	}
	return &Voice{words: v.words, guess: v.guess, entries: append([]Entries{own.index()}, v.entries...)}
}

func (v *Voice) entry(w string) (string, bool) {
	for _, e := range v.entries {
		if s, ok := e.find(w); ok {
			return s, true
		}
	}
	return "", false
}

// owned is entry for w, or for what w is the plural or possessive of.
func (v *Voice) owned(w string) (s string, ending bool, ok bool) {
	if s, ok = v.entry(w); ok {
		return s, false, true
	}
	for _, end := range []string{"'s", "s"} {
		if base, cut := strings.CutSuffix(w, end); cut {
			if s, ok = v.entry(base); ok {
				return s, true, true
			}
		}
	}
	return "", false, false
}

// Say is text's sounds.
func (v *Voice) Say(ctx context.Context, text string) ([]Sound, error) {
	tokens := spoken.Tokens(text, func(w string) bool { _, _, ok := v.owned(w); return ok })
	sounds := make([]Sound, len(tokens))
	// From the end, as "the" and "to" depend on the sound that follows.
	next := ""
	for i, t := range slices.Backward(tokens) {
		if t.Mark != 0 {
			sounds[i] = Sound{Mark: t.Mark}
			next = ""
			continue
		}
		before := ""
		if i > 0 {
			before = tokens[i-1].Word
		}
		s, err := v.say(ctx, t, before, next)
		if err != nil {
			return nil, err
		}
		sounds[i] = Sound{Word: t.Word, Phonemes: s}
		if s != "" {
			next = s
		}
	}
	return slices.DeleteFunc(sounds, func(s Sound) bool { return s.Mark == 0 && s.Phonemes == "" }), nil
}

func (v *Voice) say(ctx context.Context, t spoken.Token, before, next string) (string, error) {
	if t.Letters {
		return v.words.spell(t.Word), nil
	}
	if s, ending, ok := v.owned(t.Word); ok {
		s, err := v.respelt(ctx, s)
		if ending {
			s = v.words.withS(s)
		}
		return s, err
	}
	if s := small(t.Word, next); s != "" {
		return s, nil
	}
	return v.word(ctx, t.Word, part(before))
}

// respelt says an entry. Its words aren't looked up among the entries, where
// they could lead back to it.
func (v *Voice) respelt(ctx context.Context, s string) (string, error) {
	if p, ok := phonetic(s); ok {
		return strings.TrimSpace(p), nil
	}
	var all []string
	for w := range strings.FieldsFuncSeq(s, func(r rune) bool { return r == ' ' || r == '-' }) {
		p, err := v.word(ctx, w, "")
		if err != nil {
			return "", err
		}
		all = append(all, p)
	}
	return strings.Join(all, " "), nil
}

// small are the words whose sound depends on the next one's.
func small(w, next string) string {
	switch w {
	case "a":
		return "ɐ"
	case "A":
		if next != "" {
			return "ɐ"
		}
	case "an", "An":
		return "ɐn"
	case "the", "The", "THE":
		if startsWithVowel(next) {
			return "ði"
		}
		return "ðə"
	case "to", "To":
		switch {
		case next == "":
			return ""
		case startsWithVowel(next):
			return "tʊ"
		}
		return "tə"
	case "I":
		return "ˌI"
	}
	return ""
}

var (
	beforeVerb = strings.Fields("to will would can could can't cannot should shall must may might don't doesn't didn't won't i you we they please let's")
	beforeNoun = strings.Fields("a an the this that my your our their its no each every any some in of for")
	beforePast = strings.Fields("have has had was were been be is are already i've we've you've not")
)

// part guesses the part of speech of the word after before, for the few that
// are said two ways: "to use it" and "the use of it".
func part(before string) string {
	switch w := strings.ToLower(before); {
	case slices.Contains(beforeVerb, w):
		return "VERB"
	case slices.Contains(beforeNoun, w):
		return "NOUN"
	case slices.Contains(beforePast, w):
		return "VBN"
	}
	return ""
}

// shouted are the short words more likely to be meant than an abbreviation
// when they are in capitals.
var shouted = strings.Fields("ALL AND ANY BUT CAN DO FOR HAS IF IS NEW NO NOT NOW OFF ON ONE OR OUT SO THE TO TWO WAS YES YOU")

const longestAbbreviation = 5

func (v *Voice) word(ctx context.Context, w, part string) (string, error) {
	n := utf8.RuneCountInString(w)
	if base, ok := strings.CutSuffix(w, "s"); ok && n > 2 && isCapitals(strings.TrimSuffix(base, "'")) {
		return v.words.withS(v.capitals(strings.TrimSuffix(base, "'"))), nil // PRs, API's
	}
	if n == 1 {
		return v.words.spell(w), nil
	}
	if isCapitals(w) {
		if s := v.capitals(w); s != "" {
			return s, nil
		}
	}
	if s := v.words.word(w, part); s != "" {
		return s, nil
	}
	lower := strings.ToLower(w)
	end := ""
	if base, ok := strings.CutSuffix(lower, "'s"); ok {
		lower, end = base, "s"
	}
	if !strings.ContainsAny(lower, "aeiouy") {
		return v.words.spell(w), nil // css, npm
	}
	s, err := v.guess.Guess(ctx, v.words.dialect, lower)
	if err != nil {
		return "", err
	}
	if s == "" {
		return v.words.spell(w), nil
	}
	if end != "" {
		s = v.words.withS(s)
	}
	return s, nil
}

func isCapitals(w string) bool { return w != "" && w == strings.ToUpper(w) && w != strings.ToLower(w) }

// capitals says w as an abbreviation or a word, or "" if it is a long one
// that isn't known.
func (v *Voice) capitals(w string) string {
	e := v.words.words[w]
	switch {
	case e != nil && e.as == nil:
		return e.usual // ASCII, say
	case slices.Contains(shouted, w):
		return v.words.word(w, "")
	case utf8.RuneCountInString(w) > 3 || e != nil && e.as["NOUN"] != "":
		if s := v.words.word(w, ""); s != "" {
			return s
		}
	}
	if utf8.RuneCountInString(w) > longestAbbreviation {
		return ""
	}
	return v.words.spell(w)
}
