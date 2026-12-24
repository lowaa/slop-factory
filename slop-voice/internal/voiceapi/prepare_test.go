package voiceapi

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/lowaa/slop-factory/slop-voice/api/gen/slopvoice/v1"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/speakable"
	"github.com/lowaa/slop-factory/slop-voice/internal/summary"
)

// scriptedSpeech answers with what it is given, and keeps what it was asked.
type scriptedSpeech struct {
	speech *summary.Speech
	asked  *summary.Source
	set    *provider.Set
}

func (s *scriptedSpeech) Prepare(_ context.Context, set *provider.Set, src *summary.Source) (*summary.Speech, error) {
	s.asked, s.set = src, set
	return s.speech, nil
}

func TestThePageHearsWhatKindOfThingComes(t *testing.T) {
	t.Parallel()
	bubble(t, "before the audio", func(t *testing.T, k *talk) {
		k.prepare = &scriptedSpeech{speech: &summary.Speech{Class: speakable.Failure, Text: content.NewText("It failed."), Fallback: provider.ReasonTimeout}}
		k.engine.synthesise = func(ctx context.Context, s *provider.Speech, out provider.Sink) error {
			assert.Equal(t, "It failed.", s.Text.Reveal())
			// Waits for it, as it is sent by another goroutine. No audio comes until it does.
			got := <-k.prepared
			assert.Equal(t, "a", got.GetPlaybackId())
			assert.Equal(t, pb.SpeechClass_SPEECH_CLASS_FAILURE, got.GetSpeechClass())
			assert.Equal(t, "timeout", got.GetFallback())
			return out.Write(ctx, seconds(1))
		}
		k.started()
		k.send(speak("a", "x"))
		require.NotNil(t, k.next().GetSpeechAudio())
	})
	bubble(t, "and nothing is said when there is nothing to say", func(t *testing.T, k *talk) {
		k.prepare = &scriptedSpeech{speech: &summary.Speech{Class: speakable.None}}
		k.engine.synthesise = func(context.Context, *provider.Speech, provider.Sink) error {
			assert.Fail(t, "asked to say nothing")
			return nil
		}
		k.started()
		k.send(speak("a", "x"))
		assert.Equal(t, pb.PlaybackEndReason_PLAYBACK_END_REASON_FINISHED, k.next().GetPlaybackEnded().GetReason())
		assert.Equal(t, pb.SpeechClass_SPEECH_CLASS_NONE, (<-k.prepared).GetSpeechClass())
	})
}

func TestOneSetPreparesAndSpeaks(t *testing.T) {
	t.Parallel()
	bubble(t, "as a reload may come between", func(t *testing.T, k *talk) {
		s := &scriptedSpeech{speech: &summary.Speech{Class: speakable.Reply, Text: content.NewText("x")}}
		k.prepare = s
		k.started()
		k.send(speak("a", "x"))
		require.NotNil(t, k.next().GetSpeechAudio())
		assert.Same(t, k.voice.set, s.set)
	})
	bubble(t, "and none does before the providers are loaded", func(t *testing.T, k *talk) {
		k.voice.err = provider.ErrNoProfile
		k.started()
		k.send(speak("a", "x"))
		assert.Equal(t, "unconfigured", k.next().GetPlaybackEnded().GetFailure())
	})
}

func TestWhatThePageAsksFor(t *testing.T) {
	t.Parallel()
	text := content.NewText("x")
	got := sourceOf(&pb.Speak{Source: &pb.Speak_Progress{Progress: &pb.ProgressSource{Text: "x", NoMilestone: true}}, Consents: []string{"summary>h"}, Options: &pb.SpeechOptions{
		Preset: pb.SpeechPreset_SPEECH_PRESET_PAIR_PROGRAMMER, Verbosity: pb.SpeechVerbosity_SPEECH_VERBOSITY_DETAILED,
		Tone: pb.SpeechTone_SPEECH_TONE_FRIENDLY, Code: pb.SpeechCode_SPEECH_CODE_DESCRIBED, Names: []string{"Drover"}, MoreDetail: true,
	}})
	assert.Equal(t, &summary.Source{Kind: summary.Progress, Text: text, Options: &summary.Options{
		Preset: summary.PairProgrammer, Verbosity: summary.Detailed, Tone: summary.Friendly, Code: summary.Described,
		Names: []content.Text{content.NewText("Drover")}, MoreDetail: true,
	}, NoMilestone: true, Consents: []string{"summary>h"}}, got)
	assert.Equal(t, &summary.Source{Kind: summary.Approval, Text: text, Options: &summary.Options{}},
		sourceOf(&pb.Speak{Source: &pb.Speak_Approval{Approval: &pb.ApprovalSource{Text: "x"}}}))
	assert.Equal(t, &summary.Source{Kind: summary.Announcement, Text: text, Options: &summary.Options{}},
		sourceOf(&pb.Speak{Source: &pb.Speak_Announcement{Announcement: &pb.AnnouncementSource{Text: "x"}}}))
	assert.Equal(t, summary.Reply, sourceOf(speak("a", "x").GetSpeak()).Kind)
	assert.Nil(t, sourceOf(&pb.Speak{}))

	// Each value of the schema has its meaning, and one it lacks has none.
	for n := range pb.SpeechPreset_name {
		assert.NotEqual(t, summary.Preset(unknown), option(presets, pb.SpeechPreset(n)))
	}
	for n := range pb.SpeechVerbosity_name {
		assert.NotEqual(t, summary.Verbosity(unknown), option(verbosities, pb.SpeechVerbosity(n)))
	}
	for n := range pb.SpeechTone_name {
		assert.NotEqual(t, summary.Tone(unknown), option(tones, pb.SpeechTone(n)))
	}
	for n := range pb.SpeechCode_name {
		assert.NotEqual(t, summary.Code(unknown), option(codes, pb.SpeechCode(n)))
	}
	assert.Equal(t, summary.Preset(unknown), option(presets, 99))
	assert.Len(t, classes, len(pb.SpeechClass_name)-1)
}
