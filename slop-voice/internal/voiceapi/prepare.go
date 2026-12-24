package voiceapi

import (
	"context"

	pb "github.com/lowaa/slop-factory/slop-voice/api/gen/slopvoice/v1"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/speakable"
	"github.com/lowaa/slop-factory/slop-voice/internal/summary"
)

// Preparer turns a source into the words to synthesise, or refuses. It is
// where a reply is shortened and anything that mustn't be said is left out.
// The real one is a *summary.Speaker. It uses set, which the caller holds.
type Preparer interface {
	Prepare(ctx context.Context, set *provider.Set, s *summary.Source) (*summary.Speech, error)
}

// unknown is no option, so that a page newer than the server is told so.
const unknown = "unknown"

var (
	presets = map[pb.SpeechPreset]summary.Preset{
		pb.SpeechPreset_SPEECH_PRESET_UNSPECIFIED: "", pb.SpeechPreset_SPEECH_PRESET_CONCISE: summary.Concise,
		pb.SpeechPreset_SPEECH_PRESET_COACH: summary.Coach, pb.SpeechPreset_SPEECH_PRESET_PAIR_PROGRAMMER: summary.PairProgrammer,
		pb.SpeechPreset_SPEECH_PRESET_STATUS_ONLY: summary.StatusOnly,
	}
	verbosities = map[pb.SpeechVerbosity]summary.Verbosity{
		pb.SpeechVerbosity_SPEECH_VERBOSITY_UNSPECIFIED: "", pb.SpeechVerbosity_SPEECH_VERBOSITY_BRIEF: summary.Brief,
		pb.SpeechVerbosity_SPEECH_VERBOSITY_NORMAL: summary.Normal, pb.SpeechVerbosity_SPEECH_VERBOSITY_DETAILED: summary.Detailed,
	}
	tones = map[pb.SpeechTone]summary.Tone{
		pb.SpeechTone_SPEECH_TONE_UNSPECIFIED: "", pb.SpeechTone_SPEECH_TONE_NEUTRAL: summary.Neutral,
		pb.SpeechTone_SPEECH_TONE_FRIENDLY: summary.Friendly, pb.SpeechTone_SPEECH_TONE_FORMAL: summary.Formal,
	}
	codes = map[pb.SpeechCode]summary.Code{
		pb.SpeechCode_SPEECH_CODE_UNSPECIFIED: "", pb.SpeechCode_SPEECH_CODE_CUE: summary.Cue,
		pb.SpeechCode_SPEECH_CODE_DESCRIBED: summary.Described,
	}
	classes = map[speakable.Class]pb.SpeechClass{
		speakable.None: pb.SpeechClass_SPEECH_CLASS_NONE, speakable.Decision: pb.SpeechClass_SPEECH_CLASS_DECISION,
		speakable.Failure: pb.SpeechClass_SPEECH_CLASS_FAILURE, speakable.Blocker: pb.SpeechClass_SPEECH_CLASS_BLOCKER,
		speakable.Warning: pb.SpeechClass_SPEECH_CLASS_WARNING, speakable.Milestone: pb.SpeechClass_SPEECH_CLASS_MILESTONE,
		speakable.Reply: pb.SpeechClass_SPEECH_CLASS_REPLY, speakable.Announcement: pb.SpeechClass_SPEECH_CLASS_ANNOUNCEMENT,
	}
)

func option[K comparable, V ~string](all map[K]V, k K) V {
	if v, ok := all[k]; ok {
		return v
	}
	return unknown
}

// sourceOf is what s wants spoken about, or nil if it doesn't say.
func sourceOf(s *pb.Speak) *summary.Source {
	src := &summary.Source{}
	switch from := s.GetSource().(type) {
	case *pb.Speak_Reply:
		src.Kind, src.Text = summary.Reply, content.NewText(from.Reply.GetText())
	case *pb.Speak_Progress:
		src.Kind, src.Text = summary.Progress, content.NewText(from.Progress.GetText())
		src.NoMilestone = from.Progress.GetNoMilestone()
	case *pb.Speak_Approval:
		src.Kind, src.Text = summary.Approval, content.NewText(from.Approval.GetText())
	case *pb.Speak_Announcement:
		src.Kind, src.Text = summary.Announcement, content.NewText(from.Announcement.GetText())
	default:
		return nil
	}
	o := s.GetOptions()
	src.Options = &summary.Options{
		Preset: option(presets, o.GetPreset()), Verbosity: option(verbosities, o.GetVerbosity()),
		Tone: option(tones, o.GetTone()), Code: option(codes, o.GetCode()), MoreDetail: o.GetMoreDetail(),
	}
	src.Options.Names = texts(o.GetNames())
	src.Consents = s.GetConsents()
	return src
}

func texts(all []string) []content.Text {
	var out []content.Text
	for _, s := range all {
		out = append(out, content.NewText(s))
	}
	return out
}
