package whisper

import (
	"strings"
	"unicode"

	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

// answer is the server's verbose_json. What it calls words are tokens, which
// can be parts of one.
type answer struct {
	Text     *string `json:"text"`
	Segments []struct {
		Text  string `json:"text"`
		Words []struct {
			Word        string  `json:"word"`
			Probability float64 `json:"probability"`
		} `json:"words"`
	} `json:"segments"`
}

func (a *answer) transcription() *provider.Transcription {
	var text strings.Builder
	words := []word{}
	for _, s := range a.Segments {
		text.WriteString(s.Text)
		for i, t := range s.Words {
			if i == 0 || strings.HasPrefix(t.Word, " ") || len(words) == 0 {
				words = append(words, word{confidence: 1})
			}
			words[len(words)-1].add(t.Word, t.Probability)
		}
	}
	said := &provider.Transcription{Text: content.NewText(strings.TrimSpace(text.String())), Words: []provider.Word{}}
	for _, w := range words {
		if plain := strings.TrimSpace(w.text); plain != "" {
			said.Words = append(said.Words, provider.Word{Text: content.NewText(plain), Confidence: w.confidence})
		}
	}
	return said
}

type word struct {
	text       string
	confidence float64
}

// add takes the word's next token. The word is as sure as the least sure of
// them, but for punctuation, which isn't heard.
func (w *word) add(token string, probability float64) {
	w.text += token
	if strings.ContainsFunc(token, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) {
		w.confidence = min(w.confidence, probability)
	}
}
