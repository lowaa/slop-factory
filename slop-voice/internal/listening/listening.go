// Package listening follows a microphone: where an utterance begins, where
// its speaker has finished rather than paused to think, and what was said.
package listening

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lowaa/go-server-kit/clock"

	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/session"
)

// Mode is how the microphone is used.
type Mode int

const (
	// PushToTalk makes one utterance of everything up to End.
	PushToTalk Mode = iota + 1
	// HandsFree finds the turns in an open microphone's audio.
	HandsFree
	// Dictation has the microphone open until End, and cuts what is said
	// into pieces at pauses. None of them ends the dictation.
	Dictation
)

const (
	// maxPending is how many transcripts may be wanted at once.
	maxPending = 16
	// maxQueued bounds what is waiting whatever it is: ends and discards have
	// no audio to count.
	maxQueued = 4096
	// lead is the audio kept from before speech was noticed: it starts
	// quietly.
	lead = 300 * time.Millisecond
	// Text reads better in whole sentences, so a dictation is cut at longer
	// pauses than a turn is judged at, until a piece gets long.
	dictationPause = 700 * time.Millisecond
	longPiece      = 20 * time.Second
	// orderly is the most speech there is in an order of a word or two, however
	// slowly it is said.
	orderly = 1200 * time.Millisecond
	// quieter is how far below the threshold speech must fall to have
	// stopped. Without it a voice near the threshold would flicker.
	quieter = 0.15
)

// askAgain is how long a pause has become when turn detection is asked once
// more. It hears the silence too, so that it can change its mind, and a turn
// it misjudged at first needn't wait for MaxPause. The last leaves time for an
// answer within 500 ms: later ones end hardly any more turns, and cut into
// pauses for thought (accuracy/README.md).
var askAgain = []time.Duration{300 * time.Millisecond, 370 * time.Millisecond, 440 * time.Millisecond}

// orders are what an engine is told to expect of a short utterance. It has
// little else to go by, and hears "stop" as "start" or "top" without them.
var orders = []string{"Stop", "Cancel", "Be quiet"}

var (
	// ErrBehind means more is sent than is listened to.
	ErrBehind = errors.New("listening: too much is waiting")
	// ErrTooMany means too many transcripts are being waited for.
	ErrTooMany = errors.New("listening: too many transcripts are waiting")
)

// Events is told what is heard. Utterances count from 1. Each ends with one
// of Transcribed, Failed and Discarded. All calls come from Run.
type Events interface {
	// Heard says how many samples have been listened to so far. End has all
	// set: nothing before it is still waiting.
	Heard(samples int64, all bool)
	// SpeechStarted isn't called for push-to-talk.
	SpeechStarted(utterance int64)
	// TurnEnded gives the sample after the last speech, or -1 if there was
	// none or no detector to hear it. A dictation's comes at End alone, and
	// always, with 0 for the utterance if there was none. since is how long
	// ago that speech arrived, if there was any.
	TurnEnded(utterance, lastSpeech int64, since time.Duration)
	// Transcribed has nil for how it sounded if there was no detector to hear it.
	Transcribed(utterance int64, said *provider.Transcription, sound *Sound)
	// Undetected is push-to-talk's speech detection failing. The utterance goes
	// on without it.
	Undetected(err error)
	// Failed with 0 means nothing can be heard until End or Discard.
	Failed(utterance int64, err error)
	// Discarded answers Discard, with 0 if there was nothing to drop.
	Discarded(utterance int64)
	// Settled says that Idle may have changed.
	Settled()
}

// Options configures New. All but Bar and Clock are required.
type Options struct {
	Source  provider.Source
	Session *session.Session
	Logger  *slog.Logger
	Mode    Mode
	Format  content.Format
	// Backlog is how much audio may wait to be listened to.
	Backlog time.Duration
	Events  Events
	// Clock measures the detectors' Timeouts; the wall clock when nil.
	Clock clock.Clock
	// Bar is asked, hands-free alone, as long as nobody is speaking. Nil
	// leaves it to the profile, as does an answer of nil.
	Bar func() *Bar
	// Orders is asked as a sound too short for the bar ends, and what it answers
	// tells whether the words of it are an order all the same. Nil is for never.
	Orders func(*Overheard) func(*provider.Transcription) *Verdict
}

