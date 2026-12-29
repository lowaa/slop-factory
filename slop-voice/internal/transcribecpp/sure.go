package transcribecpp

import (
	"math"
	"strings"
	"unicode"

	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

// parakeet is an architecture whose p isn't a probability: see spread.
const parakeet = "parakeet"

// choices is how many tokens a variant of Parakeet chooses from, its blank included.
// The engine doesn't tell.
var choices = map[string]float64{"tdt-0.6b-ultra": 8193}

// alone is a scale for how sure a variant is of a word said alone: what it says, and what
// that is worth beside the limits in package doubt. accuracy/README.md says how each was
// chosen.
var alone = map[string][]point{"tdt-0.6b-ultra": {{0, 0}, {0.25, 0.6}, {0.5, 0.9}, {1, 1}}}

type point struct{ says, worth float64 }

// scaled is what says is worth, on the lines between points, which go from 0 to 1.
func scaled(points []point, says float64) float64 {
	for i, to := range points {
		if i > 0 && says <= to.says {
			from := points[i-1]
			return from.worth + (to.worth-from.worth)*(says-from.says)/(to.says-from.says)
		}
	}
	return says
}

// sureness is how to read what a model says of how sure it is.
type sureness struct {
	// of is how its p becomes a confidence from 0 to 1, or nil if it can't.
	of func(p float64) float64
	// alone is for the confidence of a word that is all there is, if that needs a scale.
	alone []point
}

func surenessOf(arch, variant string) *sureness {
	if arch != parakeet {
		return &sureness{of: func(p float64) float64 { return p }}
	}
	if n := choices[variant]; n > 0 {
		return &sureness{of: spread(n), alone: alone[variant]}
	}
	return &sureness{}
}

// spread is for a p of 1 - H/log(n), H being the entropy of what the model made of all n
// tokens. That is 0.92 for two that are as likely as each other, so no limit meant for a
// probability would ever doubt it. This is 1 over how many equally likely tokens would be
// as uncertain: 0.5 for those two. Words with it are right as often as Whisper's of the
// same probability (accuracy/README.md).
func spread(n float64) func(p float64) float64 {
	return func(p float64) float64 { return min(1, math.Pow(n, p-1)) }
}

// transcription is a with how sure each word is, or without words, which says that nobody
// knows.
func (a *answer) transcription(sure *sureness) *provider.Transcription {
	said := &provider.Transcription{Text: content.NewText(strings.TrimSpace(a.text))}
	confidence := a.confidence(sure.of)
	if confidence == nil {
		return said
	}
	said.Words = []provider.Word{}
	for i, w := range a.words {
		if plain := strings.TrimSpace(w); plain != "" {
			said.Words = append(said.Words, provider.Word{Text: content.NewText(plain), Confidence: confidence[i]})
		}
	}
	if len(said.Words) == 1 && sure.alone != nil {
		said.Alone = scaled(sure.alone, said.Words[0].Confidence)
	}
	return said
}

// confidence is each word's, or nil if it can't be told. A word is as sure as the least
// sure of its tokens, but for punctuation, which isn't heard.
func (a *answer) confidence(sure func(p float64) float64) []float64 {
	if sure == nil || (a.text != "" && len(a.tokens) == 0) {
		return nil
	}
	confidence := make([]float64, len(a.words))
	for i := range confidence {
		confidence[i] = 1
	}
	for _, t := range a.tokens {
		if t.word < 0 || t.word >= len(confidence) || math.IsNaN(t.p) {
			return nil
		}
		if strings.ContainsFunc(t.text, heard) {
			confidence[t.word] = min(confidence[t.word], max(0, sure(t.p)))
		}
	}
	return confidence
}

func heard(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
