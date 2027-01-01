package listening_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/listening"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/session"
)

const (
	rate = 1000 // so that a sample is a millisecond
	// The test's detector takes 20 ms at a time.
	frame = 20
)

// engine is every provider at once. Its audio is one repeated byte: 0 is
// silence, p and q barely speech, and anything else speech.
type engine struct {
	name       string
	finished   func(*content.Buffer) (bool, error)
	transcribe func(ctx context.Context, r *provider.Recording) (*provider.Transcription, error)
	detect     func() error
	push       func(pcm []byte) error
	// hangs is the kind of detector that never answers.
	hangs   config.Kind
	streams atomic.Int32 // open now
	closed  atomic.Bool
}

func (*engine) Ready(context.Context) error { return nil }
func (e *engine) Close() error              { e.closed.Store(true); return nil }

func (e *engine) Transcribe(ctx context.Context, r *provider.Recording) (*provider.Transcription, error) {
	return e.transcribe(ctx, r)
}

// stuck waits for ctx to end if kind is what hangs.
func (e *engine) stuck(ctx context.Context, kind config.Kind) error {
	if e.hangs != kind {
		return nil
	}
	<-ctx.Done()
	return ctx.Err()
}

func (e *engine) EndOfTurn(ctx context.Context, audio *content.Buffer) (bool, error) {
	if err := e.stuck(ctx, config.TurnDetection); err != nil {
		return false, err
	}
	return e.finished(audio)
}

func (e *engine) Detect(content.Format) (provider.SpeechStream, error) {
	if e.detect != nil {
		if err := e.detect(); err != nil {
			return nil, err
		}
	}
	e.streams.Add(1)
	return &stream{e: e}, nil
}

type stream struct {
	e    *engine
	seen []byte
}

func (*stream) Frame() int     { return frame }
func (s *stream) Close() error { s.e.streams.Add(-1); return nil }

func (s *stream) Push(ctx context.Context, pcm []byte) (frames []float64, _ error) {
	if err := s.e.stuck(ctx, config.SpeechDetection); err != nil {
		return nil, err
	}
	if s.e.push != nil {
		if err := s.e.push(pcm); err != nil {
			return nil, err
		}
	}
	s.seen = append(s.seen, pcm...)
	for len(s.seen) >= frame*2 {
		likely := 0.01
		if bytes.Count(s.seen[:frame*2], []byte{0}) < frame {
			likely = 0.9
		}
		if s.seen[frame] == 'q' {
			likely = 0.4 // between the threshold and what ends speech
		}
		if s.seen[frame] == 'p' {
			likely = 0.2
		}
		frames = append(frames, likely)
		s.seen = s.seen[frame*2:]
	}
	return frames, nil
}

// spelled is audio as letters, one for each 100 ms of the same sound: "aa_b"
// for a, a pause and b. It is what the engine "transcribes" to.
func spelled(b *content.Buffer) string {
	pcm := make([]byte, b.Len())
	_, _ = b.Reader().Read(pcm)
	var s strings.Builder
	for i := 0; i < len(pcm); {
		n := i
		for n < len(pcm) && pcm[n] == pcm[i] {
			n++
		}
		letter := pcm[i]
		if letter == 0 {
			letter = '_'
		}
		s.WriteString(strings.Repeat(string(letter), (n-i+100)/200))
		i = n
	}
	return s.String()
}

// source is a service whose set a test can replace.
type source struct {
	set *provider.Set
	err error
}

func (s *source) Acquire() (*provider.Set, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.set.Acquire()
}

const everything = `
vocabulary: [Slop Voice]
selected: {transcription: a, speech_detection: a, turn_detection: a}
transcription: {a: {adapter: e, model: m}}
speech_detection: {a: {adapter: e, model: m}}
turn_detection: {a: {adapter: e, model: m}}
`

func newEngine(name string) *engine {
	return &engine{
		name:     name,
		finished: func(*content.Buffer) (bool, error) { return true, nil },
		transcribe: func(_ context.Context, r *provider.Recording) (*provider.Transcription, error) {
			return &provider.Transcription{Text: content.NewText(spelled(r.Audio))}, nil
		},
	}
}

func (e *engine) set(t *testing.T, yaml string) *provider.Set {
	t.Helper()
	build := func(context.Context, *config.Profile) (provider.Provider, error) { return e, nil }
	r := provider.Registry{
		"e":   {Info: config.AdapterInfo{Kinds: config.Kinds(), Local: true}, New: build},
		"far": {Info: config.AdapterInfo{Kinds: config.Kinds()}, New: build},
	}
	c, err := config.Parse([]byte(yaml), &config.Source{Adapters: r.Infos()})
	require.NoError(t, err)
	set, err := (&provider.Builder{Registry: r}).Build(t.Context(), c, nil)
	require.NoError(t, err)
	return set
}

// desk is a listener, with the test as its microphone and its audience.
type desk struct {
	t      *testing.T
	engine *engine
	source *source
	clock  *clock.Fake
	logs   bytes.Buffer
	*listening.Listener

	mu     sync.Mutex
	events []string
	onSaid func() // as a transcript is told
	bar    *listening.Bar
	over   []*listening.Overheard // each sound that may be an order
	heard  int64
	since  []time.Duration // of each TurnEnded
	sounds []*listening.Sound
}

func (d *desk) note(format string, a ...any) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.events = append(d.events, fmt.Sprintf(format, a...))
}