// Overheard is a sound over a reply that was too short for the bar.
type Overheard struct {
	Sound
	// Clean: no other sound as loud came over the reply lately, so this one is
	// hardly its echo.
	Clean bool
	// Still: the reply has been going on for a while, and nothing as loud as the bar
	// asks has come over it, speech or a noise of an order's length, so it leaves no
	// echo to speak of.
	Still bool
	// Lone: the other sounds as loud that came over the reply lately were all taken
	// for the user's order, or for what may have been one.
	Lone bool
	// Quiet is Still but for those.
	Quiet bool
	// Into is how long the reply has been going on.
	Into time.Duration
	// From is when it began to arrive, and At when its end had, which may be a while
	// before it was noticed.
	From, At time.Time
}

// Verdict is whether words are an order.
type Verdict struct {
	Not  string  // why they aren't, for the log, or "" if they are
	Sure float64 // how sure the engine was of the words, from 0 to 1
	// Maybe: it isn't taken for an order, but is as much like one as the user's.
	Maybe bool
	Log   []any // more to say of it in the log: numbers and causes, never words
}

// Listener is one microphone. Run does the listening; the rest only leaves
// it something to do.
type Listener struct {
	Options
	calling *provider.Caller
	work    sync.WaitGroup
	pending atomic.Int32

	mu      sync.Mutex
	queue   []*command
	waiting int // bytes of audio in queue
	busy    bool
	added   chan struct{}

	// The rest is Run's alone.
	ear      *ear
	recent   *recent
	speech   *speech
	aside    *speech // too short for the bar, being transcribed
	asides   allowance
	loud     []*loud        // the latest sounds that were loud enough for one
	since    int64          // where the reply began, or somebody last stopped talking
	noises   []int64        // where the latest sounds loud enough for the bar ended, speech or not
	left     map[string]int // the sounds over this reply left alone unheard, by why
	pieces   []*speech      // of the dictation in progress, being transcribed
	number   int64
	received int64
	last     int64 // the sample after the last speech since off, or -1
	lastAt   time.Time
	arrived  time.Time // when what is being listened to did
	deaf     bool
	choice   *session.Choice // for the next utterance; nil is the selected profile
}

type action int

const (
	hear action = iota
	end
	discard
	choose
	transcribed
)

type command struct {
	action action
	pcm    []byte
	at     time.Time // when pcm arrived
	choice *session.Choice
	// A transcript comes the same way as what the client asks, so that one is
	// either told before a discard is answered or not at all.
	speech *speech
	said   *provider.Transcription
	err    error
}

// speech is an utterance. It has no audio once it has failed: the rest of it
// is then ignored.
type speech struct {
	number  int64
	audio   *session.Utterance
	sound   *Sound
	settled bool // it has been told how it ended
	// An aside's last speech, and whether its words are an order.
	last   int64
	lastAt time.Time
	over   *Overheard
	loud   *loud
	judge  func(*provider.Transcription) *Verdict
}

// loud is where a sound was that may have been an order. maybe: it was one, or as
// much like one as the user's.
type loud struct {
	from, at int64
	maybe    bool
}

// settle is for whoever is about to tell it, and false if that has been done.
func (s *speech) settle() bool {
	was := s.settled
	s.settled = true
	return !was
}

// New is a listener that has heard nothing.
func New(o *Options) *Listener {
	l := &Listener{
		Options: *o, added: make(chan struct{}, 1), recent: &recent{}, last: -1,
	}
	l.Clock = clock.Or(o.Clock)
	l.calling = &provider.Caller{Logger: o.Logger, Clock: l.Clock}
	return l
}

