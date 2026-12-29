package voiceapi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/web/rpc"
	"google.golang.org/protobuf/proto"

	pb "github.com/lowaa/slop-factory/slop-voice/api/gen/slopvoice/v1"
	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/listening"
	"github.com/lowaa/slop-factory/slop-voice/internal/metrics"
	"github.com/lowaa/slop-factory/slop-voice/internal/metricstest"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/service"
	"github.com/lowaa/slop-factory/slop-voice/internal/speakable"
	"github.com/lowaa/slop-factory/slop-voice/internal/summary"
)

// engine is a provider the test scripts.
type engine struct {
	transcribe func(context.Context, *content.Buffer) (content.Text, error)
	synthesise func(context.Context, *provider.Speech, provider.Sink) error
	rate       int
	warmed     atomic.Int32
	sure       float64 // of each transcript, or 0 to say nothing of it
}

func (e *engine) Warm(context.Context) error { e.warmed.Add(1); return nil }

func (*engine) Ready(context.Context) error { return nil }
func (*engine) Close() error                { return nil }
func (e *engine) Encoding() content.Format  { return content.Format{SampleRate: e.rate} }
func (e *engine) Transcribe(ctx context.Context, b *provider.Recording) (*provider.Transcription, error) {
	text, err := e.transcribe(ctx, b.Audio)
	said := &provider.Transcription{Text: text}
	if e.sure > 0 {
		said.Words = []provider.Word{{Text: text, Confidence: e.sure}}
	}
	return said, err
}

// Summarise repeats what it is given.
func (*engine) Summarise(_ context.Context, p *provider.Prompt) (content.Text, error) {
	return p.Text, nil
}

func (e *engine) Synthesise(ctx context.Context, s *provider.Speech, out provider.Sink) error {
	return e.synthesise(ctx, s, out)
}

// EndOfTurn takes less than 1.5 seconds for an unfinished turn.
func (*engine) EndOfTurn(_ context.Context, b *content.Buffer) (bool, error) {
	return b.Len() >= 3*inputRate, nil
}

func (*engine) Detect(content.Format) (provider.SpeechStream, error) { return loudness{}, nil }

// named is an engine that says, unless it is scripted, which profile it is
// for and what names it was given.
type named struct {
	*engine
	profile string
}

func (n *named) Transcribe(ctx context.Context, r *provider.Recording) (*provider.Transcription, error) {
	if n.transcribe != nil {
		return n.engine.Transcribe(ctx, r)
	}
	var names []string
	for _, v := range r.Vocabulary {
		names = append(names, v.Reveal())
	}
	return &provider.Transcription{Text: content.NewText(n.profile + ":" + strings.Join(names, ","))}, nil
}

// loudness hears speech in whatever isn't silent, 10 ms at a time.
type loudness struct{}

func (loudness) Frame() int   { return inputRate / 100 }
func (loudness) Close() error { return nil }
func (loudness) Push(_ context.Context, pcm []byte) ([]float64, error) {
	if len(pcm) < inputRate/50 {
		return nil, errors.New("the listener gives whole frames when it can")
	}
	return []float64{float64(min(pcm[0], 1))}, nil
}

type fixedSet struct {
	set *provider.Set
	err error
}

func (f *fixedSet) Acquire() (*provider.Set, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.set.Acquire()
}
func (*fixedSet) Readiness(context.Context) *service.Readiness { return nil }
func (*fixedSet) Choices(context.Context) *service.Choices     { return nil }

type prepareFunc func(context.Context, *summary.Source) (content.Text, error)

func (f prepareFunc) Prepare(ctx context.Context, _ *provider.Set, s *summary.Source) (*summary.Speech, error) {
	words, err := f(ctx, s)
	return &summary.Speech{Class: speakable.Reply, Text: words}, err
}

func asWritten(_ context.Context, s *summary.Source) (content.Text, error) { return s.Text, nil }

// talk is one conversation, with the test as its client. It runs in a
// synctest bubble: time passes only when everything waits.
type talk struct {
	t       *testing.T
	engine  *engine
	prepare Preparer
	voice   *fixedSet
	metrics *metrics.Metrics
	logs    bytes.Buffer

	// prepared is kept out of out, as most tests are about the audio.
	prepared chan *pb.SpeechPrepared

	in, out chan any
	gone    chan struct{} // what a real stream's calls end with
	cancel  context.CancelCauseFunc
	ended   chan error
}

func (k *talk) Receive() (*pb.ConverseRequest, error) {
	select {
	case m := <-k.in:
		if err, ok := m.(error); ok {
			return nil, err
		}
		return m.(*pb.ConverseRequest), nil
	case <-k.gone:
		return nil, errors.New("the stream is over")
	}
}

func (k *talk) Send(res *pb.ConverseResponse) error {
	if p := res.GetSpeechPrepared(); p != nil {
		k.prepared <- p
		return nil
	}
	if a := res.GetSpeechAudio(); a != nil {
		// The server clears its own once it is sent.
		res = &pb.ConverseResponse{Kind: &pb.ConverseResponse_SpeechAudio{SpeechAudio: &pb.SpeechAudio{PlaybackId: a.GetPlaybackId(), Pcm: bytes.Clone(a.GetPcm())}}}
	}
	select {
	case k.out <- res:
		return nil
	case <-k.gone:
		return errors.New("the stream is over")
	}
}

func newTalk(t *testing.T) *talk {
	k := &talk{t: t, prepare: prepareFunc(asWritten), voice: &fixedSet{}, metrics: metrics.New(&metrics.Options{}), prepared: make(chan *pb.SpeechPrepared, 1000), in: make(chan any), out: make(chan any, 1000), gone: make(chan struct{}), ended: make(chan error, 1)}
	k.engine = &engine{
		rate:       outputRate,
		transcribe: func(context.Context, *content.Buffer) (content.Text, error) { return content.NewText("hello"), nil },
		synthesise: func(ctx context.Context, _ *provider.Speech, out provider.Sink) error {
			return out.Write(ctx, seconds(1))
		},
	}
	k.configure("selected: {transcription: a, synthesis: a}\ntranscription: {a: {adapter: e, model: m}}\nsynthesis: {a: {adapter: e, model: m, voices: [v]}}")
	return k
}

func (k *talk) configure(yaml string) {
	r := registry(k.engine)
	c, err := config.Parse([]byte(yaml), &config.Source{Adapters: r.Infos()})
	require.NoError(k.t, err)
	k.voice.set, err = (&provider.Builder{Registry: r}).Build(k.t.Context(), c, nil)
	require.NoError(k.t, err)
}

