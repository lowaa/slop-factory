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
var limits = []int{20, 60}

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
			w := &word{text: open + s.Phonemes}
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
		text := make([]string, n)
		for i, w := range rest[:n] {
			text[i] = w.text
		}
		pieces = append(pieces, piece{phonemes: strings.Join(text, " "), pause: pauses[rest[n-1].after]})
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
	var best [kinds]int
	size := 0
	for i, w := range rest {
		if size += w.size; size > limit && i > 0 {
			break
		}
		// The first piece ends as soon as it can, and others late, but not so
		// early for a better place that little is left of them.
		switch {
		case nth == 0 && w.after > gap && size >= least:
			return i + 1
		case nth == 0 || size >= limit/3 || w.after == gap:
			best[w.after] = i + 1
		}
		if i == len(rest)-1 {
			return len(rest)
		}
	}
	for s := sentence; s > gap; s-- {
		if best[s] > 0 {
			return best[s]
		}
	}
	n := max(best[gap], 1)
	taken, left := 0, 0
	for i, w := range rest {
		if i < n {
			taken += w.size
		} else {
			left += w.size
		}
	}
	if left < least && taken <= limit {
		return len(rest)
	}
	return n
}