// Hear takes a copy of the microphone's next audio, in whole samples.
func (l *Listener) Hear(pcm []byte) error {
	return l.add(&command{action: hear, pcm: append([]byte(nil), pcm...), at: l.Clock.Now()})
}

// End says the microphone is off. What was being said is transcribed.
func (l *Listener) End() error { return l.add(&command{action: end}) }

// Discard is End, but drops what was being said.
func (l *Listener) Discard() error { return l.add(&command{action: discard}) }

// Choose is how to transcribe what is said after it. It waits its turn behind
// the audio already here, which may be going to another machine.
func (l *Listener) Choose(want *session.Choice) error {
	return l.add(&command{action: choose, choice: want})
}

func (l *Listener) add(c *command) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.queue) >= maxQueued || (len(c.pcm) > 0 && l.waiting+len(c.pcm) > l.bytes(l.Backlog)) {
		clear(c.pcm)
		return ErrBehind
	}
	l.enqueue(c)
	return nil
}

func (l *Listener) enqueue(c *command) {
	l.queue = append(l.queue, c)
	l.waiting += len(c.pcm)
	select {
	case l.added <- struct{}{}:
	default:
	}
}

// next takes the first command, or nil if there is none.
func (l *Listener) next() *command {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.queue) == 0 {
		l.busy = l.speech != nil
		return nil
	}
	c := l.queue[0]
	l.queue[0] = nil
	l.queue = l.queue[1:]
	l.waiting -= len(c.pcm)
	l.busy = true
	return c
}

// Idle reports whether nobody is speaking and nothing said is still to be
// transcribed.
func (l *Listener) Idle() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.queue) == 0 && !l.busy && l.pending.Load() == 0
}

// Run listens until ctx ends, and lets go of everything.
func (l *Listener) Run(ctx context.Context) {
	defer l.work.Wait()
	defer func() {
		for c := l.next(); c != nil; c = l.next() {
			clear(c.pcm)
		}
		l.recent.clear()
		l.closeEar()
	}()
	for ctx.Err() == nil {
		c := l.next()
		if c == nil {
			l.Events.Settled()
			select {
			case <-ctx.Done():
			case <-l.added:
			}
			continue
		}
		switch c.action {
		case hear:
			l.hear(ctx, c.pcm, c.at)
			clear(c.pcm)
			l.Events.Heard(l.received, false)
		case end:
			l.Events.Heard(l.received, true)
			l.end(ctx)
		case discard:
			l.discard()
		case choose:
			l.choice = c.choice
		case transcribed:
			l.transcribed(c)
		}
	}
}

func (l *Listener) hear(ctx context.Context, pcm []byte, at time.Time) {
	if l.Mode == PushToTalk {
		if l.speech == nil {
			l.press()
		}
	} else if !l.deaf && l.speech == nil {
		if err := l.refresh(); err != nil {
			l.goDeaf(err)
		}
	}
	// In steps that each complete at most one frame, so that a turn can end
	// anywhere in pcm.
	for len(pcm) > 0 {
		n := len(pcm)
		if l.ear != nil && l.ear.stream != nil {
			n = min(n, l.ear.left)
		}
		// The end of pcm is what arrived then: the rest is older.
		l.arrived = at.Add(-lasting((len(pcm)-n)/content.BytesPerSample, l.Format))
		l.listen(ctx, pcm[:n])
		pcm = pcm[n:]
	}
}