// registry has e at work on this machine, and as if it were on another.
func registry(e *engine) provider.Registry {
	build := func(_ context.Context, p *config.Profile) (provider.Provider, error) {
		return &named{engine: e, profile: p.Name}, nil
	}
	return provider.Registry{
		"e":   {Info: config.AdapterInfo{Kinds: config.Kinds(), Local: true, Pronounces: true}, New: build},
		"far": {Info: config.AdapterInfo{Kinds: config.Kinds()}, New: build},
	}
}

// open runs the conversation, started unless raw.
func (k *talk) open() *talk {
	a := &API{voice: k.voice, prepare: k.prepare, limits: DefaultLimits(), log: slog.New(slog.NewTextHandler(&k.logs, nil)), metrics: k.metrics}
	var ctx context.Context
	ctx, k.cancel = context.WithCancelCause(k.t.Context())
	go func() {
		err := newConversation(a, k).run(ctx)
		close(k.gone)
		k.ended <- err
	}()
	return k
}

func (k *talk) started() *talk {
	k.open()
	k.send(start())
	require.NotNil(k.t, k.next().GetReady())
	return k
}

func (k *talk) send(m *pb.ConverseRequest) {
	k.t.Helper()
	select {
	case k.in <- m:
	case <-k.gone:
		require.FailNow(k.t, "the stream has ended")
	}
	synctest.Wait()
}

// next is the next message but heartbeats.
func (k *talk) next() *pb.ConverseResponse {
	k.t.Helper()
	for {
		select {
		case m := <-k.out:
			if res := m.(*pb.ConverseResponse); res.GetHeartbeat() == nil {
				return res
			}
		case <-time.After(time.Second):
			require.FailNow(k.t, "nothing was sent")
		}
	}
}

// waiting is every message sent so far but heartbeats.
func (k *talk) waiting() (all []*pb.ConverseResponse) {
	synctest.Wait()
	for len(k.out) > 0 {
		if res := (<-k.out).(*pb.ConverseResponse); res.GetHeartbeat() == nil {
			all = append(all, res)
		}
	}
	return all
}

func samplesIn(all []*pb.ConverseResponse) (n int) {
	for _, m := range all {
		n += len(m.GetSpeechAudio().GetPcm()) / 2
	}
	return n
}

// alive keeps the client's heartbeat up for d.
func (k *talk) alive(d time.Duration) {
	for end := time.Now().Add(d); time.Now().Before(end); {
		time.Sleep(min(5*time.Second, time.Until(end)))
		synctest.Wait()
		select {
		case <-k.gone:
			return
		case k.in <- &pb.ConverseRequest{Kind: &pb.ConverseRequest_Heartbeat{}}:
		}
		synctest.Wait()
	}
}

func start() *pb.ConverseRequest {
	return &pb.ConverseRequest{Kind: &pb.ConverseRequest_Start{Start: &pb.Start{
		Input:  &pb.AudioFormat{Encoding: pb.Encoding_ENCODING_PCM_S16LE, SampleRate: inputRate},
		Output: &pb.AudioFormat{Encoding: pb.Encoding_ENCODING_PCM_S16LE, SampleRate: outputRate},
		Mode:   pb.Mode_MODE_PUSH_TO_TALK,
	}}}
}

func audio(pcm []byte) *pb.ConverseRequest {
	return &pb.ConverseRequest{Kind: &pb.ConverseRequest_InputAudio{InputAudio: &pb.InputAudio{Pcm: pcm}}}
}

func endOfInput() *pb.ConverseRequest {
	return &pb.ConverseRequest{Kind: &pb.ConverseRequest_EndOfInput{EndOfInput: &pb.EndOfInput{}}}
}

func speak(id, text string) *pb.ConverseRequest {
	return &pb.ConverseRequest{Kind: &pb.ConverseRequest_Speak{Speak: &pb.Speak{PlaybackId: id, Source: &pb.Speak_Reply{Reply: &pb.ReplySource{Text: text}}}}}
}

func stop(id string) *pb.ConverseRequest {
	return &pb.ConverseRequest{Kind: &pb.ConverseRequest_StopPlayback{StopPlayback: &pb.StopPlayback{PlaybackId: id}}}
}

func played(id string, samples int) *pb.ConverseRequest {
	return &pb.ConverseRequest{Kind: &pb.ConverseRequest_PlaybackProgress{PlaybackProgress: &pb.PlaybackProgress{PlaybackId: id, PlayedSamples: int64(samples)}}}
}

// seconds of speech, none of it zero.
func seconds(n float64) []byte { return bytes.Repeat([]byte{1, 2}, int(n*outputRate)) }

func bubble(t *testing.T, name string, f func(*testing.T, *talk)) {
	t.Helper()
	t.Run(name, func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			k := newTalk(t)
			f(t, k)
			if k.cancel != nil {
				k.cancel(errors.New("the test is over"))
				<-k.gone
			}
		})
	})
}

func TestTheSummariserIsWarmedWhileTheUserIsTalking(t *testing.T) {
	t.Parallel()
	bubble(t, "as the stream opens and at what is said", func(t *testing.T, k *talk) {
		k.configure("selected: {transcription: a, summary: a}\ntranscription: {a: {adapter: e, model: m}}\nsummary: {a: {adapter: e, model: m}}")
		k.started()
		assert.EqualValues(t, 1, k.engine.warmed.Load())
		k.send(audio(bytes.Repeat([]byte{1, 2}, 1000)))
		k.send(endOfInput())
		assert.EqualValues(t, 2, k.engine.warmed.Load())
	})
	bubble(t, "but not for a dictation, which has no reply", func(t *testing.T, k *talk) {
		k.configure("selected: {transcription: a, speech_detection: a, summary: a}\ntranscription: {a: {adapter: e, model: m}}\n" +
			"speech_detection: {a: {adapter: e, model: m}}\nsummary: {a: {adapter: e, model: m}}")
		k.open()
		m := start()
		m.GetStart().Mode = pb.Mode_MODE_DICTATION
		k.send(m)
		k.send(audio(bytes.Repeat([]byte{1, 2}, 8000)))
		k.send(endOfInput())
		assert.Zero(t, k.engine.warmed.Load())
	})
}

