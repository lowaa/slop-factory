package doubt_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/doubt"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

// said is a transcription, in which a word with a ? was heard badly.
func said(text string) *provider.Transcription {
	t := &provider.Transcription{Text: content.NewText(strings.ReplaceAll(text, "?", "")), Words: []provider.Word{}}
	for _, w := range strings.Fields(text) {
		word, unclear := strings.CutSuffix(w, "?")
		confidence := 0.95
		if unclear {
			confidence = 0.4
		}
		t.Words = append(t.Words, provider.Word{Text: content.NewText(word), Confidence: confidence})
	}
	return t
}

func find(t *provider.Transcription) []string {
	var all []string
	for _, d := range doubt.Find(t) {
		all = append(all, fmt.Sprint(map[doubt.Reason]string{doubt.Unclear: "unclear ", doubt.Corrected: "corrected ", doubt.Critical: "critical "}[d.Reason], d.Words.Reveal()))
	}
	return all
}

func TestFind(t *testing.T) {
	t.Parallel()
	for text, want := range map[string][]string{
		// The engine was sure, but it may still be wrong.
		"Merge ticket 234.":                             {"critical 234"},
		"Ticket 234 is done, so close it":               {"critical 234"},
		"Merge? ticket 234.":                            {"unclear Merge", "critical 234"},
		"Merge tickets 12, 13 and 14? now":              {"critical 12", "critical 13", "unclear 14"},
		"Delete the branch in 10 minutes":               nil,
		"Merge it":                                      nil,
		"What does ticket 234 say":                      nil,
		"What does ticket 234? say":                     {"unclear 234"},
		"Look at PR number 12? and 14? today":           {"unclear 12", "unclear 14"},
		"Is #57? done":                                  {"unclear #57"},
		"ticket two? hundred and five":                  {"unclear two hundred"},
		"ticket twenty-one? please":                     {"unclear twenty-one"},
		"It took 40? minutes":                           nil,
		"I closely? followed the merger?":               nil,
		"The ticket about slow? tests has 12? comments": nil,
		"Ticket 234, no, 243.":                          {"corrected 243"},
		"Close ticket 15? sorry 50":                     {"corrected 50"},
		"ticket forty no wait I mean fourteen":          {"corrected fourteen"},
		"tickets 12, 13 and 14":                         nil,
		"There are 3 tickets, and no more than 5":       nil,
		"Cancel? it, and delete? the branch":            {"unclear Cancel", "unclear delete"},
		// What whisper.cpp made of "Merge ticket 234, no, 235", and of 234 alone.
		"Merge ticket 230, 4-no 235.":   {"unclear 230", "corrected 235"},
		"merge-ticket 230, 4-no 235.":   {"unclear 230", "corrected 235"},
		"Merge ticket 230. 4 No 235.":   {"unclear 230", "corrected 235"},
		"merge ticket 230. Four,":       {"unclear 230", "unclear Four"},
		"Look at tickets 230. 4 today":  {"unclear 230", "unclear 4"},
		"See #12, #13":                  nil,
		"Look at go-server-kit? please": nil,
		"Yes.":                          nil,
		"Yes?":                          {"unclear Yes"},
		"Yes, send it?":                 {"unclear Yes send it"},
		"Yes? the tests pass":           nil,
		"":                              nil,
		"... - ,":                       nil,
	} {
		assert.Equal(t, want, find(said(text)), text)
	}
}

func TestAnEngineThatDoesntSayHowSureItIsIsNotSure(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []string{"unclear Approve", "unclear 9"}, find(&provider.Transcription{Text: content.NewText("Approve ticket 9, it took 3 days.")}))
	assert.Nil(t, find(&provider.Transcription{Text: content.NewText("Yes.")}), "or no yes would ever count")
}

func TestAWordAloneMayBeSureEnoughToAnswer(t *testing.T) {
	t.Parallel()
	send := func(confidence, alone float64) *provider.Transcription {
		return &provider.Transcription{Text: content.NewText("Send."), Alone: alone, Words: []provider.Word{{Text: content.NewText("Send."), Confidence: confidence}}}
	}
	assert.True(t, doubt.Answers(send(0.25, 0.6)))
	assert.False(t, doubt.Answers(send(0.24, 0.59)))
	assert.False(t, doubt.Answers(send(0.79, 0)), "a model with no scale for it")
	assert.Len(t, doubt.Find(send(0.25, 0.6)), 1, "it is unclear all the same")
}