// listen takes audio in and acts on what it completes.
func (l *Listener) listen(ctx context.Context, pcm []byte) {
	l.received += int64(len(pcm) / content.BytesPerSample)
	bar := l.bar()
	if l.speech != nil {
		l.record(pcm)
	} else if !l.deaf {
		l.keep(pcm, bar)
	}
	if l.ear == nil || l.ear.stream == nil {
		return
	}
	heard, err := l.ear.push(ctx, l.Clock, pcm, bar)
	if l.ear.speaking && l.ear.quiet == 0 && heard {
		l.last, l.lastAt = l.received, l.arrived
	}
	switch {
	case ctx.Err() != nil:
	case err != nil && l.Mode == PushToTalk:
		// The button says where the utterance ends, so this can be done without.
		l.Logger.Warn("speech detection failed", "profile", l.ear.hearing.Name, "reason", provider.ReasonOf(err))
		l.Events.Undetected(err)
		l.ear.closeStream()
	case err != nil:
		l.goDeaf(err)
	case heard && l.Mode != PushToTalk:
		l.step(ctx, bar)
	}
}

// bar is what it takes to begin an utterance now, if more than usual.
func (l *Listener) bar() *Bar {
	if l.Bar == nil || l.speech != nil || l.Mode != HandsFree {
		return nil
	}
	return l.Bar()
}

// keep has pcm at hand, in case it turns out that somebody was speaking.
func (l *Listener) keep(pcm []byte, bar *Bar) {
	began := l.ear.hearing.MinSpeech
	if bar != nil {
		// Twice, as it takes longer with dips in it.
		began = max(began, 2*bar.MinSpeech) + apart
	}
	l.recent.add(pcm, l.bytes(lead+began))
}

// step follows an open microphone by one frame.
func (l *Listener) step(ctx context.Context, bar *Bar) {
	e := l.ear
	if l.speech == nil {
		if e.speaking {
			l.begin()
		} else {
			l.overhear(ctx, bar)
		}
		return
	}
	if e.quiet == 0 {
		return
	}
	quiet := lasting(e.quiet, l.Format)
	switch {
	case l.speech.audio == nil:
		if quiet >= e.hearing.Pause {
			l.forget() // it failed, and now it is over
		}
	case l.Mode == Dictation:
		if quiet >= dictationPause || (quiet >= e.hearing.Pause && l.length(l.speech) >= longPiece) {
			l.finish(ctx)
		}
	case quiet >= e.judging.MaxPause:
		l.endTurn(ctx)
	case e.due(quiet):
		e.asked = quiet
		done, err := l.finished(ctx)
		if err != nil {
			l.fail(err)
			l.forget()
		} else if done {
			l.endTurn(ctx)
		}
	}
}

// finished asks whether the turn is over, or its speaker is thinking.
func (l *Listener) finished(ctx context.Context) (done bool, err error) {
	e := l.ear
	err = l.calling.Call(e.judging, func() (err error) {
		ctx, cancel := provider.WithTimeout(ctx, l.Clock, e.judging)
		defer cancel()
		done, err = e.judge.EndOfTurn(ctx, l.speech.audio.Audio())
		return err
	})
	return done, err
}

