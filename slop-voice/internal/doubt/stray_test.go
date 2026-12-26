package doubt_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/doubt"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

func TestStray(t *testing.T) {
	t.Parallel()
	const none = doubt.Reason(0)
	vocabulary := []content.Text{content.NewText("ONNX Runtime"), content.NewText("whisper.cpp"), content.NewText("go-server-kit"), content.NewText("Playwright")}
	for _, c := range []struct {
		text        string
		ms          int
		alone, held doubt.Reason // an open microphone's, and a held button's
	}{
		{"Merge it.", 576, none, none},
		{"Do it.", 416, none, none},
		{"The best.", 288, doubt.Brief, none},
		// "Stop", as it may be heard.
		{"Start.", 608, doubt.Brief, none},
		{"Start.", 736, none, none},
		{"Why why why?", 544, doubt.Brief, none},
		{"Stop.", 288, none, none},
		{"No, no!", 288, none, none},
		{"Go.", 288, none, none},
		{"Yes.", 160, doubt.Brief, none},
		{"Yes?", 480, none, none}, // unclear, but no more than most
		{"Thank you.", 992, doubt.MadeUp, doubt.MadeUp},
		{"Thank you. Bye. Bye.", 3000, doubt.MadeUp, doubt.MadeUp},
		{"I’ll see you next time!", 700, doubt.MadeUp, doubt.MadeUp},
		{"Thank you, now merge it.", 1500, none, none},
		{"Your turn", 800, none, none},
		{"Playwright.", 900, doubt.MadeUp, doubt.MadeUp},
		{"cpp, go-server-kit, Playwright.com", 2000, doubt.MadeUp, doubt.MadeUp},
		{"Run Playwright", 900, none, none},
		{"Stop. Cancel. Be quiet.", 900, doubt.MadeUp, doubt.MadeUp},
		{"Be quiet. Stop.", 900, doubt.MadeUp, doubt.MadeUp},
		{"Stop, stop.", 900, none, none},
		{"Be quiet.", 700, none, none},
		{"Stop the build.", 900, none, none},
		{"Cancel, stopping", 900, none, none},
		{"...", 160, none, none}, // nothing to send
		{"", 0, none, none},
	} {
		heard := said(c.text)
		heard.Vocabulary, heard.Orders = vocabulary, []string{"Stop", "Cancel", "Be quiet"}
		speech := time.Duration(c.ms) * time.Millisecond
		assert.Equal(t, c.alone, doubt.Stray(heard, speech, true), "%q in %d ms, hands-free", c.text, c.ms)
		assert.Equal(t, c.held, doubt.Stray(heard, speech, false), "%q in %d ms, push-to-talk", c.text, c.ms)
	}
}

func TestAGuessedAnswerIsStray(t *testing.T) {
	t.Parallel()
	guessed := &provider.Transcription{Text: content.NewText("Yes."), Words: []provider.Word{{Text: content.NewText("Yes."), Confidence: 0.2}}}
	assert.Equal(t, doubt.Brief, doubt.Stray(guessed, time.Second, true))
	assert.Zero(t, doubt.Stray(guessed, time.Second, false))
	// An engine that never says how sure it is.
	guessed.Words = nil
	assert.Zero(t, doubt.Stray(guessed, time.Second, true))
}

func TestAnOrderToBeSilent(t *testing.T) {
	t.Parallel()
	said := func(text string) *provider.Transcription { return &provider.Transcription{Text: content.NewText(text)} }
	for _, text := range []string{"Stop.", "stop!", "Please stop.", "Cancel.", "Be quiet.", "Stop talking.", "Shush"} {
		assert.True(t, doubt.IsSilence(said(text)), text)
	}
	for _, text := range []string{"", "Please.", "Start.", "Stop the build.", "Cancel the turn.", "Stop, stop.", "Quiet be."} {
		assert.False(t, doubt.IsSilence(said(text)), text)
	}
	for aloud, want := range map[string]struct{ stop, stopIt, quiet bool }{
		"I'll stop the server.":              {stop: true},
		"I'll stop the server and check it.": {stop: true, stopIt: true},
		"It stopped by itself.":              {stop: true, stopIt: true},
		"On top of that, it's quiet.":        {stop: true, stopIt: true, quiet: true},
		"The build is green.":                {},
		"":                                   {},
	} {
		assert.Equal(t, want.stop, doubt.Echoes(said("Stop."), content.NewText(aloud)), aloud)
		assert.Equal(t, want.stopIt, doubt.Echoes(said("Stop it."), content.NewText(aloud)), aloud)
		assert.Equal(t, want.quiet, doubt.Echoes(said("Quiet!"), content.NewText(aloud)), aloud)
	}
}
