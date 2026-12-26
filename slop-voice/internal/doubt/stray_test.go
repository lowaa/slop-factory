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
	is := func(text string, sure float64, aloud ...string) bool {
		said := &provider.Transcription{Text: content.NewText(text), Words: []provider.Word{{Text: content.NewText(text), Confidence: sure}}}
		var read []content.Text
		for _, a := range aloud {
			read = append(read, content.NewText(a))
		}
		why, _ := doubt.NotSilence(said, read, false)
		return why == ""
	}
	for _, text := range []string{"Stop.", "stop!", "Please stop.", "Cancel.", "Be quiet.", "Stop talking.", "Shush"} {
		assert.True(t, is(text, 0.9), text)
		assert.False(t, is(text, 0.5), text)
	}
	for _, text := range []string{"", "Please.", "Start.", "Stop the build.", "Cancel the turn.", "Stop, stop.", "Quiet be."} {
		assert.False(t, is(text, 0.9), text)
	}
	why, _ := doubt.NotSilence(&provider.Transcription{Text: content.NewText("Stop.")}, nil, false)
	assert.Empty(t, why, "from an engine that never says how sure it is")
	unsure := &provider.Transcription{Text: content.NewText("Stop."), Words: []provider.Word{{Text: content.NewText("Stop."), Confidence: 0.4}}}
	for aloud, want := range map[string]string{"The build is green.": "not sure", "I'll stop the server.": "in the reply"} {
		why, sure := doubt.NotSilence(unsure, []content.Text{content.NewText(aloud)}, false)
		assert.Equal(t, want, why)
		assert.InDelta(t, 0.4, sure, 0)
	}
	why, _ = doubt.NotSilence(unsure, []content.Text{content.NewText("The build is green.")}, true)
	assert.Empty(t, why, "it needn't be as sure over a reply that comes back clean")
	why, _ = doubt.NotSilence(unsure, []content.Text{content.NewText("I'll stop the server.")}, true)
	assert.Equal(t, "in the reply", why)
	unsure.Words[0].Confidence = 0.2
	why, _ = doubt.NotSilence(unsure, nil, true)
	assert.Equal(t, "not sure", why)
	why, _ = doubt.NotSilence(&provider.Transcription{Text: content.NewText("Top.")}, nil, true)
	assert.Equal(t, "other words", why)
	for aloud, want := range map[string]struct{ stop, stopIt, quiet bool }{
		"I'll stop the server.":              {false, true, true},
		"I'll stop the server and check it.": {false, false, true},
		"It stopped by itself.":              {false, false, true},
		"I started the tests.":               {false, true, true},
		"On top of that, it's quiet.":        {false, false, false},
		"The build is green.":                {true, true, true},
		"":                                   {true, true, true},
	} {
		assert.Equal(t, want.stop, is("Stop.", 0.9, "Hello.", aloud), aloud)
		assert.Equal(t, want.stopIt, is("Stop it.", 0.9, "Hello.", aloud), aloud)
		assert.Equal(t, want.quiet, is("Quiet!", 0.9, "Hello.", aloud), aloud)
	}
}