// overhear looks at what was too little to talk over a reply, and has it
// transcribed if it may be an order. Most of it is the reply's own echo, so
// nobody is told of it unless it is one.
func (l *Listener) overhear(ctx context.Context, bar *Bar) {
	near, faint, unlike := l.ear.near.take(), l.ear.faint.take(), l.ear.unlike.take()
	if bar == nil || l.Orders == nil {
		l.unlogged()
		l.restart()
		return
	}
	still, quiet := l.still(bar, near, unlike)
	if bar.orderly(faint) {
		l.leave(faint, "too quiet")
	}
	if bar.orderly(unlike) {
		l.leave(unlike, "not speech", "likely", hundredths(l.ear.unlike.reached))
	}
	if !bar.orderly(near) {
		if near != nil && !bar.Closed && near.Speech < bar.Order {
			l.leave(near, "too short")
		}
		return
	}
	l.loud = slices.DeleteFunc(l.loud, func(b *loud) bool { return l.received-b.at > int64(samples(echoing, l.Format)) })
	over := &Overheard{
		Sound: *near, Still: still, Quiet: quiet, Into: lasting(int(l.received-l.since), l.Format), From: l.arrived.Add(-lasting(int(l.ear.near.lasted), l.Format)), At: l.arrived,
		Clean: len(l.loud) == 0,
		Lone:  !slices.ContainsFunc(l.loud, func(b *loud) bool { return !b.maybe }),
	}
	this := &loud{from: l.received - int64(l.ear.near.lasted), at: l.received}
	l.loud = append(l.loud, this)
	if l.aside != nil || !l.asides.take(l.received, l.Format) {
		l.leave(near, "too many")
		return
	}
	audio, err := l.Session.Listen(l.ear.set, l.choice)
	if err != nil {
		l.leave(near, "failed")
		return
	}
	// Nobody may have said it to us, so it never leaves this machine.
	if !audio.Local() {
		audio.Discard()
		l.leave(near, "not local")
		return
	}
	l.recent.copy(func(pcm []byte) { err = audio.Write(pcm) })
	if err != nil {
		audio.Discard()
		l.leave(near, "failed")
		return
	}
	audio.Expect(orders)
	audio.Follows(max(0, lasting(audio.Audio().Len()/content.BytesPerSample-l.ear.near.lasted, l.Format)))
	pause := samples(apart, l.Format)
	l.aside = &speech{audio: audio, sound: near, last: l.received - int64(pause), lastAt: l.arrived.Add(-apart), over: over, loud: this, judge: l.Orders(over)}
	l.transcribe(ctx, l.aside)
}

// still reports whether nothing loud came over the reply for a while before near,
// and takes note of near and unlike, the sounds that have just ended, if any. What
// runs into near is part of it: the hiss of "stop" doesn't sound like speech. quiet is
// still but for what may have been the user's orders.
func (l *Listener) still(bar *Bar, near, unlike *Sound) (still, quiet bool) {
	// A shorter noise is a tap or a key, which says nothing of an echo.
	if near == nil && (unlike == nil || unlike.Speech < bar.Order) {
		return false, false
	}
	from, gap := l.received-int64(samples(stillness, l.Format)), int64(samples(apart, l.Format))
	l.noises = slices.DeleteFunc(l.noises, func(at int64) bool { return at < from })
	began := l.received - int64(l.ear.near.lasted)
	if near != nil && l.since < from {
		before := slices.DeleteFunc(slices.Clone(l.noises), func(at int64) bool { return at >= began-gap })
		still = len(before) == 0
		quiet = !slices.ContainsFunc(before, func(at int64) bool {
			return !slices.ContainsFunc(l.loud, func(b *loud) bool { return b.maybe && at >= b.from-gap && at <= b.at })
		})
	}
	l.noises = append(l.noises, l.received-gap)
	return still, quiet
}

// restart forgets what came over the reply so far.
func (l *Listener) restart() { l.since, l.noises = l.received, l.noises[:0] }

// noOrder logs what came of it, without its words: all there is to go by when
// somebody asks why a reply went on.
func (l *Listener) noOrder(s *Sound, why string, more ...any) {
	l.Logger.Info("a short sound over a reply was left alone", append([]any{"speech", s.Speech, "level_db", math.Round(s.Level), "why", why}, more...)...)
}

// leave is noOrder for what wasn't even transcribed. A noisy room has no end of
// it, so the log gets the first few of a reply, and a count.
func (l *Listener) leave(s *Sound, why string, more ...any) {
	if l.left == nil {
		l.left = map[string]int{}
	}
	if l.left[why]++; l.left[why] <= eachLogged {
		l.noOrder(s, why, more...)
	}
}

// unlogged tells of the rest once the reply is over.
func (l *Listener) unlogged() {
	for why, n := range l.left {
		if n > eachLogged {
			l.Logger.Info("more short sounds over a reply were left alone", "count", n-eachLogged, "why", why)
		}
	}
	l.left = nil
}

