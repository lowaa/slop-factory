package kokoro

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-voice/internal/pronounce"
)

// sounds reads words and marks apart by spaces.
func sounds(text string) []pronounce.Sound {
	var all []pronounce.Sound
	for w := range strings.FieldsSeq(text) {
		if r, n := utf8.DecodeRuneInString(w); n == len(w) && strings.ContainsRune(".,!?;:—()“”", r) {
			all = append(all, pronounce.Sound{Mark: r})
			continue
		}
		all = append(all, pronounce.Sound{Phonemes: w})
	}
	return all
}

func divided(text string) []string {
	var all []string
	for _, p := range divide(sounds(text)) {
		all = append(all, p.phonemes)
	}
	return all
}

func TestDivide(t *testing.T) {
	long := strings.TrimSpace(strings.Repeat("abcdefghi ", 60)) // ten each, with the space
	assert.Empty(t, divided(""))
	assert.Empty(t, divided(". ,"), "marks alone")
	assert.Equal(t, []string{"a “b (c) d”."}, divided("a “ b ( c ) d ” ."))
	assert.Equal(t, []string{"first part,", "second part. third part"}, divided("first part , second part . third part"))
	assert.Equal(t, []string{"no, not that,", "yes"}, divided("no , not that , yes"), "a first piece isn't too short")

	assert.Equal(t, []string{"aaaaaaa bbbbbbb ccccccc"}, divided("aaaaaaa bbbbbbb ccccccc"), "a short word isn't left on its own")
	assert.Equal(t, []string{"aaaaaaa bbbbbbb", "ccccccccc"}, divided("aaaaaaa bbbbbbb ccccccccc"))

	pieces := divided(long)
	sizes := make([]int, len(pieces))
	for i, p := range pieces {
		sizes[i] = len(strings.Fields(p))
	}
	assert.Equal(t, []int{2, 6, 18, 18, 16}, sizes, "soon at first, and then in longer pieces")
	assert.Equal(t, long, strings.Join(pieces, " "))

	assert.Equal(t, []string{"start here now,", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa bbbbb.", "ccccccccccccccccccccccccccccccccc, dddddddddddddddddd"},
		divided("start here now , aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa bbbbb . ccccccccccccccccccccccccccccccccc , dddddddddddddddddd"),
		"at the end of a sentence rather than at a comma")
	giant := strings.Repeat("x", 600)
	assert.Equal(t, []string{giant, "y"}, divided(giant+" y"))
}

func TestPausesAsTheMarksSay(t *testing.T) {
	p := divide(sounds("first part , second part ."))
	assert.Equal(t, pauses[phrase], p[0].pause)
	assert.Equal(t, pauses[sentence], p[1].pause)
	assert.Equal(t, pauses[gap], divide(sounds("a b"))[0].pause)
}