func TestAnUtterance(t *testing.T) {
	t.Parallel()
	bubble(t, "is confirmed as it arrives and then transcribed", func(t *testing.T, k *talk) {
		var heard int
		k.engine.transcribe = func(_ context.Context, b *content.Buffer) (content.Text, error) {
			heard = b.Len()
			return content.NewText("bad \xff text"), nil
		}
		k.started()
		pcm := make([]byte, 3000)
		pcm[0] = 1
		k.send(audio(pcm))
		assert.Empty(t, k.waiting(), "less than a tenth of a second")
		assert.Equal(t, byte(0), pcm[0], "the message's own copy is cleared")
		k.send(audio(make([]byte, 3000)))
		assert.Equal(t, int64(3000), k.next().GetInputProgress().GetReceivedSamples())
		k.send(audio(make([]byte, 2)))
		k.send(endOfInput())
		assert.Equal(t, int64(3001), k.next().GetInputProgress().GetReceivedSamples())
		ended := k.next().GetTurnEnded()
		assert.Equal(t, int64(1), ended.GetUtterance())
		assert.Nil(t, ended.LastSpeechSample, "nothing listens for speech")
		said := k.next().GetTranscript()
		assert.Equal(t, "bad \uFFFD text", said.GetText())
		assert.Equal(t, int64(1), said.GetUtterance())
		assert.True(t, said.GetFinal())
		assert.Equal(t, 6002, heard)

		k.send(endOfInput())
		assert.Empty(t, k.waiting(), "nothing was said")
		k.send(audio(make([]byte, 2)))
		k.send(endOfInput())
		k.next()
		k.next()
		assert.Equal(t, int64(2), k.next().GetTranscript().GetUtterance())
	})
	bubble(t, "that fails says why once, and the next works", func(t *testing.T, k *talk) {
		set := k.voice.set
		k.voice.set, k.voice.err = nil, service.ErrLoading
		k.started()
		k.send(audio(make([]byte, 2)))
		assert.Equal(t, "loading", k.next().GetInputFailed().GetReason())
		k.voice.set, k.voice.err = set, nil
		k.send(audio(make([]byte, 2)))
		k.send(endOfInput())
		all := k.waiting()
		require.Len(t, all, 1, "the rest of it is ignored")
		assert.Equal(t, int64(2), all[0].GetInputProgress().GetReceivedSamples())
		k.engine.transcribe = func(context.Context, *content.Buffer) (content.Text, error) {
			return content.Text{}, errors.New("MARKER")
		}
		k.send(audio(make([]byte, 2)))
		k.send(endOfInput())
		k.next()
		k.next()
		failed := k.next().GetInputFailed()
		assert.Equal(t, "internal", failed.GetReason())
		assert.Equal(t, int64(2), failed.GetUtterance())
	})
	bubble(t, "may not go on for ever", func(t *testing.T, k *talk) {
		k.started()
		for range 5*60*inputRate*2/maxChunk + 1 {
			k.send(audio(make([]byte, maxChunk)))
		}
		var failed []string
		for _, m := range k.waiting() {
			if f := m.GetInputFailed(); f != nil {
				failed = append(failed, f.GetReason())
			}
		}
		assert.Equal(t, []string{"too_long"}, failed)
	})
	bubble(t, "is refused when too many wait", func(t *testing.T, k *talk) {
		k.engine.transcribe = func(ctx context.Context, _ *content.Buffer) (content.Text, error) {
			<-ctx.Done()
			return content.Text{}, ctx.Err()
		}
		k.started()
		for range maxPending + 1 {
			k.send(audio(make([]byte, 2)))
			k.send(endOfInput())
		}
		all := k.waiting()
		assert.Equal(t, "too_many", all[len(all)-1].GetInputFailed().GetReason())
	})
}

func TestAnOpenMicrophone(t *testing.T) {
	t.Parallel()
	// The stream clears what it is given.
	loud := func() *pb.ConverseRequest { return audio(bytes.Repeat([]byte{1}, inputRate)) }
	quiet := func() *pb.ConverseRequest { return audio(make([]byte, inputRate/2)) }
	begin := func(k *talk, mode pb.Mode) {
		k.configure(`
selected: {transcription: a, speech_detection: a, turn_detection: a}
transcription: {a: {adapter: e, model: m}}
speech_detection: {a: {adapter: e, model: m}}
turn_detection: {a: {adapter: e, model: m}}`)
		k.open()
		s := start()
		s.GetStart().Mode = mode
		k.send(s)
		require.NotNil(k.t, k.next().GetReady())
	}
	kinds := func(k *talk) (all []string) {
		for _, m := range k.waiting() {
			switch {
			case m.GetInputProgress() != nil:
			case m.GetSpeechStarted() != nil:
				all = append(all, fmt.Sprint("started ", m.GetSpeechStarted().GetUtterance()))
			case m.GetTurnEnded() != nil:
				all = append(all, fmt.Sprint("ended ", m.GetTurnEnded().GetUtterance(), " at ", m.GetTurnEnded().GetLastSpeechSample()))
			case m.GetTranscript() != nil:
				all = append(all, fmt.Sprint("transcript ", m.GetTranscript().GetUtterance()))
			case m.GetInputDiscarded() != nil:
				all = append(all, fmt.Sprint("discarded ", m.GetInputDiscarded().GetUtterance()))
			default:
				all = append(all, m.String())
			}
		}
		return all
	}
	discard := &pb.ConverseRequest{Kind: &pb.ConverseRequest_DiscardInput{DiscardInput: &pb.DiscardInput{}}}
	bubble(t, "finds turns", func(t *testing.T, k *talk) {
		begin(k, pb.Mode_MODE_HANDS_FREE)
		k.send(loud())
		assert.Equal(t, []string{"started 1"}, kinds(k), "at once")
		k.send(quiet())
		assert.Empty(t, kinds(k), "a pause for thought")
		k.send(loud())
		k.send(loud())
		k.send(quiet())
		assert.Equal(t, []string{"ended 1 at 28000", "transcript 1"}, kinds(k))
		k.send(loud())
		k.send(discard)
		assert.Equal(t, []string{"started 2", "discarded 2"}, kinds(k))
	})
	bubble(t, "takes dictation", func(t *testing.T, k *talk) {
		begin(k, pb.Mode_MODE_DICTATION)
		for range 4 {
			k.send(loud())
		}
		for range 3 {
			k.send(quiet())
		}
		assert.Equal(t, []string{"started 1", "transcript 1"}, kinds(k))
		k.send(endOfInput())
		assert.Equal(t, []string{"ended 1 at 32000"}, kinds(k))
	})
	bubble(t, "may be left on in silence up to the stream's limit", func(t *testing.T, k *talk) {
		begin(k, pb.Mode_MODE_HANDS_FREE)
		twoSeconds := func() *pb.ConverseRequest { // in few messages, as half an hour is a lot of them
			return &pb.ConverseRequest{Kind: &pb.ConverseRequest_InputAudio{InputAudio: &pb.InputAudio{Pcm: make([]byte, 2*2*inputRate)}}}
		}
		began := time.Now()
		for len(k.ended) == 0 {
			select {
			case k.in <- twoSeconds():
			case <-k.gone:
			}
			time.Sleep(2 * time.Second)
			k.waiting()
		}
		require.ErrorIs(t, k.end(), errStreamLimit)
		assert.Equal(t, DefaultLimits().Stream, time.Since(began).Truncate(time.Minute))
	})
}

