package voiceapi

import (
	"math"
	"strings"
	"time"

	pb "github.com/lowaa/slop-factory/slop-voice/api/gen/slopvoice/v1"
	"github.com/lowaa/slop-factory/slop-voice/internal/doubt"
	"github.com/lowaa/slop-factory/slop-voice/internal/listening"
	"github.com/lowaa/slop-factory/slop-voice/internal/metrics"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

var (
	modes = map[pb.Mode]listening.Mode{
		pb.Mode_MODE_PUSH_TO_TALK: listening.PushToTalk,
		pb.Mode_MODE_HANDS_FREE:   listening.HandsFree,
		pb.Mode_MODE_DICTATION:    listening.Dictation,
	}
	doubtReasons = map[doubt.Reason]pb.DoubtReason{
		doubt.Unclear:   pb.DoubtReason_DOUBT_REASON_UNCLEAR,
		doubt.Corrected: pb.DoubtReason_DOUBT_REASON_CORRECTED,
		doubt.Critical:  pb.DoubtReason_DOUBT_REASON_CRITICAL,
		doubt.Brief:     pb.DoubtReason_DOUBT_REASON_BRIEF,
		doubt.MadeUp:    pb.DoubtReason_DOUBT_REASON_MADE_UP,
	}
)

// strays are for the log and the metrics.
var strays = map[doubt.Reason]metrics.Stray{0: "none", doubt.Brief: metrics.Brief, doubt.MadeUp: metrics.MadeUp}

// heard tells the client what the listener hears.
type heard struct {
	c         *conversation
	dictation bool
	input     metrics.Input
	// The listener's own goroutine alone uses the rest.
	confirmed int64
	ended     map[int64]time.Time // the turns with no transcript yet
}

// Heard implements listening.Events, as do the rest.
func (h *heard) Heard(samples int64, all bool) {
	if samples == h.confirmed || (!all && samples-h.confirmed < confirmEvery) {
		return
	}
	h.confirmed = samples
	h.c.send(&pb.ConverseResponse{Kind: &pb.ConverseResponse_InputProgress{InputProgress: &pb.InputProgress{ReceivedSamples: samples}}})
}

func (h *heard) SpeechStarted(utterance int64) {
	h.c.interruptions.started(utterance)
	if !h.dictation {
		h.c.warm()
	}
	h.c.send(&pb.ConverseResponse{Kind: &pb.ConverseResponse_SpeechStarted{SpeechStarted: &pb.SpeechStarted{Utterance: utterance}}})
}

func (h *heard) TurnEnded(utterance, lastSpeech int64, since time.Duration) {
	ended := &pb.TurnEnded{Utterance: utterance}
	if !h.dictation {
		h.ended[utterance] = time.Now()
		h.c.warm() // push-to-talk has no SpeechStarted
	}
	if lastSpeech >= 0 {
		h.c.metrics.TurnDetected(h.input, since)
		ended.LastSpeechSample = &lastSpeech
	}
	h.c.send(&pb.ConverseResponse{Kind: &pb.ConverseResponse_TurnEnded{TurnEnded: ended}})
}

func (h *heard) Transcribed(utterance int64, said *provider.Transcription, sound *listening.Sound) {
	h.written(utterance, said)
	res := &pb.Transcript{Utterance: utterance, Text: valid(said.Text.Reveal()), Final: true}
	speech := time.Duration(0)
	if sound != nil {
		speech = sound.Speech
		ms, level := int32(speech.Milliseconds()), float32(sound.Level) // #nosec G115 -- an utterance lasts minutes at most
		res.SpeechMs, res.LevelDb = &ms, &level
		h.c.metrics.SpeechHeard(h.input, speech)
	}
	if !h.dictation {
		stray := doubt.Stray(said, speech, h.input == metrics.HandsFree)
		if stray != 0 {
			h.c.metrics.Strayed(h.input, strays[stray])
			res.Doubts = append(res.Doubts, &pb.Doubt{Words: res.GetText(), Reason: doubtReasons[stray]})
		}
		res.SureToAnswer = doubt.Answers(said)
		if sound != nil {
			// All there is to go by when somebody asks where words came from.
			h.c.log.Info("an utterance was written down", "input", h.input, "speech", speech, "level_db", math.Round(sound.Level), "doubt", strays[stray])
		}
		for _, d := range doubt.Find(said) {
			res.Doubts = append(res.Doubts, &pb.Doubt{Words: valid(d.Words.Reveal()), Reason: doubtReasons[d.Reason]})
		}
	}
	h.c.send(&pb.ConverseResponse{Kind: &pb.ConverseResponse_Transcript{Transcript: res}})
}

// written counts a transcript. One with no words is no measure of how long
// writing down takes, and begins no turn.
func (h *heard) written(utterance int64, said *provider.Transcription) {
	ended, timed := h.ended[utterance]
	delete(h.ended, utterance)
	if strings.TrimSpace(said.Text.Reveal()) == "" {
		h.c.metrics.Utterance(h.input, metrics.NothingHeard)
		return
	}
	h.c.metrics.Utterance(h.input, metrics.Transcribed)
	if timed {
		h.c.metrics.TranscriptReady(h.input, time.Since(ended))
		h.c.api.owe()
	}
}

// valid is s fit for a message: a provider's bad UTF-8 would fail the whole
// stream.
func valid(s string) string { return strings.ToValidUTF8(s, "\uFFFD") }

// Undetected needs no message: the utterance goes on.
func (h *heard) Undetected(err error) { h.c.failed(metrics.Listening, err) }

func (h *heard) Failed(utterance int64, err error) {
	delete(h.ended, utterance)
	h.c.failed(metrics.Listening, err)
	if utterance != 0 {
		h.c.metrics.Utterance(h.input, metrics.Unheard)
	}
	h.c.send(&pb.ConverseResponse{Kind: &pb.ConverseResponse_InputFailed{InputFailed: &pb.InputFailed{Utterance: utterance, Reason: reasonOf(err)}}})
}

func (h *heard) Discarded(utterance int64) {
	delete(h.ended, utterance)
	if utterance != 0 {
		h.c.metrics.Utterance(h.input, metrics.Discarded)
	}
	h.c.send(&pb.ConverseResponse{Kind: &pb.ConverseResponse_InputDiscarded{InputDiscarded: &pb.InputDiscarded{Utterance: utterance}}})
}

func (h *heard) Settled() { h.c.settle() }
