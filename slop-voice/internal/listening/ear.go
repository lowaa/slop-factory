package listening

import (
	"context"

	"github.com/lowaa/go-server-kit/clock"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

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
	asked       bool // whether this pause has been judged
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

// push gives the detector pcm, and reports whether that completed a frame.
func (e *ear) push(ctx context.Context, c clock.Clock, pcm []byte) (bool, error) {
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
	if e.left -= len(pcm); e.left <= 0 {
		e.left = size * content.BytesPerSample
	}
	for _, likely := range frames {
		e.frame(likely, size)
	}
	return len(frames) > 0, nil
}

func (e *ear) frame(likely float64, size int) {
	needed := e.hearing.Threshold
	if e.speaking {
		// A low threshold would leave nothing that counts as quiet.
		needed = max(needed-quieter, needed/2)
	}
	if likely < needed {
		e.loud = 0
		e.quiet += size
		return
	}
	e.loud += size
	e.quiet, e.asked = 0, false
	if !e.speaking {
		e.speaking = lasting(e.loud, e.format) >= e.hearing.MinSpeech
	}
}

// rest waits for the next utterance.
func (e *ear) rest() { e.speaking, e.loud, e.quiet, e.asked = false, 0, 0, false }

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