func TestDoubtsAreForConversationsAlone(t *testing.T) {
	t.Parallel()
	for dictation, want := range map[bool][]*pb.Doubt{
		false: {{Words: "merge", Reason: pb.DoubtReason_DOUBT_REASON_UNCLEAR}, {Words: "14", Reason: pb.DoubtReason_DOUBT_REASON_CORRECTED}},
		true:  nil,
	} {
		c := &conversation{ctx: t.Context(), out: make(chan *outgoing, 1), metrics: metrics.New(&metrics.Options{})}
		(&heard{c: c, dictation: dictation}).Transcribed(3, &provider.Transcription{Text: content.NewText("merge 40, no, 14")}, nil)
		got := (<-c.out).res.GetTranscript().GetDoubts()
		require.Len(t, got, len(want))
		for i := range want {
			assert.Equal(t, want[i].String(), got[i].String())
		}
	}
}

func TestAnUnclearWordMayBeSureEnoughToAnswer(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		alone     float64
		dictation bool
		want      bool
	}{
		"unclear":           {0.6, false, true},
		"hardly heard":      {0.1, false, false},
		"part of dictation": {0.6, true, false},
	} {
		conv := &conversation{ctx: t.Context(), out: make(chan *outgoing, 1), metrics: metrics.New(&metrics.Options{})}
		said := &provider.Transcription{Alone: c.alone, Text: content.NewText("Send."), Words: []provider.Word{{Text: content.NewText("Send."), Confidence: 0.25}}}
		(&heard{c: conv, dictation: c.dictation}).Transcribed(3, said, nil)
		got := (<-conv.out).res.GetTranscript()
		assert.Equal(t, c.want, got.GetSureToAnswer(), name)
		if !c.dictation {
			require.Len(t, got.GetDoubts(), 1, name)
			assert.Equal(t, pb.DoubtReason_DOUBT_REASON_UNCLEAR, got.GetDoubts()[0].GetReason(), "it is still in doubt to a page that expects no answer")
		}
	}
}

func TestWhatNobodyMayHaveSaid(t *testing.T) {
	t.Parallel()
	brief, madeUp := pb.DoubtReason_DOUBT_REASON_BRIEF, pb.DoubtReason_DOUBT_REASON_MADE_UP
	for name, c := range map[string]struct {
		input metrics.Input
		text  string
		want  []pb.DoubtReason
		log   string
	}{
		"a scrap, hands-free":       {metrics.HandsFree, "MARKER", []pb.DoubtReason{brief}, "input=hands_free speech=300ms level_db=-31 doubt=brief"},
		"a scrap, push-to-talk":     {metrics.PushToTalk, "MARKER", nil, "input=push_to_talk speech=300ms level_db=-31 doubt=none"},
		"a stock phrase":            {metrics.PushToTalk, "Thank you.", []pb.DoubtReason{madeUp}, "doubt=made_up"},
		"a number in it is doubted": {metrics.HandsFree, "Ticket 12.", []pb.DoubtReason{brief, pb.DoubtReason_DOUBT_REASON_UNCLEAR}, "doubt=brief"},
		"a dictation":               {metrics.Dictation, "Thank you.", nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var logs strings.Builder
			m := metrics.New(&metrics.Options{})
			conv := &conversation{ctx: t.Context(), out: make(chan *outgoing, 1), metrics: m, log: slog.New(slog.NewTextHandler(&logs, nil))}
			h := &heard{c: conv, dictation: c.input == metrics.Dictation, input: c.input}
			h.Transcribed(3, &provider.Transcription{Text: content.NewText(c.text)}, &listening.Sound{Speech: 300 * time.Millisecond, Level: -31.2})
			got := (<-conv.out).res.GetTranscript()
			assert.Equal(t, int32(300), got.GetSpeechMs())
			assert.InDelta(t, -31.2, got.GetLevelDb(), 0.01)
			var reasons []pb.DoubtReason
			for _, d := range got.GetDoubts() {
				reasons = append(reasons, d.GetReason())
			}
			assert.Equal(t, c.want, reasons)
			assert.NotContains(t, logs.String(), "MARKER")
			assert.Contains(t, logs.String(), c.log)
			counted := metricstest.Of(t, m).Values
			assert.InDelta(t, 1, counted[`slop_voice_utterance_speech_seconds_count{input="`+string(c.input)+`"}`], 0)
			for reason, doubted := range map[metrics.Stray]pb.DoubtReason{metrics.Brief: brief, metrics.MadeUp: madeUp} {
				want := 0.0
				if slices.Contains(c.want, doubted) {
					want = 1
				}
				assert.InDelta(t, want, counted[`slop_voice_stray_utterances_total{input="`+string(c.input)+`",reason="`+string(reason)+`"}`], 0)
			}
		})
	}
}

// microphone is an open one's 100 ms, as loud as the sample.
func microphone(sample byte) *pb.ConverseRequest {
	return audio(bytes.Repeat([]byte{sample}, inputRate/5))
}

func sensitivity(s pb.Sensitivity) *pb.ConverseRequest {
	return &pb.ConverseRequest{Kind: &pb.ConverseRequest_SetSensitivity{SetSensitivity: &pb.SetSensitivity{Sensitivity: s}}}
}

