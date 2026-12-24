package provider

import (
	"context"
	"errors"
	"log/slog"

	"github.com/lowaa/go-server-kit/clock"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
)

// Caller runs provider calls and logs how each went, never what it was
// about.
type Caller struct {
	Logger *slog.Logger
	Clock  clock.Clock
}

// Call runs fn, a call of p's provider, and answers with its error as
// Guard leaves it.
func (c *Caller) Call(p *config.Profile, fn func() error) (err error) {
	started := c.Clock.Now()
	defer func() {
		at := []any{"kind", p.Kind, "profile", p.Name, "duration", clock.Since(c.Clock, started)}
		switch {
		case err == nil:
			c.Logger.Info("provider call done", at...)
		case errors.Is(err, context.Canceled), errors.Is(err, content.ErrDiscarded):
			c.Logger.Info("provider call cancelled", at...)
		default:
			c.Logger.Warn("provider call failed", append(at, "reason", ReasonOf(err))...)
		}
	}()
	return Guard(p, fn)
}

// WithTimeout is ctx with p's Timeout, measured on c.
func WithTimeout(ctx context.Context, c clock.Clock, p *config.Profile) (context.Context, context.CancelFunc) {
	return clock.WithDeadline(ctx, c, c.Now().Add(p.Timeout))
}

// Guard is Call without the log, for a call made many times a second. A
// panic is a failure like any other: its value could quote the conversation,
// and a crash would print it.
func Guard(p *config.Profile, fn func() error) (err error) {
	defer func() {
		if recover() != nil {
			err = NewError(p, ReasonInternal)
		}
		err = Contain(p, err)
	}()
	return fn()
}
