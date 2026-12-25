// Package metrics counts and times what Slop Voice does, for Prometheus and
// what reads its format. Nothing said, and nobody's name for anything, can
// get in: every label's values are a fixed list.
package metrics

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/devices"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/service"
)

// ErrRefused means a page reported a turn that can't be true.
var ErrRefused = errors.New("metrics: a turn can't have taken that long")

// Input is how the microphone was used.
type Input string

const (
	PushToTalk Input = "push_to_talk"
	HandsFree  Input = "hands_free"
	Dictation  Input = "dictation"
)

// Opening is why a stream was opened.
type Opening int

const (
	// First begins a session.
	First Opening = iota
	// Renewal is the planned move to another stream.
	Renewal
	// Recovery comes after a loss.
	Recovery
)

// Ending is why a stream ended.
type Ending string

const (
	Closed     Ending = "closed" // the page was done with it
	Lost       Ending = "lost"   // the connection went
	Silent     Ending = "silent"
	TooSlow    Ending = "too_slow"
	Limit      Ending = "limit"
	BadMessage Ending = "bad_message"
	Refused    Ending = "refused"
	Stopping   Ending = "stopping"
	Broken     Ending = "failed"
)

// Heard is what became of an utterance.
type Heard string

const (
	Transcribed  Heard = "transcribed"
	NothingHeard Heard = "nothing_heard"
	Unheard      Heard = "failed"
	Discarded    Heard = "discarded"
)

// Stray is why nobody may have said an utterance.
type Stray string

const (
	Brief  Stray = "brief"
	MadeUp Stray = "made_up"
)

// Stages of a turn that aren't a provider's.
const (
	Listening = "listening"
	Speaking  = "speaking"
)

// Outcome is how a page says that a turn went.
type Outcome string

const (
	// Spoken turns alone are timed as a whole.
	Spoken Outcome = "spoken"
	// AwaitedUser is one that a person held up: by being asked about the
	// transcript, or by talking when the reply came.
	AwaitedUser Outcome = "awaited_user"
	// AwaitedSpeech is one whose reply waited for other speech to end.
	AwaitedSpeech Outcome = "awaited_speech"
	NotSpoken     Outcome = "not_spoken"
)

const (
	// other stands for a value that isn't on a label's list.
	other = "other"

	longestStep = 10 * time.Minute
	longestWait = 24 * time.Hour
)

var (
	inputs   = []Input{PushToTalk, HandsFree, Dictation}
	turning  = []Input{PushToTalk, HandsFree}
	endings  = []Ending{Closed, Lost, Silent, TooSlow, Limit, BadMessage, Refused, Stopping, Broken}
	heards   = []Heard{Transcribed, NothingHeard, Unheard, Discarded}
	outcomes = []Outcome{Spoken, AwaitedUser, AwaitedSpeech, NotSpoken}
	strayed  = []Stray{Brief, MadeUp}
	states   = []service.State{service.Unconfigured, service.Loading, service.Ready, service.Failed}
	stages   = append(kinds(), Listening, Speaking)
	// reasons are a provider's, and the voice API's own.
	reasons = append(provider.Reasons(), "loading", "no_such_profile", "too_long", "too_many", "consent_needed", "no_such_voice", "no_such_option")

	// The targets are boundaries, so that the share of turns within one is
	// exact: 0.3, 0.5, 1, 1.5 and 2.5 seconds.
	// Most words nobody said come from under 0.4 s of speech.
	speeches = []float64{0.1, 0.2, 0.25, 0.3, 0.4, 0.5, 0.7, 1, 1.5, 2, 3, 5, 10, 30, 60}
	steps    = []float64{0.05, 0.1, 0.15, 0.2, 0.25, 0.3, 0.4, 0.5, 0.75, 1, 1.25, 1.5, 2, 2.5, 3, 4, 6, 10, 30}
	waits    = []float64{1, 2.5, 5, 10, 20, 30, 60, 120, 300, 600, 1200, 1800, 3600, 7200}
)

func kinds() (all []string) {
	for _, k := range config.Kinds() {
		all = append(all, string(k))
	}
	return all
}

// Options are what a scrape looks up. Each may be left out.
type Options struct {
	Readiness func(context.Context) *service.Readiness
	Cards     *devices.Finder
	// Proc is where procfs is mounted. Default /proc.
	Proc string
}

// Metrics is one service's.
type Metrics struct {
	registry *prometheus.Registry

	active                                               prometheus.Gauge
	sessions, utterances, strays, turns, ended, failures *prometheus.CounterVec
	renewals, reconnections, interruptions, distrust     prometheus.Counter

	turnDetection, transcription, toPrompt, agentWait, toAudio, overhead, speech *prometheus.HistogramVec
	summary, firstAudio, audible                                                 prometheus.Histogram
}

