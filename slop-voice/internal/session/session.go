// Package session handles the audio of one voice connection. It holds the
// audio in memory alone, and lets go of it however a turn ends: finished,
// interrupted, disconnected or failed.
package session

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/lowaa/go-server-kit/clock"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

var (
	// ErrClosed means the connection has ended.
	ErrClosed = errors.New("session: closed")
	// ErrNoVoice means the profile doesn't list the voice asked for.
	ErrNoVoice = errors.New("session: the profile has no such voice")
)

const (
	// microphoneRate is what speech recognition models are trained on.
	microphoneRate = 16000

	defaultMaxUtterance = 5 * time.Minute
	defaultMaxAhead     = 2 * time.Second
)

// Options configures New. Zero limits take their defaults.
type Options struct {
	Logger *slog.Logger
	Clock  clock.Clock
	// MaxUtterance is the longest one utterance may be.
	MaxUtterance time.Duration
	// MaxAhead is how much synthesised speech may wait to be played.
	MaxAhead time.Duration
}

// Session is one connection's audio. Close it when the connection ends.
type Session struct {
	log                    *slog.Logger
	clock                  clock.Clock
	maxUtterance, maxAhead time.Duration

	ctx    context.Context
	cancel context.CancelFunc

	mu     sync.Mutex
	closed bool
	live   map[discarder]struct{}
	calls  sync.WaitGroup
}

// discarder is an utterance or a reply that still holds audio.
type discarder interface{ Discard() }

// New is a session with no audio yet.
func New(o *Options) *Session {
	s := &Session{
		log: o.Logger, clock: clock.Or(o.Clock), maxUtterance: o.MaxUtterance, maxAhead: o.MaxAhead,
		live: map[discarder]struct{}{},
	}
	if s.maxUtterance == 0 {
		s.maxUtterance = defaultMaxUtterance
	}
	if s.maxAhead == 0 {
		s.maxAhead = defaultMaxAhead
	}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	return s
}

// Close discards all audio, cancels what is in progress and waits for it:
// afterwards nothing of the session uses a provider.
func (s *Session) Close() {
	s.mu.Lock()
	s.closed = true
	live := make([]discarder, 0, len(s.live))
	for d := range s.live {
		live = append(live, d)
	}
	s.mu.Unlock()
	s.cancel()
	for _, d := range live {
		d.Discard()
	}
	s.calls.Wait()
}

// add takes d on, for Close to discard.
func (s *Session) add(d discarder) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	s.live[d] = struct{}{}
	return nil
}

func (s *Session) remove(d discarder) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.live, d)
}

// begin counts a provider call, for Close to wait for.
func (s *Session) begin() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	s.calls.Add(1)
	return nil
}

// call runs one provider call and logs how it went, never what it was
// about. A panic is a failure like any other: its value could quote the
// conversation, and a crash would print it.
func (s *Session) call(p *config.Profile, fn func() error) (err error) {
	started := s.clock.Now()
	defer func() {
		if recover() != nil {
			err = provider.NewError(p, provider.ReasonInternal)
		}
		err = provider.Contain(p, err)
		at := []any{"kind", p.Kind, "profile", p.Name, "duration", clock.Since(s.clock, started)}
		switch {
		case err == nil:
			s.log.Info("provider call done", at...)
		case errors.Is(err, context.Canceled), errors.Is(err, content.ErrDiscarded):
			s.log.Info("provider call cancelled", at...)
		default:
			s.log.Warn("provider call failed", append(at, "reason", provider.ReasonOf(err))...)
		}
	}()
	return fn()
}
