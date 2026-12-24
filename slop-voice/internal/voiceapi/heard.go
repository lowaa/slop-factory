package voiceapi

import (
	"strings"

	pb "github.com/lowaa/slop-factory/slop-voice/api/gen/slopvoice/v1"
	"github.com/lowaa/slop-factory/slop-voice/internal/doubt"
	"github.com/lowaa/slop-factory/slop-voice/internal/listening"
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
	}
)

// heard tells the client what the listener hears.
type heard struct {
	c         *conversation
	dictation bool
	confirmed int64 // the listener's own goroutine alone uses it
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
	h.c.send(&pb.ConverseResponse{Kind: &pb.ConverseResponse_SpeechStarted{SpeechStarted: &pb.SpeechStarted{Utterance: utterance}}})
}

func (h *heard) TurnEnded(utterance, lastSpeech int64) {
	ended := &pb.TurnEnded{Utterance: utterance}
	if lastSpeech >= 0 {
		ended.LastSpeechSample = &lastSpeech
	}
	h.c.send(&pb.ConverseResponse{Kind: &pb.ConverseResponse_TurnEnded{TurnEnded: ended}})
}

func (h *heard) Transcribed(utterance int64, said *provider.Transcription) {
	res := &pb.Transcript{Utterance: utterance, Text: valid(said.Text.Reveal()), Final: true}
	if !h.dictation {
		for _, d := range doubt.Find(said) {
			res.Doubts = append(res.Doubts, &pb.Doubt{Words: valid(d.Words.Reveal()), Reason: doubtReasons[d.Reason]})
		}
	}
	h.c.send(&pb.ConverseResponse{Kind: &pb.ConverseResponse_Transcript{Transcript: res}})
}

// valid is s fit for a message: a provider's bad UTF-8 would fail the whole
// stream.
func valid(s string) string { return strings.ToValidUTF8(s, "\uFFFD") }

func (h *heard) Failed(utterance int64, err error) {
	h.c.send(&pb.ConverseResponse{Kind: &pb.ConverseResponse_InputFailed{InputFailed: &pb.InputFailed{Utterance: utterance, Reason: reasonOf(err)}}})
}

func (h *heard) Discarded(utterance int64) {
	h.c.send(&pb.ConverseResponse{Kind: &pb.ConverseResponse_InputDiscarded{InputDiscarded: &pb.InputDiscarded{Utterance: utterance}}})
}

func (h *heard) Settled() { h.c.settle() }