func TestTalkingOverAReply(t *testing.T) {
	t.Parallel()
	const voice, echoed, murmur = 0x20, 8, 1 // -12, -24 and -42 dB
	begin := func(k *talk) {
		k.configure(`
selected: {transcription: a, synthesis: a, speech_detection: a, turn_detection: a}
transcription: {a: {adapter: e, model: m}}
synthesis: {a: {adapter: e, model: m, voices: [v]}}
speech_detection: {a: {adapter: e, model: m}}
turn_detection: {a: {adapter: e, model: m}}`)
		k.open()
		s := start()
		s.GetStart().Mode = pb.Mode_MODE_HANDS_FREE
		k.send(s)
		require.NotNil(k.t, k.next().GetReady())
	}
	// noticed is after how many tenths of a second of it somebody is heard,
	// or 0 if never.
	noticed := func(k *talk, sample byte) int {
		for i := range 10 {
			k.send(microphone(sample))
			for _, m := range k.waiting() {
				if m.GetSpeechStarted() != nil {
					return i + 1
				}
			}
		}
		return 0
	}
	for s, want := range map[pb.Sensitivity]struct{ voice, murmur int }{
		pb.Sensitivity_SENSITIVITY_UNSPECIFIED: {2, 0},
		pb.Sensitivity_SENSITIVITY_OFF:         {0, 0},
		pb.Sensitivity_SENSITIVITY_LOW:         {3, 0},
		pb.Sensitivity_SENSITIVITY_NORMAL:      {2, 0},
		pb.Sensitivity_SENSITIVITY_HIGH:        {2, 2},
	} {
		bubble(t, s.String(), func(t *testing.T, k *talk) {
			begin(k)
			k.send(sensitivity(s))
			k.send(speak("a", "x"))
			assert.Equal(t, want.murmur, noticed(k, murmur))
			if want.murmur == 0 {
				k.send(microphone(0))
				assert.Equal(t, want.voice, noticed(k, voice))
			}
		})
	}
	// A tenth of a second is too short for the bar, and just right for "stop".
	for name, c := range map[string]struct {
		reply, heard string
		want         bool
	}{
		"ends with a stop too short to be noticed": {"The build is green.", "Stop.", true},
		"goes on after its own stop":               {"First I'll stop the server.", "Stop.", false},
		"goes on after its own word heard as stop": {"It's at the top.", "Stop.", false},
		"ends with more than its own words":        {"First I'll stop the server.", "Stop talking.", true},
		"goes on after a scrap that is no order":   {"The build is green.", "Yes.", false},
	} {
		bubble(t, name, func(t *testing.T, k *talk) {
			k.engine.transcribe = func(context.Context, *content.Buffer) (content.Text, error) { return content.NewText(c.heard), nil }
			begin(k)
			hear := func() (words []string) {
				k.send(microphone(echoed))
				k.send(microphone(0))
				k.send(microphone(0))
				for _, m := range k.waiting() {
					if w := m.GetTranscript(); w != nil {
						words = append(words, w.GetText())
					}
				}
				return words
			}
			k.send(speak("a", c.reply))
			time.Sleep(time.Second) // for it to be read
			var want []string
			if c.want {
				want = []string{c.heard}
			}
			assert.Equal(t, want, hear())
			// It has been played, but what the microphone had of it comes later.
			k.send(played("a", outputRate))
			assert.Equal(t, want, hear())
			assert.NotContains(t, k.logs.String(), c.reply)
			assert.NotContains(t, k.logs.String(), c.heard)
		})
	}
	bubble(t, "goes on after its own first word, however loud", func(t *testing.T, k *talk) {
		k.engine.transcribe = func(context.Context, *content.Buffer) (content.Text, error) { return content.NewText("Stop."), nil }
		begin(k)
		k.send(speak("a", "Stop the server first."))
		time.Sleep(100 * time.Millisecond) // for what is heard to have been said
		k.send(microphone(voice))
		k.send(microphone(0))
		k.send(microphone(0))
		for _, m := range k.waiting() {
			assert.Nil(t, m.GetSpeechStarted())
		}
		assert.Contains(t, k.logs.String(), `why="in the reply"`)
	})
	bubble(t, "ends with a stop as loud as a person's though it says stop too, unless another sound came before", func(t *testing.T, k *talk) {
		k.engine.transcribe = func(context.Context, *content.Buffer) (content.Text, error) { return content.NewText("Stop."), nil }
		begin(k)
		k.send(speak("a", "First I'll stop the server."))
		time.Sleep(time.Second) // for it to be read
		started := func() bool {
			k.send(microphone(voice))
			k.send(microphone(0))
			k.send(microphone(0))
			return slices.ContainsFunc(k.waiting(), func(m *pb.ConverseResponse) bool { return m.GetSpeechStarted() != nil })
		}
		for range 32 {
			k.send(microphone(0))
		}
		assert.True(t, started())
		assert.False(t, started(), "it may be an echo")
	})
	bubble(t, "ends with its own stop before it has read that far, or once that was said too often for an echo", func(t *testing.T, k *talk) {
		k.engine.transcribe = func(context.Context, *content.Buffer) (content.Text, error) { return content.NewText("Stop."), nil }
		begin(k)
		k.send(speak("a", "First I'll stop the server."))
		started := func() bool {
			k.send(microphone(voice))
			k.send(microphone(0))
			k.send(microphone(0))
			return slices.ContainsFunc(k.waiting(), func(m *pb.ConverseResponse) bool { return m.GetSpeechStarted() != nil })
		}
		time.Sleep(300 * time.Millisecond)
		assert.True(t, started())
		time.Sleep(700 * time.Millisecond)
		assert.False(t, started())
		assert.Contains(t, k.logs.String(), `echoes=1 before=0 near=1 timed=false lacks=quiet`)
		for range 32 {
			k.send(microphone(0))
		}
		assert.True(t, started())
		assert.Regexp(t, "echoes=1 before=1 .*rule=usual\n", k.logs.String())
	})
	bubble(t, "goes by when a stop was said, not by when it was looked at", func(t *testing.T, k *talk) {
		k.engine.transcribe = func(context.Context, *content.Buffer) (content.Text, error) { return content.NewText("Stop."), nil }
		begin(k)
		k.send(speak("a", "First I'll stop the server."))
		time.Sleep(time.Second)
		late := append(bytes.Repeat([]byte{voice}, inputRate/5), make([]byte, inputRate*9/5)...)
		k.send(audio(late))
		assert.True(t, slices.ContainsFunc(k.waiting(), func(m *pb.ConverseResponse) bool { return m.GetSpeechStarted() != nil }))
	})
	for name, c := range map[string]struct {
		delay *int32
		place bool
		at    time.Duration // when "stop" is said
		ends  bool
		log   string
	}{
		"just after its own":               {proto.Int32(40), true, 1700 * time.Millisecond, false, "near=1 timed=true lacks=quiet delay=40ms own=1.3s\n"},
		"well after its own":               {proto.Int32(40), true, 2200 * time.Millisecond, true, "near=0 timed=true delay=40ms own=1.8s rule=timing\n"},
		"on a device that is slow":         {proto.Int32(900), true, 2200 * time.Millisecond, false, "near=1 timed=false lacks=quiet delay=900ms own=unknown\n"},
		"on one that doesn't say":          {nil, true, 2200 * time.Millisecond, false, "timed=false lacks=quiet delay=unknown own=unknown\n"},
		"in a voice that tells of no word": {proto.Int32(40), false, 2200 * time.Millisecond, false, "timed=false"},
	} {
		bubble(t, "tells its own stop by when that was played: "+name, func(t *testing.T, k *talk) {
			k.engine.transcribe = func(context.Context, *content.Buffer) (content.Text, error) { return content.NewText("Stop."), nil }
			k.engine.synthesise = func(ctx context.Context, s *provider.Speech, out provider.Sink) error {
				if c.place {
					s.Place(4*outputRate, []provider.WordAt{{Text: content.NewText("Stop"), From: outputRate / 10, To: outputRate / 2}, {Text: content.NewText("signs"), From: outputRate, To: 4 * outputRate}})
				}
				return out.Write(ctx, seconds(4))
			}
			begin(k)
			k.send(speak("a", "Stop signs."))
			for at := 100 * time.Millisecond; at <= c.at; at += 100 * time.Millisecond {
				time.Sleep(100 * time.Millisecond)
				p := played("a", int(at.Seconds()*outputRate))
				p.GetPlaybackProgress().OutputDelayMs = c.delay
				k.send(p)
			}
			k.send(microphone(voice))
			k.send(microphone(0))
			k.send(microphone(0))
			assert.Equal(t, c.ends, slices.ContainsFunc(k.waiting(), func(m *pb.ConverseResponse) bool { return m.GetSpeechStarted() != nil }))
			assert.Contains(t, k.logs.String(), c.log)
		})
	}
	bubble(t, "goes by how fast and since when a reply is read, and by what else came over it", func(t *testing.T, k *talk) {
		words := make(chan string, 1)
		k.engine.transcribe = func(context.Context, *content.Buffer) (content.Text, error) { return content.NewText(<-words), nil }
		k.engine.synthesise = func(ctx context.Context, _ *provider.Speech, out provider.Sink) error {
			return out.Write(ctx, seconds(4))
		}
		begin(k)
		started := func(said string) bool {
			words <- said
			k.send(microphone(voice))
			k.send(microphone(0))
			k.send(microphone(0))
			return slices.ContainsFunc(k.waiting(), func(m *pb.ConverseResponse) bool { return m.GetSpeechStarted() != nil })
		}
		fast := speak("a", "First I'll stop the server.")
		fast.GetSpeak().Rate = 2
		k.send(fast)
		time.Sleep(300 * time.Millisecond)
		assert.False(t, started("Stop."), "at twice the speed it has read that far")
		assert.False(t, started("Green."))
		assert.False(t, started("Stop."), "with another sound it may all be an echo")
		assert.Contains(t, k.logs.String(), `lacks="no other sound"`)
		k.send(stop("a"))
		k.waiting()
		time.Sleep(2 * justSaid)
		for range 110 {
			k.send(microphone(0))
		}
		k.waiting()
		k.send(speak("b", "First I'll stop the server."))
		time.Sleep(time.Second)
		k.send(played("b", outputRate))
		k.waiting()
		assert.False(t, started("Stop."), "more of it was sent, but it began long ago")
	})
	bubble(t, "ends with a less sure stop while it comes back clean", func(t *testing.T, k *talk) {
		words := make(chan string, 1)
		k.engine.transcribe = func(context.Context, *content.Buffer) (content.Text, error) { return content.NewText(<-words), nil }
		k.engine.sure = 0.4
		begin(k)
		k.send(speak("a", "The build is green."))
		started := func(said string) bool {
			words <- said
			k.send(microphone(voice))
			k.send(microphone(0))
			k.send(microphone(0))
			return slices.ContainsFunc(k.waiting(), func(m *pb.ConverseResponse) bool { return m.GetSpeechStarted() != nil })
		}
		assert.False(t, started("Green."))
		assert.False(t, started("Stop."), "after another sound it may be an echo")
		for range 110 {
			k.send(microphone(0))
		}
		assert.True(t, started("Stop."))
	})
	bubble(t, "goes on after its own stop, however long that takes to write down", func(t *testing.T, k *talk) {
		k.engine.transcribe = func(context.Context, *content.Buffer) (content.Text, error) {
			time.Sleep(2 * justSaid)
			return content.NewText("Stop."), nil
		}
		begin(k)
		k.send(speak("a", "First I'll stop the server."))
		time.Sleep(time.Second) // for it to be read
		k.send(microphone(echoed))
		k.send(microphone(0))
		k.send(microphone(0))
		k.send(played("a", outputRate))
		k.send(speak("b", "The build is green."))
		k.waiting()
		time.Sleep(3 * justSaid)
		for _, m := range k.waiting() {
			assert.Nil(t, m.GetSpeechStarted())
		}
		assert.Contains(t, k.logs.String(), `why="in the reply"`)
	})
	bubble(t, "is held to more only while there is something to hear, and just after", func(t *testing.T, k *talk) {
		begin(k)
		assert.Equal(t, 1, noticed(k, murmur))
		k.send(&pb.ConverseRequest{Kind: &pb.ConverseRequest_DiscardInput{DiscardInput: &pb.DiscardInput{}}})
		k.send(speak("a", "x"))
		k.send(played("a", outputRate))
		k.waiting()
		time.Sleep(400 * time.Millisecond)
		k.send(microphone(murmur))
		assert.Nil(t, k.next().GetSpeechStarted())
		k.waiting()
		time.Sleep(echo)
		assert.Equal(t, 1, noticed(k, murmur))
	})
	bubble(t, "ends it as interrupted, and tells the log how soon it was silent", func(t *testing.T, k *talk) {
		begin(k)
		k.send(speak("a", "MARKER"))
		k.send(speak("b", "MARKER"))
		require.Equal(t, 2, noticed(k, voice))
		time.Sleep(30 * time.Millisecond)
		over := stop("a")
		over.GetStopPlayback().Interruption = &pb.Interruption{Utterance: 1, SilentInMs: 12}
		k.send(over)
		var ends []string
		for _, m := range k.waiting() {
			if e := m.GetPlaybackEnded(); e != nil {
				ends = append(ends, e.GetPlaybackId()+" "+e.GetReason().String())
			}
		}
		assert.NotContains(t, ends, "b PLAYBACK_END_REASON_INTERRUPTED", "the one behind it is kept")
		assert.Contains(t, k.logs.String(), "silent_after=42ms")
		over.GetStopPlayback().Interruption.Utterance = 2
		k.send(over)
		assert.Equal(t, 1, strings.Count(k.logs.String(), "silent_after"), "of no such utterance")
		assert.NotContains(t, k.logs.String(), "MARKER")
	})
	bubble(t, "says so when the reply wasn't all sent", func(t *testing.T, k *talk) {
		k.engine.synthesise = func(ctx context.Context, _ *provider.Speech, out provider.Sink) error {
			return out.Write(ctx, seconds(60))
		}
		begin(k)
		k.send(speak("a", "x"))
		k.waiting()
		over := stop("a")
		over.GetStopPlayback().Interruption = &pb.Interruption{Utterance: 1}
		k.send(over)
		assert.Equal(t, pb.PlaybackEndReason_PLAYBACK_END_REASON_INTERRUPTED, k.next().GetPlaybackEnded().GetReason())
	})
}

