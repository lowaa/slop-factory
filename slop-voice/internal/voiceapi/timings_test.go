package voiceapi

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/web/rpc"

	pb "github.com/lowaa/slop-factory/slop-voice/api/gen/slopvoice/v1"
	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/metricstest"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/summary"
)

func (k *talk) counted() map[string]float64 { return metricstest.Of(k.t, k.metrics).Counted() }

// total is a histogram's sum, in seconds.
func (k *talk) total(series string) float64 {
	name, labels, _ := strings.Cut(series, "{")
	key := "slop_voice_" + name + "_sum"
	if labels != "" {
		key += "{" + labels
	}
	sum, ok := metricstest.Of(k.t, k.metrics).Values[key]
	require.True(k.t, ok, key)
	return sum
}

func audible(id string, ms int32) *pb.ConverseRequest {
	return &pb.ConverseRequest{Kind: &pb.ConverseRequest_PlaybackAudible{PlaybackAudible: &pb.PlaybackAudible{PlaybackId: id, AfterMs: ms}}}
}

func report(r *pb.TurnReport) *pb.ConverseRequest {
	return &pb.ConverseRequest{Kind: &pb.ConverseRequest_TurnReport{TurnReport: r}}
}

const detecting = `
selected: {transcription: a, synthesis: a, speech_detection: a, turn_detection: a}
transcription: {a: {adapter: e, model: m}}
synthesis: {a: {adapter: e, model: m, voices: [v]}}
speech_detection: {a: {adapter: e, model: m}}
turn_detection: {a: {adapter: e, model: m}}
`

func TestTheTimingOfATurn(t *testing.T) {
	t.Parallel()
	bubble(t, "each stage by itself", func(t *testing.T, k *talk) {
		k.configure(detecting)
		k.engine.transcribe = func(context.Context, *content.Buffer) (content.Text, error) {
			time.Sleep(250 * time.Millisecond)
			return content.NewText("hello"), nil
		}
		k.prepare = prepareFunc(func(_ context.Context, s *summary.Source) (content.Text, error) {
			time.Sleep(700 * time.Millisecond)
			return s.Text, nil
		})
		k.engine.synthesise = func(ctx context.Context, _ *provider.Speech, out provider.Sink) error {
			time.Sleep(200 * time.Millisecond)
			return out.Write(ctx, seconds(1))
		}
		k.started()
		k.send(audio(seconds(0.5)[:inputRate])) // half a second of speech
		time.Sleep(400 * time.Millisecond)
		k.send(endOfInput())
		time.Sleep(time.Second)
		k.send(speak("p", "words"))
		time.Sleep(2 * time.Second)
		k.send(audible("p", 1150))
		ms := func(n int32) *int32 { return &n }
		k.send(report(&pb.TurnReport{Input: pb.Mode_MODE_PUSH_TO_TALK, Outcome: pb.TurnOutcome_TURN_OUTCOME_SPOKEN,
			SpeechToPromptMs: ms(700), AgentWaitMs: ms(60_000), ReplyToAudioMs: ms(1200)}))
		for series, want := range map[string]float64{
			`server_turn_detection_seconds{input="push_to_talk"}`:    0.4,
			`server_transcription_seconds{input="push_to_talk"}`:     0.25,
			`server_summary_seconds`:                                 0.7,
			`server_first_audio_seconds`:                             0.2,
			`browser_synthesis_to_audio_seconds`:                     0.45,
			`browser_speech_to_prompt_seconds{input="push_to_talk"}`: 0.7,
			`browser_agent_wait_seconds{input="push_to_talk"}`:       60,
			`browser_reply_to_audio_seconds{input="push_to_talk"}`:   1.2,
			`browser_overhead_seconds{input="push_to_talk"}`:         1.9,
		} {
			assert.InDelta(t, want, k.total(series), 0.011, series)
		}
		assert.Subset(t, k.counted(), map[string]float64{
			`sessions{input="push_to_talk"}`: 1, `utterances{input="push_to_talk",outcome="transcribed"}`: 1,
			`browser_turns{input="push_to_talk",outcome="spoken"}`: 1,
		})
	})
	bubble(t, "a playback is told of once, and only after there was something to hear", func(t *testing.T, k *talk) {
		synthesising := make(chan struct{})
		k.prepare = prepareFunc(func(_ context.Context, s *summary.Source) (content.Text, error) {
			<-synthesising
			return s.Text, nil
		})
		k.started()
		k.send(speak("p", "words"))
		k.send(audible("p", 100))
		close(synthesising)
		k.waiting()
		k.send(audible("p", 100))
		k.send(audible("none", 100))
		counted := k.counted()
		assert.InDelta(t, 2, counted["browser_reports_refused"], 0)
		assert.NotContains(t, counted, "browser_synthesis_to_audio_seconds_count")
	})
	bubble(t, "a page can't report more turns than there were words", func(t *testing.T, k *talk) {
		k.started()
		over := &pb.TurnReport{Input: pb.Mode_MODE_PUSH_TO_TALK, Outcome: pb.TurnOutcome_TURN_OUTCOME_NOT_SPOKEN}
		k.send(report(over))
		assert.InDelta(t, 1, k.counted()["browser_reports_refused"], 0)
		k.send(audio(make([]byte, 2)))
		k.send(endOfInput())
		k.waiting()
		k.send(report(over))
		k.send(report(over))
		counted := k.counted()
		assert.InDelta(t, 2, counted["browser_reports_refused"], 0)
		assert.InDelta(t, 1, counted[`browser_turns{input="push_to_talk",outcome="not_spoken"}`], 0)
	})
	bubble(t, "silence is no turn, and no measure of transcription", func(t *testing.T, k *talk) {
		k.engine.transcribe = func(context.Context, *content.Buffer) (content.Text, error) { return content.NewText(" "), nil }
		k.started()
		k.send(audio(make([]byte, 2)))
		k.send(endOfInput())
		k.waiting()
		assert.Equal(t, map[string]float64{`sessions{input="push_to_talk"}`: 1, `utterances{input="push_to_talk",outcome="nothing_heard"}`: 1}, k.counted())
	})
}