func (d *desk) Heard(samples int64, _ bool)   { d.mu.Lock(); defer d.mu.Unlock(); d.heard = samples }
func (d *desk) SpeechStarted(utterance int64) { d.note("started %d", utterance) }
func (d *desk) TurnEnded(utterance, last int64, since time.Duration) {
	d.note("ended %d at %d", utterance, last)
	d.since = append(d.since, since)
}
func (d *desk) Undetected(err error)              { d.note("undetected %s", provider.ReasonOf(err)) }
func (d *desk) Failed(utterance int64, err error) { d.note("failed %d: %v", utterance, err) }
func (d *desk) Discarded(utterance int64)         { d.note("discarded %d", utterance) }
func (*desk) Settled()                            {}
func (d *desk) Transcribed(utterance int64, said *provider.Transcription, sound *listening.Sound) {
	d.sounds = append(d.sounds, sound)
	if d.onSaid != nil {
		d.onSaid()
	}
	d.note("said %d: %s", utterance, said.Text.Reveal())
}

// told is what has happened since it was last called.
func (d *desk) told() []string {
	synctest.Wait()
	d.mu.Lock()
	defer d.mu.Unlock()
	was := d.events
	d.events = nil
	return was
}

// say is spelled the other way round.
func (d *desk) say(letters string) {
	d.t.Helper()
	for _, l := range []byte(letters) {
		if l == '_' {
			l = 0
		}
		// Not in step with the detector's frames.
		for _, n := range []int{33, 33, 34} {
			require.NoError(d.t, d.Hear(bytes.Repeat([]byte{l}, n*2)))
			synctest.Wait()
		}
	}
}

func listen(t *testing.T, mode listening.Mode, yaml string, f func(t *testing.T, d *desk)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		d := &desk{t: t, engine: newEngine("first"), clock: clock.NewFake(time.Now())}
		d.source = &source{set: d.engine.set(t, yaml)}
		log := slog.New(slog.NewTextHandler(&d.logs, nil))
		s := session.New(&session.Options{Logger: log})
		d.Listener = listening.New(&listening.Options{
			Source: d.source, Session: s, Logger: log, Mode: mode, Format: content.Format{SampleRate: rate}, Backlog: 2 * time.Second, Events: d, Clock: d.clock,
			Bar: func() *listening.Bar { return d.bar },
			Orders: func(o *listening.Overheard) func(*provider.Transcription) *listening.Verdict {
				d.over = append(d.over, o)
				return func(said *provider.Transcription) *listening.Verdict {
					if strings.Contains(said.Text.Reveal(), "s") {
						return &listening.Verdict{Sure: 0.754}
					}
					return &listening.Verdict{Not: "no order", Sure: 0.254, Maybe: strings.Contains(said.Text.Reveal(), "m"), Log: []any{"lacks", "s"}}
				}
			},
		})
		// A session's microphone runs at 16 kHz, and limits are in time: here
		// an utterance may be 80 minutes long.
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { defer close(done); d.Run(ctx) }()
		f(t, d)
		cancel()
		s.Close()
		<-done
		assert.Zero(t, d.engine.streams.Load(), "every detector stream is closed")
		assert.NotContains(t, d.logs.String(), "aaa")
		if d.source.set != nil {
			require.NoError(t, d.source.set.Close())
			assert.True(t, d.engine.closed.Load(), "nothing keeps the providers")
		}
	})
}