// overheard is what an aside came to.
func (l *Listener) overheard(c *command) {
	s := c.speech
	if s != l.aside {
		return // dropped meanwhile
	}
	l.aside = nil
	if c.err != nil {
		l.leave(s.sound, "failed")
		return
	}
	v := s.judge(c.said)
	s.loud.maybe = v.Maybe || v.Not == ""
	heard := append([]any{"sure", hundredths(v.Sure), "clean", s.over.Clean, "still", s.over.Still, "into", s.over.Into}, v.Log...)
	switch v.Not {
	default:
		l.noOrder(s.sound, v.Not, heard...)
	case "":
		l.Logger.Info("a short order was heard over a reply", append([]any{
			"speech", s.sound.Speech, "level_db", math.Round(s.sound.Level), "after", l.Clock.Now().Sub(s.lastAt),
		}, heard...)...)
		l.unlogged() // that is the end of the reply
		l.number++
		l.Events.SpeechStarted(l.number)
		l.Events.TurnEnded(l.number, s.last, l.Clock.Now().Sub(s.lastAt))
		l.Events.Transcribed(l.number, c.said, s.sound)
		l.recent.clear()
		l.ear.rest()
	}
}

// dropAside is for when it no longer matters.
func (l *Listener) dropAside() {
	if l.aside == nil {
		return
	}
	l.aside.audio.Discard()
	l.leave(l.aside.sound, "dropped")
	l.aside = nil
}

// begin starts an utterance with what led up to it.
func (l *Listener) begin() {
	l.dropAside()
	l.unlogged()
	l.number++
	l.speech = &speech{number: l.number}
	l.Events.SpeechStarted(l.number)
	l.open(l.ear.set)
	l.recent.take(func(pcm []byte) { l.record(pcm) })
}

// press starts a push-to-talk utterance.
func (l *Listener) press() {
	l.number++
	l.speech = &speech{number: l.number}
	set, err := l.Source.Acquire()
	if err != nil {
		l.fail(err)
		return
	}
	l.ear = newEar(set, l.Format)
	l.open(set)
}

func (l *Listener) open(set *provider.Set) {
	u, err := l.Session.Listen(set, l.choice)
	if err != nil {
		l.fail(err)
		return
	}
	l.speech.audio = u
}

func (l *Listener) record(pcm []byte) {
	if l.speech.audio == nil {
		return
	}
	if err := l.speech.audio.Write(pcm); err != nil {
		l.fail(err)
	}
}

// fail gives up on the current utterance.
func (l *Listener) fail(err error) {
	if l.speech.audio != nil {
		l.speech.audio.Discard()
		l.speech.audio = nil
	}
	if l.speech.settle() {
		l.Events.Failed(l.speech.number, err)
	}
}

// goDeaf gives up on the microphone until it is turned off.
func (l *Listener) goDeaf(err error) {
	l.deaf = true
	if l.speech != nil {
		l.fail(err)
	}
	last := l.last
	l.off()
	l.last = last // for End to tell
	l.Events.Failed(0, err)
}

// forget is done with the current utterance, and ready for the next.
func (l *Listener) forget() {
	l.speech = nil
	l.restart()
	if l.ear != nil {
		l.ear.rest()
	}
}

func (l *Listener) end(ctx context.Context) {
	switch {
	case l.Mode == Dictation:
		utterance := l.number
		if l.last < 0 {
			utterance = 0
		}
		l.Events.TurnEnded(utterance, l.last, l.sinceSpeech())
		if l.speech != nil && l.speech.audio != nil {
			l.finish(ctx)
		}
	case l.speech != nil && l.speech.audio != nil:
		l.endTurn(ctx)
	}
	l.pieces = nil
	l.deaf = false
	l.off()
}

func (l *Listener) endTurn(ctx context.Context) {
	last := int64(-1)
	if l.ear.stream != nil {
		last = l.last
	}
	l.Events.TurnEnded(l.speech.number, last, l.sinceSpeech())
	if l.Mode == PushToTalk && l.ear.stream != nil && last < 0 {
		// Whisper makes words up for silence.
		l.speech.audio.Discard()
		l.speech.settle()
		l.Events.Transcribed(l.speech.number, &provider.Transcription{Text: content.NewText("")}, l.ear.sound())
		l.forget()
		return
	}
	l.finish(ctx)
}