func TestFailuresAreCountedByStage(t *testing.T) {
	t.Parallel()
	bad := func(kind config.Kind) error {
		return provider.NewError(&config.Profile{Kind: kind, Name: "MARKER"}, provider.ReasonTimeout)
	}
	bubble(t, "transcription and synthesis", func(t *testing.T, k *talk) {
		k.engine.transcribe = func(context.Context, *content.Buffer) (content.Text, error) {
			return content.Text{}, bad(config.Transcription)
		}
		k.engine.synthesise = func(context.Context, *provider.Speech, provider.Sink) error { return errors.New("MARKER") }
		k.started()
		k.send(audio(make([]byte, 2)))
		k.send(endOfInput())
		k.send(speak("p", "words"))
		k.waiting()
		assert.Equal(t, map[string]float64{
			`sessions{input="push_to_talk"}`: 1, `utterances{input="push_to_talk",outcome="failed"}`: 1,
			`failures{reason="timeout",stage="transcription"}`: 1, `failures{reason="internal",stage="synthesis"}`: 1,
			`server_summary_seconds_count`: 1,
		}, k.counted())
	})
	bubble(t, "a summary that falls back, but not going without one", func(t *testing.T, k *talk) {
		k.prepare = fallback(provider.ReasonBadResponse)
		k.started()
		k.send(speak("p", "words"))
		k.waiting()
		assert.Equal(t, map[string]float64{
			`sessions{input="push_to_talk"}`: 1, `failures{reason="bad_response",stage="summary"}`: 1, `server_first_audio_seconds_count`: 1,
		}, k.counted())
	})
	bubble(t, "nothing that somebody only stopped", func(t *testing.T, k *talk) {
		k.prepare = fallback(provider.ReasonUnconfigured)
		k.engine.synthesise = func(ctx context.Context, _ *provider.Speech, _ provider.Sink) error {
			<-ctx.Done()
			return errors.New("closed") // as an engine may put it
		}
		k.engine.transcribe = func(ctx context.Context, _ *content.Buffer) (content.Text, error) {
			<-ctx.Done()
			return content.Text{}, bad(config.Transcription)
		}
		k.started()
		k.send(speak("p", "words"))
		k.send(stop("p"))
		k.send(speak("q", "words"))
		k.send(audio(make([]byte, 2)))
		k.send(endOfInput())
		k.in <- io.EOF
		<-k.gone
		assert.Equal(t, map[string]float64{`sessions{input="push_to_talk"}`: 1}, k.counted())
	})
}