func TestHandsFree(t *testing.T) {
	t.Parallel()
	run := func(name string, f func(t *testing.T, d *desk)) {
		t.Run(name, func(t *testing.T) { t.Parallel(); listen(t, listening.HandsFree, everything, f) })
	}
	run("a turn is found in an open microphone, with what led up to it", func(t *testing.T, d *desk) {
		d.say("______a")
		assert.Equal(t, []string{"started 1"}, d.told(), "before it is over")
		d.say("aaa_")
		assert.Empty(t, d.told(), "too short a pause to ask about")
		d.say("__")
		assert.Equal(t, []string{"ended 1 at 1000", "said 1: ___aaaa__"}, d.told())
		d.say("___bbb___")
		assert.Equal(t, []string{"started 2", "ended 2 at 1900", "said 2: ___bbb__"}, d.told())
		assert.True(t, d.Idle())
		assert.Equal(t, int64(2200), d.heard)
	})
	run("how much speech there was, and how loud, is told with the words", func(t *testing.T, d *desk) {
		// A click before it isn't its speech.
		require.NoError(t, d.Hear(bytes.Repeat([]byte{'x'}, 60*2)))
		d.say("___")
		d.say("aa_a_aaa___")
		d.say("bbbb___")
		d.say("aa__")
		require.NoError(t, d.End())
		d.told()
		require.Len(t, d.sounds, 3)
		// Each letter is 100 ms of samples that all have its byte twice.
		loudness := func(letter int) float64 { return 20 * math.Log10(float64(letter*257)/(1<<15)) }
		for i, want := range []listening.Sound{{Speech: 600 * time.Millisecond, Level: loudness('a')}, {Speech: 400 * time.Millisecond, Level: loudness('b')}, {Speech: 200 * time.Millisecond, Level: loudness('a')}} {
			assert.Equal(t, want.Speech, d.sounds[i].Speech)
			assert.InDelta(t, want.Level, d.sounds[i].Level, 0.01)
		}
	})
	run("a pause for thought doesn't end a turn", func(t *testing.T, d *desk) {
		var asked []string
		d.engine.finished = func(b *content.Buffer) (bool, error) {
			asked = append(asked, spelled(b))
			return strings.Contains(spelled(b), "c"), nil
		}
		d.say("aaa__________")
		assert.Equal(t, []string{"started 1"}, d.told())
		assert.False(t, d.Idle())
		d.say("bb_____ccc")
		assert.Empty(t, d.told())
		d.say("___")
		assert.Equal(t, []string{"ended 1 at 2300", "said 1: aaa__________bb_____ccc__"}, d.told())
		assert.Equal(t, []string{
			"aaa__", "aaa___", "aaa____", "aaa____", "aaa__________bb__", "aaa__________bb___", "aaa__________bb____", "aaa__________bb____", "aaa__________bb_____ccc__",
		}, asked, "a few times in each pause")
	})
	run("a turn that was misjudged ends once the silence shows it", func(t *testing.T, d *desk) {
		d.engine.finished = func(b *content.Buffer) (bool, error) { return strings.HasSuffix(spelled(b), "____"), nil }
		d.say("aaa___")
		assert.Equal(t, []string{"started 1"}, d.told())
		d.say("__")
		assert.Equal(t, []string{"ended 1 at 300", "said 1: aaa____"}, d.told())
	})
	run("a long enough silence ends one all the same", func(t *testing.T, d *desk) {
		d.engine.finished = func(*content.Buffer) (bool, error) { return false, nil }
		d.say("aaa" + strings.Repeat("_", 29))
		assert.Equal(t, []string{"started 1"}, d.told())
		d.say("__")
		assert.Equal(t, []string{"ended 1 at 300", "said 1: aaa" + strings.Repeat("_", 30)}, d.told())
	})
	run("a voice that drops goes on, but can't begin a turn", func(t *testing.T, d *desk) {
		d.say("qqqqq")
		assert.Empty(t, d.told())
		d.say("aaqqqqqa___")
		assert.Equal(t, []string{"started 1", "ended 1 at 1300", "said 1: qqqaaqqqqqa__"}, d.told())
	})
	run("a click isn't speech", func(t *testing.T, d *desk) {
		for range 5 {
			require.NoError(t, d.Hear(bytes.Repeat([]byte{'x'}, 60*2)))
			d.say("___")
		}
		require.NoError(t, d.End())
		assert.Empty(t, d.told())
	})
	run("turning the microphone off ends a turn", func(t *testing.T, d *desk) {
		d.say("aaa")
		require.NoError(t, d.End())
		assert.Equal(t, []string{"started 1", "ended 1 at 300", "said 1: aaa"}, d.told())
		d.say("bbb___")
		assert.Equal(t, []string{"started 2", "ended 2 at 600", "said 2: bbb__"}, d.told())
	})
	run("one discarded has no transcript, and the last keeps its own", func(t *testing.T, d *desk) {
		answer := make(chan struct{})
		d.engine.transcribe = func(_ context.Context, r *provider.Recording) (*provider.Transcription, error) {
			said := spelled(r.Audio)
			<-answer
			return &provider.Transcription{Text: content.NewText(said)}, nil
		}
		d.say("aaa___bb")
		require.NoError(t, d.Discard())
		assert.Equal(t, []string{"started 1", "ended 1 at 300", "started 2", "discarded 2"}, d.told())
		close(answer)
		assert.Equal(t, []string{"said 1: aaa__"}, d.told())
		require.NoError(t, d.Discard())
		assert.Equal(t, []string{"discarded 0"}, d.told())
		d.say("ccc___")
		assert.Equal(t, []string{"started 3", "ended 3 at 1100", "said 3: ccc__"}, d.told(), "nothing of the one dropped")
	})
	run("nothing is said after a discard is answered", func(t *testing.T, d *desk) {
		d.onSaid = func() {
			require.NoError(t, d.Discard())
			time.Sleep(time.Second) // the discard would be answered by now
		}
		d.say("aaa__")
		time.Sleep(2 * time.Second)
		assert.Equal(t, []string{"started 1", "ended 1 at 300", "said 1: aaa__", "discarded 0"}, d.told())
	})
	run("a failure costs one utterance", func(t *testing.T, d *desk) {
		finished := d.engine.finished
		d.engine.finished = func(*content.Buffer) (bool, error) { return false, errors.New("aaa") }
		d.say("aaa___")
		assert.Equal(t, []string{"started 1", "failed 1: turn_detection provider a: internal"}, d.told())
		assert.True(t, d.Idle())
		d.engine.finished = finished
		d.engine.transcribe = func(context.Context, *provider.Recording) (*provider.Transcription, error) { panic("aaa") }
		d.say("aaa___")
		assert.Equal(t, []string{"started 2", "ended 2 at 900", "failed 2: transcription provider a: internal"}, d.told())
	})
	run("without its ears it waits for the microphone to be turned off", func(t *testing.T, d *desk) {
		d.engine.push = func([]byte) error { return errors.New("aaa") }
		d.say("aaa")
		assert.Equal(t, []string{"failed 0: speech_detection provider a: internal"}, d.told(), "once")
		d.engine.push = nil
		d.say("bbb___")
		assert.Empty(t, d.told())
		require.NoError(t, d.End())
		d.say("ccc___")
		assert.Equal(t, []string{"started 1", "ended 1 at 1200", "said 1: ccc__"}, d.told())
		d.say("dd")
		d.engine.push = func([]byte) error { return errors.New("aaa") }
		d.say("d")
		assert.Equal(t, []string{"started 2", "failed 2: speech_detection provider a: internal", "failed 0: speech_detection provider a: internal"}, d.told())
		require.NoError(t, d.Discard())
		assert.Equal(t, []string{"discarded 0"}, d.told())
	})
	run("a detector that can't start is a failure", func(t *testing.T, d *desk) {
		d.engine.detect = func() error { return errors.New("aaa") }
		d.say("aaa")
		assert.Equal(t, []string{"failed 0: speech_detection provider a: internal"}, d.told())
	})
	run("a reload takes effect between turns", func(t *testing.T, d *desk) {
		old, oldSet := d.engine, d.source.set
		d.say("___aa")
		next := newEngine("second")
		next.transcribe = func(context.Context, *provider.Recording) (*provider.Transcription, error) {
			return &provider.Transcription{Text: content.NewText("second")}, nil
		}
		d.engine, d.source.set = next, next.set(t, everything)
		require.NoError(t, oldSet.Close())
		d.say("a")
		assert.False(t, old.closed.Load(), "a turn keeps what it began with")
		d.say("___")
		assert.Equal(t, []string{"started 1", "ended 1 at 600", "said 1: ___aaa__"}, d.told())
		d.say("_")
		assert.True(t, old.closed.Load(), "an open microphone in silence doesn't hold on to it")
		assert.Zero(t, old.streams.Load())
		d.say("_bbb___")
		assert.Equal(t, []string{"started 2", "ended 2 at 1400", "said 2: second"}, d.told())
	})
	run("too many waiting is a failure", func(t *testing.T, d *desk) {
		d.engine.transcribe = func(ctx context.Context, _ *provider.Recording) (*provider.Transcription, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		for range 17 {
			d.say("aaa___")
		}
		all := d.told()
		assert.Equal(t, "failed 17: "+listening.ErrTooMany.Error(), all[len(all)-1])
	})
	run("nor may anything else", func(t *testing.T, d *desk) {
		judging, release := make(chan struct{}), make(chan struct{})
		d.engine.finished = func(*content.Buffer) (bool, error) { close(judging); <-release; return true, nil }
		for _, l := range "aaa__" {
			pcm := make([]byte, 200)
			if l == 'a' {
				pcm = bytes.Repeat([]byte("a"), 200)
			}
			require.NoError(t, d.Hear(pcm))
		}
		<-judging
		var err error
		for i := 0; err == nil && i < 10_000; i++ {
			err = d.End()
		}
		require.ErrorIs(t, err, listening.ErrBehind)
		require.ErrorIs(t, d.Discard(), listening.ErrBehind)
		close(release)
	})
	run("audio may not pile up", func(t *testing.T, d *desk) {
		hold := make(chan struct{})
		d.engine.push = func([]byte) error { <-hold; return nil }
		second := bytes.Repeat([]byte{'a'}, rate*2)
		require.NoError(t, d.Hear(second))
		synctest.Wait()
		require.NoError(t, d.Hear(second))
		require.NoError(t, d.Hear(second))
		require.ErrorIs(t, d.Hear(second[:2]), listening.ErrBehind)
		close(hold)
	})
}

func TestGivesUpOnADetectorThatTakesTooLong(t *testing.T) {
	t.Parallel()
	const timeout = 2 * time.Second // the detectors' default
	for name, c := range map[string]struct {
		hangs   config.Kind
		say     string
		before  []string
		timeout string
	}{
		"speech": {config.SpeechDetection, "a", nil, "failed 0: speech_detection provider a: timeout"},
		"turn":   {config.TurnDetection, "aaa__", []string{"started 1"}, "failed 1: turn_detection provider a: timeout"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			listen(t, listening.HandsFree, everything, func(t *testing.T, d *desk) {
				d.engine.hangs = c.hangs
				d.say(c.say)
				assert.Equal(t, c.before, d.told())
				d.clock.Advance(timeout - 1)
				assert.Empty(t, d.told(), "not yet")
				d.clock.Advance(1)
				assert.Equal(t, []string{c.timeout}, d.told())
			})
		})
	}
}