// New is a service's metrics, with nothing counted yet.
func New(o *Options) *Metrics {
	m := &Metrics{registry: prometheus.NewRegistry()}
	m.count()
	m.time()
	m.zero()
	m.registry.MustRegister(&resources{usage: newUsage(o.Proc), cards: o.Cards})
	if o.Readiness != nil {
		m.registry.MustRegister(&readiness{ask: o.Readiness})
	}
	return m
}

func (m *Metrics) count() {
	counter := func(name, help string) prometheus.Counter {
		c := prometheus.NewCounter(prometheus.CounterOpts{Name: name, Help: help})
		m.registry.MustRegister(c)
		return c
	}
	counters := func(name, help string, labels ...string) *prometheus.CounterVec {
		c := prometheus.NewCounterVec(prometheus.CounterOpts{Name: name, Help: help}, labels)
		m.registry.MustRegister(c)
		return c
	}
	m.active = prometheus.NewGauge(prometheus.GaugeOpts{Name: "slop_voice_active_streams", Help: "Voice streams open now. A renewal briefly has two."})
	m.registry.MustRegister(m.active)
	m.sessions = counters("slop_voice_sessions_total", "Voice sessions begun. Changing to hands-free or back begins one.", "input")
	m.renewals = counter("slop_voice_renewals_total", "Planned moves to another stream, before the last one's time is up.")
	m.reconnections = counter("slop_voice_reconnections_total", "Streams opened again after a loss.")
	m.ended = counters("slop_voice_streams_ended_total", "Streams ended, by why. lost, silent and too_slow are disconnections.", "reason")
	m.utterances = counters("slop_voice_utterances_total", "Things said to the microphone, by what became of them.", "input", "outcome")
	m.strays = counters("slop_voice_stray_utterances_total", "Transcripts of what nobody may have said, by why. The page doesn't send one unasked.", "input", "reason")
	m.interruptions = counter("slop_voice_interruptions_total", "Playbacks that someone talked over.")
	m.failures = counters("slop_voice_failures_total", "Failures, by the stage of a turn and a fixed reason.", "stage", "reason")
	m.turns = counters("slop_voice_browser_turns_total", "Spoken prompts whose turn is over, as the page saw it end.", "input", "outcome")
	m.distrust = counter("slop_voice_browser_reports_refused_total", "Reports from a page that can't be true, or that no utterance accounts for.")
}

func (m *Metrics) time() {
	timing := func(name, help string, buckets []float64, labels ...string) *prometheus.HistogramVec {
		h := prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: name, Help: help, Buckets: buckets}, labels)
		m.registry.MustRegister(h)
		return h
	}
	one := func(name, help string) prometheus.Histogram {
		h := prometheus.NewHistogram(prometheus.HistogramOpts{Name: name, Help: help, Buckets: steps})
		m.registry.MustRegister(h)
		return h
	}
	m.turnDetection = timing("slop_voice_server_turn_detection_seconds", "From the last spoken sound reaching the server to the end of the turn. With push-to-talk the button decides when that is.", steps, "input")
	m.transcription = timing("slop_voice_server_transcription_seconds", "From the end of the turn to its transcript.", steps, "input")
	m.speech = timing("slop_voice_utterance_speech_seconds", "How much speech there was in what was written down, without the pauses.", speeches, "input")
	m.summary = one("slop_voice_server_summary_seconds", "Putting an agent's reply into words to say.")
	m.firstAudio = one("slop_voice_server_first_audio_seconds", "From giving the synthesiser its text to sending the first of its audio.")
	m.audible = one("slop_voice_browser_synthesis_to_audio_seconds", "From giving the synthesiser its text to the page being heard. It includes the request's way to the server.")
	m.toPrompt = timing("slop_voice_browser_speech_to_prompt_seconds", "From the last spoken sound to the page sending the prompt.", steps, "input")
	m.agentWait = timing("slop_voice_browser_agent_wait_seconds", "From sending the prompt to the page having the whole reply: the agent's own time.", waits, "input")
	m.toAudio = timing("slop_voice_browser_reply_to_audio_seconds", "From the page having the whole reply to the page being heard.", steps, "input")
	m.overhead = timing("slop_voice_browser_overhead_seconds", "What voice adds to a turn: speech to prompt and reply to audio, without the agent's time.", steps, "input")
}

// zero has the series there from the start: a counter that appears at 1 has
// no increase to see.
func (m *Metrics) zero() {
	for _, in := range inputs {
		m.sessions.WithLabelValues(string(in))
		m.speech.WithLabelValues(string(in))
		for _, h := range heards {
			m.utterances.WithLabelValues(string(in), string(h))
		}
	}
	for _, in := range turning {
		for _, s := range strayed {
			m.strays.WithLabelValues(string(in), string(s))
		}
		for _, h := range []*prometheus.HistogramVec{m.turnDetection, m.transcription, m.toPrompt, m.agentWait, m.toAudio, m.overhead} {
			h.WithLabelValues(string(in))
		}
		for _, o := range outcomes {
			m.turns.WithLabelValues(string(in), string(o))
		}
	}
	for _, s := range stages {
		for _, r := range reasons {
			m.failures.WithLabelValues(s, string(r))
		}
	}
	for _, e := range endings {
		m.ended.WithLabelValues(string(e))
	}
}