func (l *Listener) sinceSpeech() time.Duration {
	if l.last < 0 {
		return 0
	}
	return l.Clock.Now().Sub(l.lastAt)
}

// finish has the current utterance transcribed, and is ready for the next.
func (l *Listener) finish(ctx context.Context) {
	s := l.speech
	if l.pending.Load() >= maxPending {
		l.fail(ErrTooMany)
		l.forget()
		return
	}
	if l.Mode == Dictation {
		l.pieces = append(slices.DeleteFunc(l.pieces, func(p *speech) bool { return p.settled }), s)
	}
	s.sound = l.ear.sound()
	if l.Mode != Dictation && s.sound != nil && s.sound.Speech <= orderly {
		s.audio.Expect(orders)
	}
	l.transcribe(ctx, s)
	l.forget()
}

func (l *Listener) transcribe(ctx context.Context, s *speech) {
	l.pending.Add(1)
	l.work.Go(func() {
		said, err := s.audio.Transcribe(ctx)
		l.mu.Lock()
		defer l.mu.Unlock()
		l.enqueue(&command{action: transcribed, speech: s, said: said, err: err})
	})
}

func (l *Listener) transcribed(c *command) {
	defer l.pending.Add(-1)
	switch {
	case c.speech.number == 0:
		l.overheard(c)
	case !c.speech.settle(): // discarded meanwhile
	case c.err != nil:
		l.Events.Failed(c.speech.number, c.err)
	default:
		l.Events.Transcribed(c.speech.number, c.said, c.speech.sound)
	}
}

func (l *Listener) discard() {
	dropped := false
	for _, s := range append(l.pieces, l.speech) {
		if s == nil || !s.settle() {
			continue
		}
		dropped = true
		s.audio.Discard()
		l.Events.Discarded(s.number)
	}
	if !dropped {
		l.Events.Discarded(0)
	}
	l.pieces = nil
	l.deaf = false
	l.off()
}

// off lets go of the microphone's state, for a fresh start.
func (l *Listener) off() {
	l.speech = nil
	l.restart()
	l.dropAside()
	l.unlogged()
	l.last = -1
	l.recent.clear()
	l.closeEar()
}

func (l *Listener) bytes(d time.Duration) int {
	return int(d*time.Duration(l.Format.SampleRate)/time.Second) * content.BytesPerSample
}

func (l *Listener) length(s *speech) time.Duration {
	return lasting(s.audio.Audio().Len()/content.BytesPerSample, l.Format)
}

func hundredths(x float64) float64 { return math.Round(100*x) / 100 }

func samples(d time.Duration, f content.Format) int {
	return int(d * time.Duration(f.SampleRate) / time.Second)
}

// allowance bounds the asides, as a reply's echo can have a word in it every
// second: a few at once, and then one every so often.
type allowance struct {
	used float64
	at   int64
}

const (
	asidesAtOnce = 4
	asideEvery   = 2 * time.Second
	// echoing is how long one loud sound over a reply makes the next more likely
	// to be its echo too.
	echoing = 10 * time.Second
	// stillness is how long a reply has gone on without a sound once it is known to
	// leave no echo. At its start there is nothing to tell that by.
	stillness = 3 * time.Second
	// eachLogged is how many sounds of a kind are logged over one reply.
	eachLogged = 5
)

func (a *allowance) take(now int64, f content.Format) bool {
	a.used = max(0, a.used-float64(now-a.at)/float64(samples(asideEvery, f)))
	a.at = now
	if a.used > asidesAtOnce-1 {
		return false
	}
	a.used++
	return true
}

func lasting(samples int, f content.Format) time.Duration {
	return time.Duration(samples) * time.Second / time.Duration(f.SampleRate)
}
