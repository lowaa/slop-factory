package githubhook

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/lowaa/go-server-kit/clock"
)

// PollerOptions configures a Poller.
type PollerOptions struct {
	// Interval between polls; must be positive.
	Interval time.Duration

	// Clock supplies the ticker. Nil uses the wall clock; tests pass a
	// clock.Fake and move time by hand.
	Clock clock.Clock

	// Logger receives tick failures. Nil discards them.
	Logger *slog.Logger

	// Repos is handed to every Tick, usually the repos slop-bot follows.
	Repos []string

	// Tick performs one poll. It runs on the Poller's goroutine, so it
	// must not block longer than the interval justifies; its context is
	// the one passed to Start, so cancelling that context ends both the
	// loop and any Tick still running that honours it. A returned error
	// is logged and the next poll still happens: one failed poll is not
	// a reason to stop polling.
	Tick func(ctx context.Context, repos []string) error
}

// Poller is the backstop for webhook deliveries. GitHub retries a delivery
// it could not hand over, but a delivery that never arrives — an outage on
// our side, a hook disabled upstream, an event kind we do not handle — would
// otherwise go unnoticed. Polling the repos on an interval catches what the
// webhook path missed. Dispatchers must therefore be idempotent: the same
// event can arrive by webhook and by poll.
type Poller struct {
	opts PollerOptions
	clk  clock.Clock
	log  *slog.Logger

	mu      sync.Mutex
	started bool
	stopped bool
	// done is closed when the loop goroutine exits; nil until Start.
	done chan struct{}

	stopOnce sync.Once
	stop     chan struct{}
}

// NewPoller returns a Poller. It panics on a non-positive Interval or a nil
// Tick: both are wiring mistakes, and a poller that silently never polls is
// worse than one that refuses to start.
func NewPoller(o PollerOptions) *Poller {
	if o.Interval <= 0 {
		panic("githubhook: poll interval must be positive")
	}
	if o.Tick == nil {
		panic("githubhook: poller needs a Tick")
	}
	log := o.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Poller{
		opts: o,
		clk:  clock.Or(o.Clock),
		log:  log,
		stop: make(chan struct{}),
	}
}

// Start polls once immediately, then every Interval, until ctx is cancelled
// or Stop is called. It returns at once; the polling runs on its own
// goroutine. Calling Start more than once is a no-op, and calling it after
// Stop does nothing.
func (p *Poller) Start(ctx context.Context) {
	p.mu.Lock()
	if p.started || p.stopped {
		p.mu.Unlock()
		return
	}
	p.started = true
	done := make(chan struct{})
	p.done = done
	p.mu.Unlock()

	go p.loop(ctx, done)
}

// Stop asks the loop to finish its current Tick and waits for it to exit, so
// a caller can guarantee no poll is running when Stop returns. A cancelled
// ctx abandons the wait early with ctx.Err(); the loop still finishes on its
// own, so nothing leaks. Stopping a poller that never started is a no-op.
func (p *Poller) Stop(ctx context.Context) error {
	p.stopOnce.Do(func() { close(p.stop) })

	p.mu.Lock()
	done, started := p.done, p.started
	p.stopped = true
	p.mu.Unlock()
	if !started || done == nil {
		return nil
	}

	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *Poller) loop(ctx context.Context, done chan struct{}) {
	defer close(done)

	ticker := p.clk.NewTicker(p.opts.Interval)
	defer ticker.Stop()

	// The first poll runs at once: after a restart the daemon should not
	// wait a whole interval to notice what happened while it was down.
	select {
	case <-p.stop:
		return
	case <-ctx.Done():
		return
	default:
		p.runTick(ctx)
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-p.stop:
			return
		case <-ticker.C():
			p.runTick(ctx)
		}
	}
}

func (p *Poller) runTick(ctx context.Context) {
	if err := p.opts.Tick(ctx, p.opts.Repos); err != nil {
		p.log.Warn("github poll tick failed", "err", err)
	}
}
