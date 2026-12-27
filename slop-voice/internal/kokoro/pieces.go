package kokoro

import (
	"strings"
	"time"
	"unicode/utf8"

	"github.com/lowaa/slop-factory/slop-voice/internal/pronounce"
)

// piece is as much as is synthesised at once.
type piece struct {
	phonemes string
	pause    time.Duration // after it
	words    []span
}

// span is where a word is in the phonemes, in runes, without its marks: they are
// silences.
type span struct {
	word     string
	from, to int
}

const (
	// longest keeps a piece well within the model's 510 phonemes, and the
	// wait for it shorter than the audio before it.
	longest = 180
	// least is the shortest first piece, and the shortest end to cut off in the
	// middle of a phrase: a single short word sounds clipped.
	least = 10
)

// limits are how long the first pieces may be. The first decides how soon
// something is heard, and each has to be made while the one before it plays.
var limits = []int{20, 40}

// strength is how good a place is to divide speech at.
type strength int

const (
	gap strength = iota
	phrase
	sentence
	kinds
)

var pauses = [kinds]time.Duration{gap: 20 * time.Millisecond, phrase: 150 * time.Millisecond, sentence: 350 * time.Millisecond}

func strengthOf(mark rune) strength {
	switch mark {
	case '.', '!', '?':
		return sentence
	case ',', ';', ':', '—', ')':
		return phrase
	}
	return gap
}

// word is a word with the marks that belong to it.
type word struct {
	word  string // as it is written
	open  int    // the marks before its sound
	sound int
	text  string
	size  int
	after strength // of the place after it
}

func words(sounds []pronounce.Sound) []*word {
	var all []*word
	open := ""
	for _, s := range sounds {
		switch {
		case s.Mark == 0:
			w := &word{word: s.Word, open: utf8.RuneCountInString(open), sound: utf8.RuneCountInString(s.Phonemes), text: open + s.Phonemes}
			w.size = utf8.RuneCountInString(w.text) + 1
			all = append(all, w)
			open = ""
		case s.Mark == '(' || s.Mark == '“':
			open += string(s.Mark)
		case len(all) > 0:
			w := all[len(all)-1]
			w.text += string(s.Mark)
			w.size++
			w.after = max(w.after, strengthOf(s.Mark))
		}
	}
	return all
}

// divide cuts speech into pieces.
func divide(sounds []pronounce.Sound) []piece {
	var pieces []piece
	for rest := words(sounds); len(rest) > 0; {
		n := cut(rest, len(pieces))
		text, spans, at := make([]string, n), make([]span, n), 0
		for i, w := range rest[:n] {
			text[i] = w.text
			spans[i] = span{word: w.word, from: at + w.open, to: at + w.open + w.sound}
			at += w.size // the space after it too
		}
		pieces = append(pieces, piece{phonemes: strings.Join(text, " "), pause: pauses[rest[n-1].after], words: spans})
		rest = rest[n:]
	}
	return pieces
}

// cut is how many of the words to take for piece number nth.
func cut(rest []*word, nth int) int {
	limit := longest
	if nth < len(limits) {
		limit = limits[nth]
	}
	fits := fitting(rest, limit)
	from := limit / 3
	if nth == 0 {
		from = 0
		if n := soonest(rest[:fits]); n > 0 {
			return n
		}
	}
	if fits == len(rest) {
		return fits
	}
	// As late as it can be, but not so early for a better place that little is
	// left of the piece.
	for s := sentence; s > gap; s-- {
		if n := latest(rest[:fits], s, from); n > 0 {
			return n
		}
	}
	if length(rest[:fits]) <= limit && length(rest[fits:]) < least {
		return len(rest)
	}
	return fits
}

// fitting is how many of the words are within limit, and at least one.
func fitting(of []*word, limit int) int {
	size := 0
	for i, w := range of {
		if size += w.size; size > limit && i > 0 {
			return i
		}
	}
	return len(of)
}

// soonest is how many of the words there are up to the first good place to end
// a first piece at, or 0.
func soonest(of []*word) int {
	size := 0
	for i, w := range of {
		if size += w.size; w.after > gap && size >= least {
			return i + 1
		}
	}
	return 0
}

// latest is how many of the words there are up to the last place of strength s
// that has at least a size of from before it, or 0.
func latest(of []*word, s strength, from int) int {
	size, n := 0, 0
	for i, w := range of {
		if size += w.size; w.after == s && size >= from {
			n = i + 1
		}
	}
	return n
}

func length(of []*word) int {
	size := 0
	for _, w := range of {
		size += w.size
	}
	return size
}