func TestABar(t *testing.T) {
	t.Parallel()
	run := func(name string, f func(t *testing.T, d *desk)) {
		t.Run(name, func(t *testing.T) { t.Parallel(); listen(t, listening.HandsFree, everything, f) })
	}
	const faint = "\x01" // -42 dB, and as likely to be speech as any other
	run("asks for longer speech, and keeps all of it", func(t *testing.T, d *desk) {
		d.bar = &listening.Bar{MinSpeech: 400 * time.Millisecond, Level: -60}
		d.say("aaa____")
		assert.Empty(t, d.told())
		d.say("_bbb")
		assert.Empty(t, d.told())
		d.say("bb")
		assert.Equal(t, []string{"started 1"}, d.told())
		d.say("___")
		assert.Equal(t, []string{"ended 1 at 1300", "said 1: aaa_____bbbbb__"}, d.told())
	})
	run("puts up with a dip in the middle, and keeps the start", func(t *testing.T, d *desk) {
		d.bar = &listening.Bar{MinSpeech: 400 * time.Millisecond, Level: -60}
		d.say("____aaa_a")
		assert.Empty(t, d.told())
		d.say("a")
		assert.Equal(t, []string{"started 1"}, d.told())
		d.say("___")
		assert.Contains(t, strings.Join(d.told(), " "), "_aaa_aa__")
	})
	run("asks for louder speech", func(t *testing.T, d *desk) {
		d.bar = &listening.Bar{Level: -40}
		d.say(strings.Repeat(faint, 20))
		assert.Empty(t, d.told())
		d.say("a")
		assert.Equal(t, []string{"started 1"}, d.told())
		d.say(strings.Repeat(faint, 5) + "___")
		assert.Contains(t, d.told(), "ended 1 at 2600", "it may drop once it has begun")
	})
	run("asks for likelier speech", func(t *testing.T, d *desk) {
		d.bar = &listening.Bar{Threshold: 0.95, Level: -60}
		d.say("aaaaa")
		assert.Empty(t, d.told())
	})
	run("lets nothing through when closed, until it is lifted", func(t *testing.T, d *desk) {
		d.bar = &listening.Bar{Closed: true, Level: -60}
		d.say("aaaaa")
		assert.Empty(t, d.told())
		d.bar = nil
		d.say("a")
		assert.Equal(t, []string{"started 1"}, d.told())
		d.bar = &listening.Bar{Closed: true, Level: -60}
		d.say("a___")
		assert.Contains(t, d.told(), "ended 1 at 700", "nor does it end what has begun")
	})
	run("asks for no less than the profile", func(t *testing.T, d *desk) {
		d.bar = &listening.Bar{Level: -60}
		require.NoError(t, d.Hear(bytes.Repeat([]byte{'a'}, 60*2)))
		d.say("___qqqq")
		assert.Empty(t, d.told())
	})
}