type fallback provider.Reason

func (f fallback) Prepare(ctx context.Context, set *provider.Set, s *summary.Source) (*summary.Speech, error) {
	speech, err := AsWrittenForTest{}.Prepare(ctx, set, s)
	speech.Fallback = provider.Reason(f)
	return speech, err
}

// AsWrittenForTest says a source as it is.
type AsWrittenForTest struct{}

// Prepare implements Preparer.
func (AsWrittenForTest) Prepare(ctx context.Context, set *provider.Set, s *summary.Source) (*summary.Speech, error) {
	return prepareFunc(asWritten).Prepare(ctx, set, s)
}

func TestInterruptionsAreCounted(t *testing.T) {
	t.Parallel()
	bubble(t, "once each", func(t *testing.T, k *talk) {
		k.started()
		k.send(speak("p", "words"))
		over := &pb.ConverseRequest{Kind: &pb.ConverseRequest_StopPlayback{StopPlayback: &pb.StopPlayback{PlaybackId: "p", Interruption: &pb.Interruption{Utterance: 1}}}}
		k.send(over)
		k.send(over)
		k.send(speak("q", "words"))
		k.send(stop("q"))
		assert.InDelta(t, 1, k.counted()["interruptions"], 0)
	})
}

func TestWhyAStreamWasOpened(t *testing.T) {
	t.Parallel()
	for reason, want := range map[pb.OpenReason]string{
		pb.OpenReason_OPEN_REASON_UNSPECIFIED: `sessions{input="push_to_talk"}`, pb.OpenReason_OPEN_REASON_FIRST: `sessions{input="push_to_talk"}`,
		pb.OpenReason_OPEN_REASON_RENEWAL: "renewals", pb.OpenReason_OPEN_REASON_RECOVERY: "reconnections",
	} {
		bubble(t, reason.String(), func(t *testing.T, k *talk) {
			k.open()
			m := start()
			m.GetStart().Reason = reason
			k.send(m)
			assert.Equal(t, map[string]float64{want: 1}, k.counted())
		})
	}
}

func TestWhyAStreamEnded(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		err     error
		goodbye bool
		want    string
	}{
		"done":          {nil, false, "closed"},
		"closed":        {rpc.ErrCanceled, true, "closed"},
		"gone":          {rpc.ErrCanceled, false, "lost"},
		"limit":         {errStreamLimit, false, "limit"},
		"slow":          {errTooSlow, true, "too_slow"},
		"silent":        {errSilent, false, "silent"},
		"bad":           {errBadMessage, false, "bad_message"},
		"stopping":      {rpc.ErrStopping, false, "stopping"},
		"signed out":    {rpc.ErrUnauthenticated, false, "refused"},
		"anything else": {errors.New("MARKER"), false, "failed"},
	} {
		assert.Equal(t, tc.want, string(endingOf(tc.err, tc.goodbye)), name)
	}
	assert.True(t, saidGoodbye(websocket.CloseError{Code: websocket.StatusGoingAway}))
	assert.False(t, saidGoodbye(io.ErrUnexpectedEOF))
}

func TestAnUnreadableMessageIsToldFromAConnectionThatIsGone(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		gone := connect.NewError(connect.CodeCanceled, "gone")
		late := func(cause error) context.Context {
			ctx, cancel := context.WithCancelCause(t.Context())
			time.AfterFunc(time.Millisecond, func() { cancel(cause) })
			return ctx
		}
		assert.Equal(t, error(gone), reallyWhy(late(gone), rpc.ErrUnreadable))
		assert.Equal(t, rpc.ErrUnreadable, reallyWhy(late(connect.NewError(connect.CodeInvalidArgument, "bad")), rpc.ErrUnreadable))
		assert.Equal(t, rpc.ErrUnreadable, reallyWhy(t.Context(), rpc.ErrUnreadable))
		assert.Equal(t, error(gone), reallyWhy(late(gone), rpc.ErrCanceled), "which doesn't say how")
		assert.Equal(t, errTooSlow, reallyWhy(late(gone), errTooSlow))
	})
}
