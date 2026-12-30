package session

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

// Utterance is something being said. End it with Transcribe or Discard.
type Utterance struct {
	s       *Session
	set     *provider.Set
	release func()
	with    provider.Transcriber
	profile *config.Profile
	names   []content.Text
	orders  []string
	before  time.Duration
	audio   *content.Buffer
	ctx     context.Context
	cancel  context.CancelFunc
}

// Listen starts an utterance, transcribed by the profile that want chooses. It
// keeps to from's set of this moment until it ends.
func (s *Session) Listen(from provider.Source, want *Choice) (*Utterance, error) {
	set, err := from.Acquire()
	if err != nil {
		return nil, err
	}
	want = want.orDefault()
	with, profile, err := set.Transcriber(want.Profile)
	if err == nil && !profile.Agreed(want.Consents) {
		err = provider.ErrConsent
	}
	if err != nil {
		set.Release()
		return nil, err
	}
	f := content.Format{SampleRate: microphoneRate}
	u := &Utterance{
		s: s, set: set, release: sync.OnceFunc(set.Release), with: with, profile: profile, names: want.Names,
		audio: content.NewBuffer(f, bytesIn(f, s.maxUtterance)),
	}
	u.ctx, u.cancel = context.WithCancel(s.ctx)
	if err := s.add(u); err != nil {
		u.cancel()
		u.release()
		return nil, err
	}
	return u, nil
}

// Audio is what has been said so far, to read while it still comes in.
func (u *Utterance) Audio() *content.Buffer { return u.audio }

// Encoding is the format Write takes.
func (u *Utterance) Encoding() content.Format { return u.audio.Encoding() }

// Write adds microphone audio. It keeps a copy, so pcm is the caller's.
func (u *Utterance) Write(pcm []byte) error { return u.audio.Append(pcm) }

// Expect hints that all of it may be one of these. Call it before Transcribe.
func (u *Utterance) Expect(orders []string) { u.orders = orders }

// Follows says how much of it came before the short sound that it is of. Call it before
// Transcribe.
func (u *Utterance) Follows(before time.Duration) { u.before = before }

// Local reports whether it is transcribed on this machine.
func (u *Utterance) Local() bool { return !u.profile.SendsOffHost }

// Transcribe ends the utterance and answers what was said. The audio is
// gone when it returns, whatever the outcome.
func (u *Utterance) Transcribe(ctx context.Context) (*provider.Transcription, error) {
	defer u.Discard()
	// The microphone may still be sending.
	u.audio.Seal()
	if err := u.s.begin(); err != nil {
		return nil, err
	}
	defer u.s.calls.Done()
	// Discard may come while the provider is still at work, so the call
	// has a hold of its own.
	if _, err := u.set.Acquire(); err != nil {
		return nil, content.ErrDiscarded
	}
	defer u.set.Release()
	stop := context.AfterFunc(ctx, u.cancel)
	defer stop()
	var said *provider.Transcription
	recording := &provider.Recording{Audio: u.audio, Vocabulary: u.vocabulary(), Orders: u.orders, Before: u.before}
	err := u.s.calling.Call(u.profile, func() (err error) {
		if said, err = u.with.Transcribe(u.ctx, recording); err != nil {
			return err
		}
		return u.ctx.Err() // interrupted, for an adapter that didn't notice
	})
	if err != nil {
		return nil, err
	}
	said.Vocabulary, said.Orders = recording.Vocabulary, recording.Orders
	return said, nil
}

// vocabulary has the conversation's own names last: an engine that can't take
// all of it drops the start.
func (u *Utterance) vocabulary() []content.Text {
	return slices.Concat(u.set.Vocabulary(), u.names)
}

// Discard drops the audio, and stops transcribing it if that has begun.
func (u *Utterance) Discard() {
	u.cancel()
	u.audio.Discard()
	u.s.remove(u)
	u.release()
}

func bytesIn(f content.Format, d time.Duration) int {
	samples := int(d.Seconds() * float64(f.SampleRate))
	return max(samples, 1) * content.BytesPerSample
}