func TestAPlayback(t *testing.T) {
	t.Parallel()
	bubble(t, "stays a little ahead of what is heard", func(t *testing.T, k *talk) {
		k.engine.synthesise = func(ctx context.Context, _ *provider.Speech, out provider.Sink) error {
			return out.Write(ctx, seconds(5))
		}
		k.started()
		k.send(speak("a", "x"))
		first := samplesIn(k.waiting())
		assert.Equal(t, 2*outputRate, first)
		k.alive(time.Minute)
		assert.Zero(t, samplesIn(k.waiting()), "however long it takes")
		k.send(played("a", 3*outputRate))
		assert.Zero(t, samplesIn(k.waiting()), "more than was sent isn't believed")
		k.send(played("a", outputRate))
		assert.Equal(t, outputRate, samplesIn(k.waiting()))
		k.send(played("a", 3*outputRate))
		rest := k.waiting()
		assert.Equal(t, 2*outputRate, samplesIn(rest))
		assert.Equal(t, bytes.Repeat([]byte{1, 2}, speechChunk/2), rest[0].GetSpeechAudio().GetPcm())
		assert.Equal(t, pb.PlaybackEndReason_PLAYBACK_END_REASON_FINISHED, rest[len(rest)-1].GetPlaybackEnded().GetReason())
	})
	bubble(t, "counts what is unheard of those before it", func(t *testing.T, k *talk) {
		k.started()
		for _, id := range []string{"a", "b", "c", "d"} {
			k.send(speak(id, "x")) // a second each
		}
		assert.Equal(t, 2*outputRate, samplesIn(k.waiting()))
		k.send(played("a", outputRate))
		assert.Equal(t, outputRate, samplesIn(k.waiting()), "c, for a that was heard")
		k.send(stop("b"))
		assert.Equal(t, outputRate, samplesIn(k.waiting()), "d, for b that never will be")
	})
	bubble(t, "that is stopped sends no more", func(t *testing.T, k *talk) {
		cancelled := make(chan struct{})
		k.engine.synthesise = func(ctx context.Context, _ *provider.Speech, out provider.Sink) error {
			defer close(cancelled)
			_ = out.Write(ctx, seconds(1))
			<-ctx.Done()
			return ctx.Err()
		}
		k.started()
		k.send(speak("a", "x"))
		k.send(speak("b", "x"))
		assert.Equal(t, outputRate, samplesIn(k.waiting()))
		k.send(stop("b"))
		b := k.next().GetPlaybackEnded()
		assert.Equal(t, "b", b.GetPlaybackId(), "even one that is still waiting")
		assert.Equal(t, pb.PlaybackEndReason_PLAYBACK_END_REASON_STOPPED, b.GetReason())
		k.send(stop("a"))
		<-cancelled
		assert.Equal(t, "a", k.next().GetPlaybackEnded().GetPlaybackId())
		k.send(stop("a"))
		k.send(played("a", 5))
		assert.Empty(t, k.waiting(), "nothing follows, b included")
	})
	bubble(t, "that is stopped cancels what is being prepared", func(t *testing.T, k *talk) {
		preparing, cancelled := make(chan struct{}), make(chan struct{})
		k.prepare = prepareFunc(func(ctx context.Context, _ *summary.Source) (content.Text, error) {
			close(preparing)
			<-ctx.Done()
			close(cancelled)
			return content.Text{}, ctx.Err()
		})
		k.started()
		k.send(speak("a", "x"))
		<-preparing
		k.send(stop("a"))
		<-cancelled
		require.Len(t, k.waiting(), 1)
	})
	bubble(t, "is dropped from what is already queued", func(t *testing.T, k *talk) {
		k.out = make(chan any) // the client isn't reading
		k.engine.synthesise = func(ctx context.Context, _ *provider.Speech, out provider.Sink) error {
			return out.Write(ctx, seconds(3))
		}
		k.started()
		k.send(speak("a", "x"))
		k.in <- stop("a")
		synctest.Wait()
		assert.LessOrEqual(t, samplesIn([]*pb.ConverseResponse{k.next()}), speechChunk/2, "the one being sent")
		assert.Equal(t, pb.PlaybackEndReason_PLAYBACK_END_REASON_STOPPED, k.next().GetPlaybackEnded().GetReason())
	})
	bubble(t, "that fails says why, and the next is said", func(t *testing.T, k *talk) {
		k.prepare = prepareFunc(func(_ context.Context, s *summary.Source) (content.Text, error) {
			switch s.Text.Reveal() {
			case "panic":
				panic("MARKER")
			case "refuse":
				return content.Text{}, summary.ErrOptions
			}
			return s.Text, nil
		})
		k.engine.synthesise = func(_ context.Context, s *provider.Speech, _ provider.Sink) error {
			if s.Text.Reveal() == "fail" {
				return errors.New("MARKER")
			}
			return nil
		}
		k.started()
		for text, want := range map[string]string{"panic": "internal", "refuse": "no_such_option", "fail": "internal"} {
			k.send(speak(text, text))
			ended := k.next().GetPlaybackEnded()
			assert.Equal(t, pb.PlaybackEndReason_PLAYBACK_END_REASON_FAILED, ended.GetReason())
			assert.Equal(t, want, ended.GetFailure())
		}
		odd := speak("voice", "x")
		odd.GetSpeak().Voice = "nobody"
		k.send(odd)
		assert.Equal(t, "no_such_voice", k.next().GetPlaybackEnded().GetFailure())
		k.engine.rate = 16000
		k.send(speak("rate", "x"))
		assert.Equal(t, "internal", k.next().GetPlaybackEnded().GetFailure())
		k.engine.rate = outputRate
		k.send(speak("empty", "x"))
		assert.Equal(t, pb.PlaybackEndReason_PLAYBACK_END_REASON_FINISHED, k.next().GetPlaybackEnded().GetReason())
		assert.NotContains(t, k.logs.String(), "MARKER")
	})
	bubble(t, "waits its turn, up to a limit", func(t *testing.T, k *talk) {
		k.started()
		for i := range maxPending + 1 {
			k.send(speak(strings.Repeat("i", i+1), "x"))
		}
		var ends []string
		for _, m := range k.waiting() {
			if e := m.GetPlaybackEnded(); e.GetFailure() != "" {
				ends = append(ends, e.GetFailure())
			}
		}
		assert.Equal(t, []string{"too_many"}, ends)
	})
}

