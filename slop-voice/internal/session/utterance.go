package session

import (
	"context"
	"time"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

// Utterance is something being said. End it with Transcribe or Discard.
type Utterance struct {
	s       *Session
	with    provider.Transcriber
	profile *config.Profile
	audio   *content.Buffer
	ctx     context.Context
	cancel  context.CancelFunc
}

// Listen starts an utterance, transcribed by set's profile called name, or
// its selected one for "". The utterance keeps to set until it ends.
func (s *Session) Listen(set *provider.Set, name string) (*Utterance, error) {
	with, profile, err := set.Transcriber(name)
	if err != nil {
		return nil, err
	}
	f := content.Format{SampleRate: microphoneRate}
	u := &Utterance{s: s, with: with, profile: profile, audio: content.NewBuffer(f, bytesIn(f, s.maxUtterance))}
	u.ctx, u.cancel = context.WithCancel(s.ctx)
	if err := s.add(u); err != nil {
		u.cancel()
		return nil, err
	}
	return u, nil
}

// Encoding is the format Write takes.
func (u *Utterance) Encoding() content.Format { return u.audio.Encoding() }

// Write adds microphone audio. It keeps a copy, so pcm is the caller's.
func (u *Utterance) Write(pcm []byte) error { return u.audio.Append(pcm) }

// Transcribe ends the utterance and answers what was said. The audio is
// gone when it returns, whatever the outcome.
func (u *Utterance) Transcribe(ctx context.Context) (content.Text, error) {
	defer u.Discard()
	// The microphone may still be sending.
	u.audio.Seal()
	if err := u.s.begin(); err != nil {
		return content.Text{}, err
	}
	defer u.s.calls.Done()
	stop := context.AfterFunc(ctx, u.cancel)
	defer stop()
	var said content.Text
	err := u.s.calling.Call(u.profile, func() (err error) {
		if said, err = u.with.Transcribe(u.ctx, u.audio); err != nil {
			return err
		}
		return u.ctx.Err() // interrupted, for an adapter that didn't notice
	})
	if err != nil {
		return content.Text{}, err
	}
	return said, nil
}

// Discard drops the audio, and stops transcribing it if that has begun.
func (u *Utterance) Discard() {
	u.cancel()
	u.audio.Discard()
	u.s.remove(u)
}

func bytesIn(f content.Format, d time.Duration) int {
	samples := int(d.Seconds() * float64(f.SampleRate))
	return max(samples, 1) * content.BytesPerSample
}