// An "s" is the order here.
func TestAnOrderTooShortForTheBar(t *testing.T) {
	t.Parallel()
	bar := &listening.Bar{MinSpeech: 400 * time.Millisecond, Level: -40, Order: 90 * time.Millisecond}
	const faint = "\x01"
	run := func(name, yaml string, f func(t *testing.T, d *desk)) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			listen(t, listening.HandsFree, yaml, func(t *testing.T, d *desk) { d.bar = bar; f(t, d) })
		})
	}
	run("is heard once it is over", everything, func(t *testing.T, d *desk) {
		d.say("____ss")
		assert.Empty(t, d.told())
		d.say("__")
		assert.Equal(t, []string{"started 1", "ended 1 at 600", "said 1: ____ss_"}, d.told())
		assert.Equal(t, 200*time.Millisecond, d.sounds[0].Speech.Round(100*time.Millisecond))
		d.say("___aaaaa___")
		assert.Contains(t, d.told(), "started 2", "and the next is heard as ever")
	})
	run("is told apart from what came before it", everything, func(t *testing.T, d *desk) {
		var before []time.Duration
		var of []string
		d.engine.transcribe = func(_ context.Context, r *provider.Recording) (*provider.Transcription, error) {
			before, of = append(before, r.Before), append(of, spelled(r.Audio))
			return &provider.Transcription{Text: content.NewText("other")}, nil
		}
		d.say("____ss___")
		d.say(strings.Repeat("_", 40) + "ss___")
		d.say("aaaaa______")
		require.Len(t, before, 3)
		for i, r := range of[:2] {
			letters := strings.Index(r, "ss")
			assert.Equal(t, time.Duration(letters)*100*time.Millisecond, before[i].Round(100*time.Millisecond), "%s", r)
		}
		assert.Equal(t, 400*time.Millisecond, before[0])
		assert.Greater(t, before[1], before[0], "as much as was kept")
		assert.Zero(t, before[2], "an utterance is all of it speech")
	})
	run("is nobody's business if it is anything else", everything, func(t *testing.T, d *desk) {
		d.say("aa___bb___")
		assert.Empty(t, d.told())
		assert.Contains(t, d.logs.String(), `why="no order" sure=0.25`)
	})
	run("isn't looked for in what is too quiet, too short or too long", everything, func(t *testing.T, d *desk) {
		var asked atomic.Int32
		d.engine.transcribe = func(context.Context, *provider.Recording) (*provider.Transcription, error) {
			asked.Add(1)
			return &provider.Transcription{Text: content.NewText("s")}, nil
		}
		d.say(strings.Repeat(faint, 2) + "___")
		assert.Contains(t, d.logs.String(), `why="too quiet"`)
		require.NoError(t, d.Hear(bytes.Repeat([]byte{'s'}, 40*2)))
		d.say("___")
		assert.Contains(t, d.logs.String(), `why="too short"`)
		d.say("qq___")
		assert.Contains(t, d.logs.String(), `why="not speech" likely=0.4`)
		d.say("pqp___pp___")
		assert.Equal(t, 2, strings.Count(d.logs.String(), `why="not speech" likely=0.4`), "the highest of it")
		assert.Contains(t, d.logs.String(), `why="not speech" likely=0.2`, "and of it alone")
		logged := d.logs.Len()
		d.bar = &listening.Bar{Closed: true, Level: -40, MinSpeech: bar.MinSpeech, Order: bar.Order}
		d.say("ss___")
		require.NoError(t, d.Hear(bytes.Repeat([]byte{'s'}, 40*2)))
		d.say("___")
		d.bar = &listening.Bar{MinSpeech: bar.MinSpeech, Level: -40}
		d.say("ss___")
		assert.Empty(t, d.told())
		assert.Zero(t, asked.Load())
		assert.Equal(t, logged, d.logs.Len(), "a bar that lets nothing through, or no orders, has nothing to explain")
	})
	run("is logged a few times for each reply, and then counted", everything, func(t *testing.T, d *desk) {
		lines := func(of string) int { return strings.Count(d.logs.String(), of) }
		d.say(strings.Repeat("qq__", 12))
		assert.Equal(t, 5, lines("not speech"))
		d.bar = nil
		d.say("_")
		assert.Equal(t, 1, lines(`count=7 why="not speech"`))
		d.bar = bar
		d.say("qq__aaaaa___")
		assert.Equal(t, 7, lines("not speech"), "it starts over with each")
		assert.Equal(t, 1, lines("count="))
		d.say(strings.Repeat("qq__", 7) + "ss___")
		assert.Equal(t, 1, lines(`count=2 why="not speech"`), "an order ends a reply too")
	})
	run("comes over a clean reply unless another was as loud in the 10 s before", everything, func(t *testing.T, d *desk) {
		pause := func(seconds int) { d.say(strings.Repeat("_", 10*seconds)) }
		d.say("aa___")
		pause(4)
		d.say("aa___" + strings.Repeat(faint, 2) + "___qq___")
		pause(8)
		d.say("aa___")
		pause(11)
		d.say("aa___")
		var clean []bool
		for _, o := range d.over {
			clean = append(clean, o.Clean)
			assert.InDelta(t, 20*math.Log10(float64('a')*257/(1<<15)), o.Level, 0.01)
		}
		assert.Equal(t, []bool{true, false, false, true}, clean)
		assert.Contains(t, d.logs.String(), "clean=true")
	})
	run("comes alone if every other was maybe an order", everything, func(t *testing.T, d *desk) {
		const second = "__________"
		last := func() *listening.Overheard { return d.over[len(d.over)-1] }
		d.say("mm___" + second + "mm___")
		assert.True(t, last().Lone)
		assert.False(t, last().Clean)
		d.say(second + "aa___" + second + "mm___")
		assert.False(t, last().Lone)
		d.say(strings.Repeat(second, 11) + "mm___")
		assert.True(t, last().Lone, "that was long ago")
		d.say(second + "ss___" + second + "mm___")
		assert.True(t, last().Lone, "nor does one that was taken for an order count")
		assert.Contains(t, d.logs.String(), "lacks=s")
		d.bar = nil
		d.say("_")
		d.bar = bar
		d.say(second + "mm__")
		assert.Equal(t, 1320*time.Millisecond, last().Into)
		assert.Contains(t, d.logs.String(), "into=1.32s")
		// The word and then silence, all at once: the end of the word is that much older.
		require.NoError(t, d.Hear(append(bytes.Repeat([]byte{'m'}, 2*200), make([]byte, 2*1000)...)))
		synctest.Wait()
		assert.Equal(t, 880*time.Millisecond, d.clock.Now().Sub(last().At))
	})
	run("comes over a quiet reply if only maybe orders came over it in 3 s", everything, func(t *testing.T, d *desk) {
		const second = "__________"
		quiet := func(before string) bool {
			d.bar = nil
			d.say(second)
			d.bar = bar
			d.say(before + "aa___")
			return d.over[len(d.over)-1].Quiet
		}
		assert.False(t, quiet(second+"mm___"), "it has only begun")
		assert.True(t, quiet(second+second+second+"_"))
		assert.True(t, quiet(second+second+"mm___"+second))
		assert.False(t, d.over[len(d.over)-1].Still)
		assert.True(t, quiet(second+second+"qmm___"+second), "the start of that word")
		assert.True(t, quiet(second+second+"qm_m___"+second), "and with a dip in it")
		assert.True(t, quiet(second+second+"q_mm___"+second), "and just before it")
		assert.False(t, quiet(second+second+"qq___mm___"+second), "a noise before it")
		assert.False(t, quiet(second+second+"mm___qq___"+second), "a noise after it")
		assert.False(t, quiet(second+second+"bb___"+second), "another word")
	})
	run("comes over a still reply once that has gone on for 3 s without a loud sound", everything, func(t *testing.T, d *desk) {
		const second = "__________"
		still := func(before string) bool {
			d.bar = nil
			d.say(second)
			d.bar = bar
			d.say(before + "aa___")
			return d.over[len(d.over)-1].Still
		}
		assert.False(t, still(second+second), "it has only begun")
		assert.True(t, still(second+second+second+"_"))
		for name, sound := range map[string]string{"speech": "aa___", "too short": "a___", "not speech": "qq___", "a long noise": "qqqqqqqqqqqq___"} {
			assert.False(t, still(second+second+sound+second+second), name)
			assert.True(t, still(sound+second+second+second+"_"), name)
		}
		d.bar = nil
		d.say(second)
		d.bar = bar
		d.say(second + second)
		require.NoError(t, d.Hear(bytes.Repeat([]byte{'q'}, 40*2)))
		d.say(second + second + "aa___")
		assert.True(t, d.over[len(d.over)-1].Still, "a click")
		assert.True(t, still(second+second+strings.Repeat(faint, 2)+second+"_"), "a faint echo is no louder than that")
		assert.True(t, still(second+second+second+"q"), "the start of the word itself")
		d.bar = nil
		d.say(second)
		d.bar = bar
		d.say(second + second + second + "qa_a___")
		assert.True(t, d.over[len(d.over)-1].Still, "a dip in the word is part of it too")
		assert.False(t, still(second+second+"aaaaa"+second+second), "somebody talked")
		d.bar = bar
		d.say(second + second + second + "_")
		require.NoError(t, d.Discard())
		d.say(second + "aa___")
		assert.False(t, d.over[len(d.over)-1].Still, "the microphone was off")
		assert.Contains(t, d.logs.String(), "still=true")
	})
	run("goes unheard if the engine fails, and nobody is told", everything, func(t *testing.T, d *desk) {
		d.engine.transcribe = func(context.Context, *provider.Recording) (*provider.Transcription, error) {
			return nil, errors.New("no")
		}
		d.say("ss___")
		assert.Contains(t, d.logs.String(), `why=failed`)
		for range 9 {
			d.say("________________________ss___")
		}
		assert.Equal(t, 5, strings.Count(d.logs.String(), `why=failed`))
		d.engine.transcribe = func(context.Context, *provider.Recording) (*provider.Transcription, error) {
			return &provider.Transcription{Text: content.NewText("s")}, nil
		}
		d.say("ss___")
		assert.Equal(t, []string{"started 1", "ended 1 at 26800", "said 1: s"}, d.told())
	})
	run("is dropped when somebody goes on", everything, func(t *testing.T, d *desk) {
		dropped := make(chan struct{})
		d.engine.transcribe = func(ctx context.Context, r *provider.Recording) (*provider.Transcription, error) {
			if r.Audio.Len() < 2*900 {
				<-ctx.Done()
				close(dropped)
				return nil, ctx.Err()
			}
			return &provider.Transcription{Text: content.NewText("all of it")}, nil
		}
		d.say("ss__")
		d.say("aaaaaa")
		<-dropped
		d.say("___")
		assert.Equal(t, []string{"started 1", "ended 1 at 1000", "said 1: all of it"}, d.told())
	})
	run("is dropped with the microphone", everything, func(t *testing.T, d *desk) {
		dropped := make(chan struct{})
		d.engine.transcribe = func(ctx context.Context, _ *provider.Recording) (*provider.Transcription, error) {
			<-ctx.Done()
			close(dropped)
			return nil, ctx.Err()
		}
		d.say("ss__")
		require.NoError(t, d.Discard())
		<-dropped
		assert.Equal(t, []string{"discarded 0"}, d.told())
	})
	run("is looked for a few times at once, and then now and then", everything, func(t *testing.T, d *desk) {
		var asked atomic.Int32
		d.engine.transcribe = func(context.Context, *provider.Recording) (*provider.Transcription, error) {
			asked.Add(1)
			return &provider.Transcription{Text: content.NewText("a")}, nil
		}
		d.say(strings.Repeat("aa__", 50)) // 20 s
		synctest.Wait()
		assert.InDelta(t, 4+20/2, asked.Load(), 1)
		assert.Contains(t, d.logs.String(), `why="too many"`)
	})
	run("never leaves this machine", strings.Replace("local_only: false\n"+everything, "transcription: {a: {adapter: e, model: m}}", "transcription: {a: {adapter: far, model: m, endpoint: \"https://api.example/v1\", sends_off_host: true}}", 1), func(t *testing.T, d *desk) {
		var asked atomic.Int32
		d.engine.transcribe = func(context.Context, *provider.Recording) (*provider.Transcription, error) {
			asked.Add(1)
			return &provider.Transcription{Text: content.NewText("s")}, nil
		}
		require.NoError(t, d.Choose(&session.Choice{Consents: []string{"transcription>api.example"}}))
		d.say("ss__")
		assert.Empty(t, d.told())
		assert.Zero(t, asked.Load())
		assert.Contains(t, d.logs.String(), `why="not local"`)
	})
}