func (k *talk) end() error {
	k.t.Helper()
	select {
	case err := <-k.ended:
		return err
	case <-time.After(time.Hour):
		require.FailNow(k.t, "the stream is still open")
		return nil
	}
}

func TestWhatEndsAStream(t *testing.T) {
	t.Parallel()
	odd := func(id string) *pb.ConverseRequest { return speak(id, "x") }
	for name, messages := range map[string][]*pb.ConverseRequest{
		"no start": {endOfInput()},
		"no mode": {func() *pb.ConverseRequest {
			s := start()
			s.GetStart().Mode = pb.Mode_MODE_UNSPECIFIED
			return s
		}()},
		"an unknown message":  {start(), {}},
		"two starts":          {start(), start()},
		"another format":      {{Kind: &pb.ConverseRequest_Start{Start: &pb.Start{}}}},
		"half a sample":       {start(), audio([]byte{1})},
		"no audio":            {start(), audio(nil)},
		"too much audio":      {start(), audio(make([]byte, maxChunk+2))},
		"no such sensitivity": {start(), sensitivity(99)},
		"no playback id":      {start(), odd("")},
		"a long playback id":  {start(), odd(strings.Repeat("x", maxPlaybackID+1))},
		"no source":           {start(), {Kind: &pb.ConverseRequest_Speak{Speak: &pb.Speak{PlaybackId: "a"}}}},
		"an id in use":        {start(), odd("a"), odd("a")},
	} {
		bubble(t, name, func(t *testing.T, k *talk) {
			k.open()
			for _, m := range messages {
				k.in <- m
			}
			require.ErrorIs(t, k.end(), errBadMessage)
		})
	}
	bubble(t, "the client is done", func(t *testing.T, k *talk) {
		k.started()
		k.in <- io.EOF
		require.NoError(t, k.end())
	})
	bubble(t, "the client goes away, in its own words", func(t *testing.T, k *talk) {
		k.started()
		k.cancel(errors.New("closed: MARKER"))
		err := k.end()
		require.ErrorIs(t, err, rpc.ErrCanceled)
		assert.NotContains(t, err.Error(), "MARKER")
	})
	bubble(t, "the server is stopping", func(t *testing.T, k *talk) {
		k.started()
		k.cancel(rpc.ErrStopping)
		require.ErrorIs(t, k.end(), rpc.ErrStopping)
	})
	bubble(t, "a message that can't be read", func(t *testing.T, k *talk) {
		k.started()
		k.in <- rpc.ErrUnreadable
		require.ErrorIs(t, k.end(), rpc.ErrUnreadable)
	})
	bubble(t, "silence", func(t *testing.T, k *talk) {
		k.started()
		began := time.Now()
		require.ErrorIs(t, k.end(), errSilent)
		assert.Equal(t, 20*time.Second, time.Since(began))
	})
	bubble(t, "a client that stops reading", func(t *testing.T, k *talk) {
		k.out = make(chan any)
		k.started()
		k.alive(time.Minute)
		require.ErrorIs(t, k.end(), errTooSlow)
	})
}