// StreamConnected and StreamGone bracket a connection.
func (m *Metrics) StreamConnected() { m.active.Inc() }

// StreamGone is StreamConnected's other half.
func (m *Metrics) StreamGone() { m.active.Dec() }

// StreamOpened counts a stream that has said what it is for.
func (m *Metrics) StreamOpened(why Opening, in Input) {
	switch why {
	case Renewal:
		m.renewals.Inc()
	case Recovery:
		m.reconnections.Inc()
	default:
		m.sessions.WithLabelValues(listed(inputs, in)).Inc()
	}
}

// StreamEnded counts one that was opened.
func (m *Metrics) StreamEnded(why Ending) { m.ended.WithLabelValues(listed(endings, why)).Inc() }

// TurnDetected is how long after the last spoken sound a turn ended.
func (m *Metrics) TurnDetected(in Input, took time.Duration) {
	if slices.Contains(turning, in) {
		m.turnDetection.WithLabelValues(string(in)).Observe(took.Seconds())
	}
}

// TranscriptReady is how long a turn's transcript took.
func (m *Metrics) TranscriptReady(in Input, took time.Duration) {
	if slices.Contains(turning, in) {
		m.transcription.WithLabelValues(string(in)).Observe(took.Seconds())
	}
}

// Utterance counts one that is over.
func (m *Metrics) Utterance(in Input, what Heard) {
	m.utterances.WithLabelValues(listed(inputs, in), listed(heards, what)).Inc()
}

// SpeechHeard is how much speech one had in it.
func (m *Metrics) SpeechHeard(in Input, lasted time.Duration) {
	if slices.Contains(inputs, in) {
		m.speech.WithLabelValues(string(in)).Observe(lasted.Seconds())
	}
}

// Strayed counts one that nobody may have said.
func (m *Metrics) Strayed(in Input, why Stray) {
	m.strays.WithLabelValues(listed(inputs, in), listed(strayed, why)).Inc()
}

// Summarised is how long a reply took to put into words.
func (m *Metrics) Summarised(took time.Duration) { m.summary.Observe(took.Seconds()) }

// FirstAudio is how long the synthesiser took to say anything.
func (m *Metrics) FirstAudio(took time.Duration) { m.firstAudio.Observe(took.Seconds()) }

// Audible is how long it took until that was heard.
func (m *Metrics) Audible(took time.Duration) {
	if took < 0 || took > longestStep {
		m.distrust.Inc()
		return
	}
	m.audible.Observe(took.Seconds())
}

// Interrupted counts a playback that someone talked over.
func (m *Metrics) Interrupted() { m.interruptions.Inc() }

// Failed counts a failure of a stage: a config.Kind, Listening or Speaking.
func (m *Metrics) Failed(stage string, reason provider.Reason) {
	m.failures.WithLabelValues(listed(stages, stage), listed(reasons, reason)).Inc()
}

// Turn is what a page says of one. A step that it couldn't time is nil.
type Turn struct {
	Input                         Input
	Outcome                       Outcome
	ToPrompt, AgentWait, ToSpeech *time.Duration
}

// TurnOver takes a page's account of a turn, all of it or none.
func (m *Metrics) TurnOver(t *Turn) error {
	possible := func(took *time.Duration, longest time.Duration) bool {
		return took == nil || (*took >= 0 && *took <= longest)
	}
	if !slices.Contains(turning, t.Input) || !slices.Contains(outcomes, t.Outcome) ||
		!possible(t.ToPrompt, longestStep) || !possible(t.ToSpeech, longestStep) || !possible(t.AgentWait, longestWait) {
		m.Distrust()
		return ErrRefused
	}
	in := string(t.Input)
	m.turns.WithLabelValues(in, string(t.Outcome)).Inc()
	if t.AgentWait != nil {
		m.agentWait.WithLabelValues(in).Observe(t.AgentWait.Seconds())
	}
	if t.Outcome != Spoken {
		return nil // the rest has more in it than voice's own time
	}
	if t.ToPrompt != nil {
		m.toPrompt.WithLabelValues(in).Observe(t.ToPrompt.Seconds())
	}
	if t.ToSpeech != nil {
		m.toAudio.WithLabelValues(in).Observe(t.ToSpeech.Seconds())
	}
	if t.ToPrompt != nil && t.ToSpeech != nil {
		m.overhead.WithLabelValues(in).Observe((*t.ToPrompt + *t.ToSpeech).Seconds())
	}
	return nil
}

// Distrust counts a report that isn't believed.
func (m *Metrics) Distrust() { m.distrust.Inc() }

// listed is v, if it is one of all.
func listed[T ~string](all []T, v T) string {
	if slices.Contains(all, v) {
		return string(v)
	}
	return other
}