func TestALowThresholdStillHearsSilence(t *testing.T) {
	t.Parallel()
	yaml := strings.Replace(everything, "speech_detection: {a: {adapter: e, model: m}}", "speech_detection: {a: {adapter: e, model: m, threshold: 0.15}}", 1)
	listen(t, listening.HandsFree, yaml, func(t *testing.T, d *desk) {
		d.say("aaa___")
		assert.Contains(t, d.told(), "said 1: aaa__")
	})
}

func TestAnOpenMicrophoneNeedsItsDetectors(t *testing.T) {
	t.Parallel()
	const transcription = "selected: {transcription: a}\ntranscription: {a: {adapter: e, model: m}}\n"
	const speech = "selected: {transcription: a, speech_detection: a}\ntranscription: {a: {adapter: e, model: m}}\nspeech_detection: {a: {adapter: e, model: m}}\n"
	for name, c := range map[string]struct {
		mode listening.Mode
		yaml string
		want string
	}{
		"hands-free without speech detection": {listening.HandsFree, transcription, "failed 0: provider: no such profile for speech_detection"},
		"hands-free without turn detection":   {listening.HandsFree, speech, "failed 0: provider: no such profile for turn_detection"},
		"dictation without speech detection":  {listening.Dictation, transcription, "failed 0: provider: no such profile for speech_detection"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			listen(t, c.mode, c.yaml, func(t *testing.T, d *desk) {
				d.say("aaa")
				assert.Equal(t, []string{c.want}, d.told())
			})
		})
	}
	t.Run("push-to-talk works with neither", func(t *testing.T) {
		t.Parallel()
		listen(t, listening.PushToTalk, transcription, func(t *testing.T, d *desk) {
			d.say("___")
			require.NoError(t, d.End())
			assert.Equal(t, []string{"ended 1 at -1", "said 1: ___"}, d.told())
		})
	})
}