func TestTheStreamLimit(t *testing.T) {
	t.Parallel()
	limits := DefaultLimits()
	bubble(t, "ends an idle stream", func(t *testing.T, k *talk) {
		k.started()
		k.alive(limits.Stream - time.Second)
		assert.Empty(t, k.ended)
		k.alive(2 * time.Second)
		require.ErrorIs(t, k.end(), errStreamLimit)
	})
	bubble(t, "waits for a reply to be heard", func(t *testing.T, k *talk) {
		k.started()
		k.send(speak("a", "x"))
		k.alive(limits.Stream + limits.Grace/2)
		assert.Empty(t, k.ended)
		k.in <- played("a", outputRate)
		require.ErrorIs(t, k.end(), errStreamLimit)
		assert.Less(t, len(k.ended), 1)
	})
	bubble(t, "waits for an utterance, but not for ever", func(t *testing.T, k *talk) {
		k.started()
		k.send(audio(make([]byte, 2)))
		began := time.Now()
		k.alive(limits.Stream + 2*limits.Grace)
		require.ErrorIs(t, k.end(), errStreamLimit)
		assert.Equal(t, limits.Stream+limits.Grace, time.Since(began).Truncate(time.Minute))
	})
}

// Whatever was going on, nothing holds audio or runs once a stream is over.
func TestNothingOutlivesAStream(t *testing.T) {
	t.Parallel()
	bubble(t, "a transcript, a reply and an utterance in progress", func(t *testing.T, k *talk) {
		var buffer *content.Buffer
		k.engine.transcribe = func(ctx context.Context, b *content.Buffer) (content.Text, error) {
			buffer = b
			<-ctx.Done()
			return content.Text{}, ctx.Err()
		}
		k.engine.synthesise = func(ctx context.Context, _ *provider.Speech, out provider.Sink) error {
			return out.Write(ctx, seconds(60))
		}
		k.started()
		k.send(audio(make([]byte, 100)))
		k.send(endOfInput())
		k.send(audio(make([]byte, 100)))
		k.send(speak("a", "x"))
		require.NotNil(t, buffer)
		k.cancel(errors.New("gone"))
		require.Error(t, k.end())
		_, err := buffer.Reader().Read(make([]byte, 1))
		require.ErrorIs(t, err, content.ErrDiscarded)
		// synctest fails the test if a goroutine is left.
	})
}
