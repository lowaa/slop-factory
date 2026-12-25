package listening

import (
	"context"
	"encoding/binary"
	"math"
	"slices"
	"time"

	"github.com/lowaa/go-server-kit/clock"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

// silence is less than a sample of 16 bits can hold.
const silence = 1e-10

// ear is the detectors at work on one microphone, and what they have heard.
type ear struct {
	set     *provider.Set
	stream  provider.SpeechStream // nil if push-to-talk has none
	hearing *config.Profile
	judge   provider.TurnDetector // hands-free's alone
	judging *config.Profile
	format  content.Format
	err     error

	left int // bytes until the frame is complete
	// speaking begins once speech has lasted, and quiet counts the samples
	// since there was any.
	speaking    bool
	loud, quiet int
	asked       time.Duration // how long this pause was when last judged, or 0
	// energy is that of the frame so far: the squares of its samples, added up.
	energy float64
	// voiced counts the samples of the utterance that had speech in them, and
	// power is their energy.
	voiced int
	power  float64
}

// Sound is how an utterance sounded, whatever was said.
type Sound struct {
	// Speech is how long there was speech in it, without the pauses.
	Speech time.Duration
	// Level is how loud that speech was on average, in dB below the loudest
	// there is.
	Level float64
}

// sound is that of the utterance so far, or nil if nothing listens for speech.
func (e *ear) sound() *Sound {
	if e == nil || e.stream == nil {
		return nil
	}
	return &Sound{Speech: lasting(e.voiced, e.format), Level: level(e.power, e.voiced)}
}

func level(energy float64, samples int) float64 {
	return 10 * math.Log10(max(energy/float64(max(samples, 1)), silence))
}

// Bar is what speech must reach to begin an utterance, where the detector's
// own profile asks for less.
type Bar struct {
	// Closed lets nothing through.
	Closed    bool
	Threshold float64
	MinSpeech time.Duration
	// Level is how loud it must be, in dB below the loudest there is.
	Level float64
}

// refresh has an open microphone use the current providers. Between
// utterances is where a reload takes effect.
func (l *Listener) refresh() error {
	set, err := l.Source.Acquire()
	if err != nil {
		return err
	}
	if l.ear != nil && l.ear.set == set {
		set.Release()
		return nil
	}
	e := newEar(set, l.Format)
	if e.err == nil && l.Mode == HandsFree {
		e.judge, e.judging, e.err = set.TurnDetector("")
	}
	if e.err != nil {
		e.close()
		return e.err
	}
	l.closeEar()
	l.ear = e
	return nil
}

// newEar takes set over. If a detector is missing, err says why: only an open
// microphone needs them.
func newEar(set *provider.Set, f content.Format) *ear {
	e := &ear{set: set, format: f}
	d, p, err := set.SpeechDetector("")
	if err != nil {
		e.err = err
		return e
	}
	e.hearing = p
	e.err = provider.Guard(p, func() error {
		stream, err := d.Detect(f)
		if err != nil {
			return err
		}
		e.stream = stream
		if e.left = stream.Frame() * content.BytesPerSample; e.left <= 0 {
			return provider.NewError(p, provider.ReasonInternal)
		}
		return nil
	})
	if e.err != nil {
		e.closeStream()
	}
	return e
}

// push gives the detector pcm, at most what the frame lacks, and reports
// whether that completed it.
func (e *ear) push(ctx context.Context, c clock.Clock, pcm []byte, bar *Bar) (bool, error) {
	var frames []float64
	err := provider.Guard(e.hearing, func() (err error) {
		ctx, cancel := provider.WithTimeout(ctx, c, e.hearing)
		defer cancel()
		frames, err = e.stream.Push(ctx, pcm)
		return err
	})
	if err != nil {
		return false, err
	}
	size := e.stream.Frame()
	for i := 0; i+1 < len(pcm); i += content.BytesPerSample {
		v := float64(int16(binary.LittleEndian.Uint16(pcm[i:]))) / (1 << 15) // #nosec G115 -- the sample's own bits
		e.energy += v * v
	}
	if e.left -= len(pcm); e.left <= 0 {
		e.left = size * content.BytesPerSample
	}
	for _, likely := range frames {
		e.frame(likely, size, bar)
		e.energy = 0
	}
	return len(frames) > 0, nil
}

func (e *ear) frame(likely float64, size int, bar *Bar) {
	needed, lasts := e.hearing.Threshold, e.hearing.MinSpeech
	if e.speaking {
		// A low threshold would leave nothing that counts as quiet.
		needed = max(needed-quieter, needed/2)
	} else if bar != nil {
		needed, lasts = max(needed, bar.Threshold), max(lasts, bar.MinSpeech)
		if bar.Closed || level(e.energy, size) < bar.Level {
			likely = 0
		}
	}
	if likely < needed {
		if bar == nil || e.speaking {
			e.loud = 0
		} else {
			// Under a high bar, the dips within a word would start it over.
			e.loud = max(0, e.loud-size)
		}
		if !e.speaking && e.loud == 0 {
			e.voiced, e.power = 0, 0
		}
		e.quiet += size
		return
	}
	e.loud += size
	e.voiced += size
	e.power += e.energy
	e.quiet, e.asked = 0, 0
	if !e.speaking {
		e.speaking = lasting(e.loud, e.format) >= lasts
	}
}

// due reports whether it is time to ask whether the turn is over.
func (e *ear) due(quiet time.Duration) bool {
	if e.asked == 0 {
		return quiet >= e.hearing.Pause
	}
	return slices.ContainsFunc(askAgain, func(at time.Duration) bool { return at > e.asked && quiet >= at })
}

// rest waits for the next utterance.
func (e *ear) rest() {
	e.speaking, e.loud, e.quiet, e.asked = false, 0, 0, 0
	e.voiced, e.power = 0, 0
}

func (e *ear) closeStream() {
	if e.stream != nil {
		_ = provider.Guard(e.hearing, e.stream.Close)
		e.stream = nil
	}
}

func (e *ear) close() {
	e.closeStream()
	e.set.Release()
}

func (l *Listener) closeEar() {
	if l.ear != nil {
		l.ear.close()
		l.ear = nil
	}
}

// recent is the last of the audio before anyone speaks.
type recent struct{ pcm []byte }

// add takes a copy of pcm, and keeps no more than limit bytes in all.
func (r *recent) add(pcm []byte, limit int) {
	if cap(r.pcm) < limit {
		grown := make([]byte, len(r.pcm), limit)
		copy(grown, r.pcm)
		clear(r.pcm)
		r.pcm = grown
	}
	pcm = pcm[max(0, len(pcm)-limit):]
	if over := len(r.pcm) + len(pcm) - limit; over > 0 {
		kept := copy(r.pcm, r.pcm[over:])
		clear(r.pcm[kept:])
		r.pcm = r.pcm[:kept]
	}
	r.pcm = append(r.pcm, pcm...)
}

// take gives the audio to f and clears it.
func (r *recent) take(f func(pcm []byte)) {
	if len(r.pcm) > 0 {
		f(r.pcm)
	}
	r.clear()
}

func (r *recent) clear() {
	clear(r.pcm)
	r.pcm = r.pcm[:0]
}
