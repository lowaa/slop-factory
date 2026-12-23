package session

import (
	"context"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

// Reply is something being spoken. Read it to its end, or Discard it.
type Reply struct {
	s      *Session
	format content.Format
	audio  *content.Pipe
	cancel context.CancelFunc
}

// Speak starts saying speech with set's profile called name, or its
// selected one for "". The reply keeps to set until it ends. A blank voice
// is the profile's default; one it doesn't list is refused.
func (s *Session) Speak(set *provider.Set, name string, speech *provider.Speech) (*Reply, error) {
	with, profile, err := set.Synthesiser(name)
	if err != nil {
		return nil, err
	}
	say := *speech
	if say.Voice, err = voice(profile, say.Voice); err != nil {
		return nil, err
	}
	f := with.Encoding()
	r := &Reply{s: s, format: f, audio: content.NewPipe(bytesIn(f, s.maxAhead))}
	var ctx context.Context
	ctx, r.cancel = context.WithCancel(s.ctx)
	if err := s.add(r); err != nil {
		r.cancel()
		return nil, err
	}
	if err := s.begin(); err != nil {
		r.Discard()
		return nil, err
	}
	go func() {
		defer s.calls.Done()
		defer r.cancel()
		if err := s.calling.Call(profile, func() error { return with.Synthesise(ctx, &say, r.audio) }); err != nil {
			r.audio.Discard(err)
			s.remove(r)
			return
		}
		r.audio.Finish()
	}()
	return r, nil
}

func voice(p *config.Profile, asked string) (string, error) {
	if asked == "" {
		return p.Voice(), nil
	}
	for _, v := range p.Voices {
		if v == asked {
			return v, nil
		}
	}
	return "", ErrNoVoice
}

// Encoding is the format of what Read gives.
func (r *Reply) Encoding() content.Format { return r.format }

// Read takes the next of the speech, waiting for it. It ends with io.EOF
// once all of it was read, or with why there is no more.
func (r *Reply) Read(ctx context.Context, pcm []byte) (int, error) {
	n, err := r.audio.Read(ctx, pcm)
	if err != nil && ctx.Err() == nil {
		r.s.remove(r) // ended: nothing is held any more
	}
	return n, err
}

// Discard stops the speech and drops what hasn't been read: the listener
// interrupted, or has heard enough.
func (r *Reply) Discard() {
	r.cancel()
	r.audio.Discard(nil)
	r.s.remove(r)
}