func TestPushToTalk(t *testing.T) {
	t.Parallel()
	run := func(name string, f func(t *testing.T, d *desk)) {
		t.Run(name, func(t *testing.T) { t.Parallel(); listen(t, listening.PushToTalk, everything, f) })
	}
	run("the button alone ends an utterance", func(t *testing.T, d *desk) {
		d.say("_aa" + strings.Repeat("_", 40) + "b_")
		assert.Empty(t, d.told())
		require.NoError(t, d.End())
		assert.Equal(t, []string{"ended 1 at 4400", "said 1: _aa" + strings.Repeat("_", 40) + "b_"}, d.told())
		require.NoError(t, d.End())
		assert.Empty(t, d.told())
	})
	run("it says how long ago the last speech arrived", func(t *testing.T, d *desk) {
		d.say("aa") // the clock stands still while it is heard
		d.told()
		d.clock.Advance(300 * time.Millisecond)
		// Speech and then silence, all at once: the speech is that much older.
		require.NoError(t, d.Hear(append(bytes.Repeat([]byte{'a'}, 2*100), make([]byte, 2*400)...)))
		d.told()
		d.clock.Advance(50 * time.Millisecond)
		require.NoError(t, d.End())
		d.told()
		assert.Equal(t, []time.Duration{450 * time.Millisecond}, d.since)
	})
	run("silence isn't transcribed", func(t *testing.T, d *desk) {
		d.engine.transcribe = func(context.Context, *provider.Recording) (*provider.Transcription, error) {
			return &provider.Transcription{Text: content.NewText("Thank you.")}, nil
		}
		d.say("_____")
		require.NoError(t, d.End())
		assert.Equal(t, []string{"ended 1 at -1", "said 1: "}, d.told())
	})
	run("a failing detector doesn't matter", func(t *testing.T, d *desk) {
		d.say("a")
		d.engine.push = func([]byte) error { return errors.New("aaa") }
		d.say("aa")
		require.NoError(t, d.End())
		assert.Equal(t, []string{"undetected internal", "ended 1 at -1", "said 1: aaa"}, d.told())
		assert.Contains(t, d.logs.String(), "speech detection failed")
	})
	run("letting go of the button elsewhere drops it", func(t *testing.T, d *desk) {
		d.say("aaa")
		require.NoError(t, d.Discard())
		d.say("bbb")
		require.NoError(t, d.End())
		assert.Equal(t, []string{"discarded 1", "ended 2 at 600", "said 2: bbb"}, d.told())
	})
	run("one that can't start fails once", func(t *testing.T, d *desk) {
		d.source.err = errors.New("no")
		d.say("aaa")
		d.source.err = nil
		d.say("aaa")
		require.NoError(t, d.End())
		assert.Equal(t, []string{"failed 1: no"}, d.told())
	})
	run("one that failed can be discarded", func(t *testing.T, d *desk) {
		d.source.err = errors.New("no")
		d.say("a")
		require.NoError(t, d.Discard())
		assert.Equal(t, []string{"failed 1: no", "discarded 0"}, d.told())
	})
	run("the vocabulary goes with it", func(t *testing.T, d *desk) {
		var got string
		d.engine.transcribe = func(_ context.Context, r *provider.Recording) (*provider.Transcription, error) {
			got = r.Vocabulary[0].Reveal()
			return &provider.Transcription{}, nil
		}
		d.say("a")
		require.NoError(t, d.End())
		d.told()
		assert.Equal(t, "Slop Voice", got)
	})
}

