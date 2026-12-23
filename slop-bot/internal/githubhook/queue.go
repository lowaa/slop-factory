package githubhook

import (
	"context"
	"errors"
	"log/slog"
	"sync"
)

const (
	// defaultMaxWaiting bounds the events waiting to be handled: far more
	// than a burst of real activity, and small enough to hold in memory.
	defaultMaxWaiting = 1000
	// seenDeliveries is how many delivery ids are remembered. A repeat comes
	// soon after the first (a second hook on the same repo, a person pressing
	// Redeliver), so an old one may be forgotten.
	seenDeliveries = 4096
)

// Errors Queue.Add refuses an event with.
var (
	ErrQueueFull    = errors.New("githubhook: too many deliveries are waiting")
	ErrQueueStopped = errors.New("githubhook: the queue has stopped")
)

// QueueOptions configures a Queue.
type QueueOptions struct {
	// Handle works through one repo's waiting events, oldest first. One runs
	// at a time, on the Queue's goroutine; Stop cancels its context.
	Handle func(ctx context.Context, repo string, events []Event)
	// Logger is told of what is dropped. Nil discards.
	Logger *slog.Logger
	// MaxWaiting bounds the waiting events; zero is defaultMaxWaiting.
	MaxWaiting int
}

// Queue handles events after their deliveries were answered. Events of one
// repo that arrive while another batch is handled go together, so work done
// once per repo is done once for all of them. A delivery already taken is
// ignored.
type Queue struct {
	opts QueueOptions

	mu      sync.Mutex
	order   []string           // repos with events waiting, longest first
	waiting map[string][]Event // by repo
	count   int
	seen    map[string]struct{}
	recent  []string // seen's ids, a ring
	next    int      // the ring's oldest slot
	stopped bool
	cancel  context.CancelFunc

	wake chan struct{}
	done chan struct{}
}

// NewQueue returns a Queue; it takes events at once, and handles them once
// started. It panics on a nil Handle, a wiring mistake.
func NewQueue(o QueueOptions) *Queue {
	if o.Handle == nil {
		panic("githubhook: queue needs a Handle")
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	if o.MaxWaiting <= 0 {
		o.MaxWaiting = defaultMaxWaiting
	}
	return &Queue{
		opts: o, waiting: map[string][]Event{}, seen: map[string]struct{}{}, recent: make([]string, seenDeliveries),
		wake: make(chan struct{}, 1), done: make(chan struct{}),
	}
}

// Name names the queue as a daemon component.
func (q *Queue) Name() string { return "github webhook queue" }

// Add queues ev. It is a Dispatcher.
func (q *Queue) Add(_ context.Context, ev Event) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.stopped {
		return ErrQueueStopped
	}
	if _, repeat := q.seen[ev.Delivery]; repeat {
		q.opts.Logger.Debug("github webhook delivery already seen", "delivery", ev.Delivery)
		return nil
	}
	if q.count >= q.opts.MaxWaiting {
		return ErrQueueFull
	}
	q.remember(ev.Delivery)
	if len(q.waiting[ev.Repo]) == 0 {
		q.order = append(q.order, ev.Repo)
	}
	q.waiting[ev.Repo] = append(q.waiting[ev.Repo], ev)
	q.count++
	select {
	case q.wake <- struct{}{}:
	default:
	}
	return nil
}

func (q *Queue) remember(delivery string) {
	if delivery == "" {
		return
	}
	delete(q.seen, q.recent[q.next])
	q.recent[q.next], q.seen[delivery] = delivery, struct{}{}
	q.next = (q.next + 1) % len(q.recent)
}

// Start begins handling events, until Stop.
func (q *Queue) Start(ctx context.Context) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.stopped || q.cancel != nil {
		return nil
	}
	ctx, q.cancel = context.WithCancel(ctx)
	go q.loop(ctx)
	return nil
}

func (q *Queue) loop(ctx context.Context) {
	defer close(q.done)
	for {
		select {
		case <-ctx.Done():
			return
		case <-q.wake:
		}
		for ctx.Err() == nil {
			repo, events := q.take()
			if len(events) == 0 {
				break
			}
			q.opts.Handle(ctx, repo, events)
		}
	}
}

// take removes the events of the repo that has waited longest.
func (q *Queue) take() (string, []Event) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.order) == 0 {
		return "", nil
	}
	repo := q.order[0]
	events := q.waiting[repo]
	q.order = q.order[1:]
	delete(q.waiting, repo)
	q.count -= len(events)
	return repo, events
}

// Stop refuses further events, cancels the batch being handled and waits for
// it, or for ctx. Events still waiting are dropped: the poll backstop finds
// what matters of them after a restart.
func (q *Queue) Stop(ctx context.Context) error {
	q.mu.Lock()
	q.stopped = true
	cancel, dropped := q.cancel, q.count
	q.mu.Unlock()
	if dropped > 0 {
		q.opts.Logger.Warn("github webhook deliveries dropped at shutdown", "count", dropped)
	}
	if cancel == nil {
		return nil
	}
	cancel()
	select {
	case <-q.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
