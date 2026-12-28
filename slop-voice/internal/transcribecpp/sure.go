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

// sureness is how a model's p becomes a confidence from 0 to 1, or nil if it can't.
func sureness(arch, variant string) func(p float64) float64 {
	if arch != parakeet {
		return func(p float64) float64 { return p }
	}
	if n := choices[variant]; n > 0 {
		return spread(n)
	}
	return nil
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
func (a *answer) transcription(sure func(p float64) float64) *provider.Transcription {
	said := &provider.Transcription{Text: content.NewText(strings.TrimSpace(a.text))}
	confidence := a.confidence(sure)
	if confidence == nil {
		return said
	}
	said.Words = []provider.Word{}
	for i, w := range a.words {
		if plain := strings.TrimSpace(w); plain != "" {
			said.Words = append(said.Words, provider.Word{Text: content.NewText(plain), Confidence: confidence[i]})
		}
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