func TestAChoiceIsForWhatIsSaidAfterIt(t *testing.T) {
	t.Parallel()
	listen(t, listening.PushToTalk, "selected: {transcription: a}\ntranscription: {a: {adapter: e, model: m}}", func(t *testing.T, d *desk) {
		telling, told := make(chan struct{}), make(chan struct{})
		d.onSaid = sync.OnceFunc(func() { close(telling); <-told })
		d.say("a")
		require.NoError(t, d.End())
		<-telling
		// The listener is busy, so all of this waits.
		require.NoError(t, d.Hear(bytes.Repeat([]byte{'b'}, 200)))
		require.NoError(t, d.Choose(&session.Choice{Profile: "missing"}))
		require.NoError(t, d.End())
		close(told)
		assert.Equal(t, []string{"ended 1 at -1", "said 1: a", "ended 2 at -1", "said 2: b"}, d.told())
		d.say("c")
		assert.Equal(t, []string{"failed 3: " + provider.ErrNotOffered.Error() + " for transcription"}, d.told())
	})
}

func TestOnlyAShortUtteranceMayBeAnOrder(t *testing.T) {
	t.Parallel()
	for mode, end := range map[listening.Mode]func(*desk){
		listening.HandsFree:  func(d *desk) { d.say("_____") },
		listening.PushToTalk: func(d *desk) { require.NoError(d.t, d.End()) },
		listening.Dictation:  func(d *desk) { require.NoError(d.t, d.End()) },
	} {
		for speech, short := range map[string]bool{"aaaaaa": true, strings.Repeat("a", 12): true, strings.Repeat("a", 14): false} {
			t.Run(fmt.Sprintf("mode %d, %d00 ms", mode, len(speech)), func(t *testing.T) {
				t.Parallel()
				listen(t, mode, everything, func(t *testing.T, d *desk) {
					heard := make(chan []string, 1)
					d.engine.transcribe = func(_ context.Context, r *provider.Recording) (*provider.Transcription, error) {
						heard <- r.Orders
						return &provider.Transcription{Text: content.NewText("")}, nil
					}
					d.say("_" + speech)
					end(d)
					if short && mode != listening.Dictation {
						assert.Contains(t, <-heard, "Stop")
					} else {
						assert.Empty(t, <-heard)
					}
				})
			})
		}
	}
}

func TestDictation(t *testing.T) {
	t.Parallel()
	run := func(name string, f func(t *testing.T, d *desk)) {
		t.Run(name, func(t *testing.T) { t.Parallel(); listen(t, listening.Dictation, everything, f) })
	}
	run("comes in pieces, and no pause ends it", func(t *testing.T, d *desk) {
		d.engine.finished = func(*content.Buffer) (bool, error) { panic("a dictation has no turns") }
		d.say("aaa_____bb________")
		assert.Equal(t, []string{"started 1", "said 1: aaa_____bb_______"}, d.told())
		d.say(strings.Repeat("_", 100) + "ccc")
		assert.Equal(t, []string{"started 2"}, d.told())
		require.NoError(t, d.End())
		assert.Equal(t, []string{"ended 2 at 12100", "said 2: ___ccc"}, d.told())
	})
	run("can end in silence", func(t *testing.T, d *desk) {
		d.say("aaa__________")
		require.NoError(t, d.End())
		assert.Equal(t, []string{"started 1", "said 1: aaa_______", "ended 1 at 300"}, d.told())
		d.say("___")
		require.NoError(t, d.End())
		assert.Equal(t, []string{"ended 0 at -1"}, d.told())
	})
	run("is told of its end even when nothing can be heard any more", func(t *testing.T, d *desk) {
		d.say("aaa________")
		d.engine.push = func([]byte) error { return errors.New("aaa") }
		d.say("a")
		require.NoError(t, d.End())
		assert.Equal(t, []string{"started 1", "said 1: aaa_______", "failed 0: speech_detection provider a: internal", "ended 1 at 300"}, d.told())
	})
	run("cuts a long piece at a shorter pause", func(t *testing.T, d *desk) {
		d.say(strings.Repeat("a", 190) + "___")
		assert.Equal(t, []string{"started 1"}, d.told())
		d.say(strings.Repeat("a", 10) + "___")
		assert.Len(t, d.told(), 1)
	})
	run("discarding drops every piece without a transcript", func(t *testing.T, d *desk) {
		d.say("aaa________")
		assert.Equal(t, []string{"started 1", "said 1: aaa_______"}, d.told())
		d.engine.transcribe = func(ctx context.Context, _ *provider.Recording) (*provider.Transcription, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		d.say("bbb________cc")
		require.NoError(t, d.Discard())
		assert.Equal(t, []string{"started 2", "started 3", "discarded 2", "discarded 3"}, d.told())
		assert.True(t, d.Idle())
	})
}
