package tuidriver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/driverkit"
	"github.com/lowaa/slop-factory/harness/sessionhost"
)

// conversationTag is the session tag holding the conversation id, so Adopt
// recovers it from the session itself.
const conversationTag = "slop-bot-conversation"

// Defaults for Options' timings.
const (
	defaultPollInterval   = time.Second
	defaultConfirmTimeout = 5 * time.Second
	defaultRenderTimeout  = 5 * time.Second
	// renderPoll is how often a paste's rendering is checked.
	renderPoll = 10 * time.Millisecond
)

var (
	// ErrAttached and ErrUnsubmitted are the core's (see harness.Conversation).
	ErrAttached    = harness.ErrAttached
	ErrUnsubmitted = harness.ErrUnsubmitted
	// ErrUnconfirmed means keys were sent, retried, and the harness never
	// showed that it acted on them.
	ErrUnconfirmed = errors.New("tuidriver: the harness didn't confirm")
	// ErrClosed means the conversation was closed: the session lives on,
	// for Adopt, but this Conversation no longer drives it.
	ErrClosed = errors.New("tuidriver: the conversation was closed")
	errExited = harness.ErrExited
	// errPreempted is a paste's confirmation cut short by an Interrupt.
	errPreempted = errors.New("tuidriver: preempted by an interrupt")
	// errUntagged is a session to adopt that records no conversation id,
	// when the caller knows none either.
	errUntagged = errors.New("tuidriver: the session records no conversation id")
)

// Options configure one conversation.
type Options struct {
	Profile *Profile
	Host    sessionhost.SessionHost
	Hub     HookHub
	// Session is the session's name, unique on Host.
	Session string
	// Pointer is the text typed in place of messages that can't be injected,
	// e.g. "2 new messages: run `slop-bot inbox`". The daemon composes it.
	Pointer func(msgs []*harness.Message) string
	Logger  *slog.Logger
	Clock   clock.Clock
	// PollInterval is how often the screen markers are read: the fallback
	// for what hooks don't say. It also paces the retry of held messages
	// and the exit watcher's back-off.
	PollInterval time.Duration
	// HookTrust is how long after a hook a screen marker can't override
	// the hooks' turn state: the screen may not show the hook's news yet.
	// Zero is PollInterval.
	HookTrust time.Duration
	// ConfirmTimeout is how long a submit, cancel or quit waits for the
	// harness to act before it is retried or given up on.
	ConfirmTimeout time.Duration
	// RenderTimeout bounds the wait for a paste to show on screen, and a
	// graceful Stop's wait for the idle prompt before it types the quit.
	RenderTimeout time.Duration
	// UnknownScreenAfter is how long a running turn's screen may match no
	// marker before it is warned of as drift. Zero is a minute.
	UnknownScreenAfter time.Duration
	// Gate, optional, is put every tool call a pre-tool hook asks about,
	// where the profile can refuse one (the daemon's merge guard), as the
	// hook's caller (harness.CallerFrom).
	Gate harness.ToolGate
}

func (o *Options) normalised() (*Options, error) {
	n := *o
	if n.Profile == nil || n.Host == nil || n.Hub == nil || n.Pointer == nil || n.Session == "" {
		return nil, errors.New("tuidriver: Profile, Host, Hub, Pointer and Session are required")
	}
	if n.Profile.Markers == nil || n.Profile.ParseHook == nil || n.Profile.Reply == nil {
		return nil, fmt.Errorf("tuidriver: %s's profile needs Markers, ParseHook and Reply", n.Profile.Harness)
	}
	if n.Logger == nil {
		n.Logger = slog.New(slog.DiscardHandler)
	}
	n.Logger = n.Logger.With("harness", n.Profile.Harness, "session", n.Session)
	n.Clock = clock.Or(n.Clock)
	if n.PollInterval <= 0 {
		n.PollInterval = defaultPollInterval
	}
	if n.HookTrust <= 0 {
		n.HookTrust = n.PollInterval
	}
	if n.ConfirmTimeout <= 0 {
		n.ConfirmTimeout = defaultConfirmTimeout
	}
	if n.RenderTimeout <= 0 {
		n.RenderTimeout = defaultRenderTimeout
	}
	if n.UnknownScreenAfter <= 0 {
		n.UnknownScreenAfter = defaultUnknownScreenAfter
	}
	return &n, nil
}

var _ harness.TurnForgetter = (*Conversation)(nil)

// Conversation is a TUI session.
type Conversation struct {
	opts   *Options
	p      *Profile
	host   sessionhost.SessionHost
	events *driverkit.Events
	exited chan struct{}
	// goneCh is closed once the session is known to have gone: as its death
	// is read, before the dead pane is removed, and at the latest before
	// its exit is published. See Gone.
	goneCh   chan struct{}
	goneOnce sync.Once
	unroute  func()
	// bg runs the watchers; cancel ends them.
	bg     context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	// keys serialises everything that types: a paste and its submit can't
	// interleave with a cancel or another paste.
	keys sync.Mutex

	// emitMu orders state changes with the events they emit, across the
	// hook, screen and exit sources. It is taken before mu.
	emitMu       sync.Mutex
	eventsClosed bool

	mu sync.Mutex
	id string
	// tagged is the id last recorded in the session's tag, for Adopt.
	tagged string
	ready  bool
	// readyCh closes once ready.
	readyCh chan struct{}
	// turns is guarded by mu. A submit opens a turn before the harness
	// reports it; a Stop begins (refusing Send and Interrupt) until it ends
	// the session or gives up (ErrAttached); the exit is marked before
	// Exited is queued.
	turns *driverkit.Turns
	// submitted is closed and replaced whenever the harness takes a prompt.
	submitted chan struct{}
	// pending are messages waiting for an injecting hook, or for idle.
	pending []*harness.Message
	// injecting are the messages hooks have taken from pending for a reply
	// they haven't yet returned (injection).
	injecting map[*injection]bool
	// flushing means a flush is running or about to: one at a time.
	flushing bool
	// hookGen counts hooks, and lastHook is when the last arrived: a screen
	// read that overlaps a hook, or follows it closely, is stale.
	hookGen      uint64
	lastHook     time.Time
	interrupting bool
	// preempt, while set, cancels a paste's wait for the harness to
	// confirm its submit, and preempted says an Interrupt did: an
	// interrupt doesn't wait out the confirmation (ConfirmTimeout, twice)
	// for the keys.
	preempt   context.CancelFunc
	preempted bool
	// quitting is set once Stop types the quit: nothing more is typed or
	// injected.
	quitting bool
	killed   bool
	closing  bool
	exitErr  error
	// drift watches for a harness changed under the profile. toolOpen is a
	// tool call between its start and end; unknownSince starts the running
	// turn's current stretch of unrecognised screen, and unknownWarned says
	// it was warned of.
	drift         *driverkit.Drift
	toolOpen      bool
	unknownSince  time.Time
	unknownWarned bool

	// hooks are the hooks in flight, which Close waits for.
	hooks sync.WaitGroup

	finishOnce sync.Once
	closeOnce  sync.Once
}

func newConversation(opts *Options) *Conversation {
	bg, cancel := context.WithCancel(context.Background())
	c := &Conversation{
		opts: opts, p: opts.Profile, host: opts.Host,
		events:    driverkit.NewEvents(opts.Logger),
		exited:    make(chan struct{}),
		goneCh:    make(chan struct{}),
		bg:        bg,
		cancel:    cancel,
		readyCh:   make(chan struct{}),
		turns:     driverkit.NewTurns(),
		submitted: make(chan struct{}),
		unroute:   func() {},
		drift:     newDrift(opts),
	}
	return c
}

// Start launches a session, resuming resume's conversation when it is
// non-nil, and returns once the harness is ready for a message.
func Start(ctx context.Context, opts *Options, ws *harness.Workspace, resume *harness.ConversationRef) (*Conversation, error) {
	o, err := opts.normalised()
	if err != nil {
		return nil, err
	}
	if err := harness.RefuseText(o.Profile.Harness, Driver, ws); err != nil {
		return nil, err
	}
	spec, err := o.Profile.Command(ws, resume)
	if err != nil {
		return nil, err
	}
	if o.Profile.InstallHooks != nil {
		if err := o.Profile.InstallHooks(ws, spec, o.Hub.Command(o.Session)); err != nil {
			return nil, fmt.Errorf("tuidriver: installing %s's hooks: %w", o.Profile.Harness, err)
		}
	}
	c := newConversation(o)
	if resume != nil {
		c.id = resume.ID
	}
	// Routed before the session starts, so its first hook isn't missed.
	if err := c.route(); err != nil {
		c.abandon()
		return nil, err
	}
	err = o.Host.Start(ctx, &sessionhost.StartSpec{
		Name: o.Session, Argv: append([]string{spec.Path}, spec.Args...), Env: spec.Env, Dir: spec.Dir,
	})
	if err != nil {
		c.abandon()
		return nil, err
	}
	// A resumed id is known now, and its hooks may never repeat it.
	c.recordID(ctx)
	c.watch()
	// While the harness starts, which takes far longer.
	c.checkVersion(ctx, spec)
	if err := c.awaitReady(ctx); err != nil {
		_ = c.kill(c.boundedContext())
		return nil, err
	}
	if resume != nil {
		if err := c.checkResumed(ctx); err != nil {
			_ = c.kill(c.boundedContext())
			return nil, err
		}
	}
	return c, nil
}

// checkResumed fails a resume the harness says found no conversation. It
// says so before its TUI draws, so a ready screen shows it: checking once
// then needs no wait.
func (c *Conversation) checkResumed(ctx context.Context) error {
	if c.p.Markers.Gone == nil {
		return nil
	}
	screen, err := c.host.Capture(ctx, c.opts.Session)
	if err != nil {
		return fmt.Errorf("tuidriver: reading %s's screen after a resume: %w", c.p.Harness, err)
	}
	if line := c.p.Markers.gone(screen); line != "" {
		return fmt.Errorf("tuidriver: %s: %w (%s)", c.p.Harness, harness.ErrConversationGone, line)
	}
	return nil
}

// recordID tags the session with the conversation id, if it changed since
// the last successful tag, so Adopt reads it back after a restart.
func (c *Conversation) recordID(ctx context.Context) {
	c.mu.Lock()
	id, tagged := c.id, c.tagged
	c.mu.Unlock()
	if id == "" || id == tagged {
		return
	}
	if err := c.host.SetTag(ctx, c.opts.Session, conversationTag, id); err != nil {
		c.opts.Logger.Warn("tuidriver: recording the conversation id", "err", err)
		return
	}
	c.mu.Lock()
	c.tagged = id
	c.mu.Unlock()
}

// boundedContext bounds the kill a failed or abandoned operation falls back
// to, when the caller's context is already spent.
func (c *Conversation) boundedContext() context.Context {
	ctx, cancel := clock.WithDeadline(context.Background(), c.opts.Clock, c.opts.Clock.Now().Add(c.opts.ConfirmTimeout))
	context.AfterFunc(ctx, cancel)
	return ctx
}

// Adopt takes over a session that outlived the daemon that started it, by
// its name (opts.Session). Its state is read off the screen: it starts with
// Ready, then TurnStarted if a turn is running. Its conversation id is the
// session's tag; known, the caller's record of it, stands in for a tag that
// is missing (its write failed, and only a hook would have retried it),
// and the tag is written again. With neither, adoption fails: a
// conversation with no id would be stored over the caller's.
func Adopt(ctx context.Context, opts *Options, known string) (*Conversation, error) {
	o, err := opts.normalised()
	if err != nil {
		return nil, err
	}
	if _, err := o.Host.Status(ctx, o.Session); err != nil {
		return nil, err
	}
	id, err := o.Host.Tag(ctx, o.Session, conversationTag)
	if err != nil {
		return nil, err
	}
	tagged := id
	if id == "" {
		id = known
	}
	if id == "" {
		return nil, fmt.Errorf("%w: %s", errUntagged, o.Session)
	}
	screen, err := o.Host.Capture(ctx, o.Session)
	if err != nil {
		return nil, err
	}
	c := newConversation(o)
	c.id, c.tagged = id, tagged
	if err := c.route(); err != nil {
		c.abandon()
		return nil, err
	}
	c.recordID(ctx) // a no-op unless the tag was missing
	c.apply(func() []harness.Event {
		evs := []harness.Event{c.markReady()}
		if o.Profile.Markers.classify(screen) == screenBusy {
			evs = append(evs, c.turnStarted()...)
		}
		return evs
	})
	c.watch()
	return c, nil
}

// InTurn implements harness.TurnTeller.
func (c *Conversation) InTurn() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.turns.Running()
}

// ForgetTurn implements harness.TurnForgetter. A message still held for the
// turn's end never reached the harness, so it doesn't keep the turn: it is
// typed now, as at any turn's end. A screen that shows the harness busy
// after all opens a turn again.
func (c *Conversation) ForgetTurn() bool {
	forgot := false
	c.apply(func() []harness.Event {
		if c.closing || !c.turns.Forget() {
			return nil
		}
		forgot = true
		c.afterTurn()
		return []harness.Event{{Kind: harness.TurnEnded, Outcome: harness.TurnForgotten}}
	})
	return forgot
}

// abandon undoes a start that failed before its watchers ran.
func (c *Conversation) abandon() {
	c.unroute()
	c.cancel()
	c.events.Close()
}

func (c *Conversation) route() error {
	unroute, err := c.opts.Hub.Route(c.opts.Session, c.hook)
	if err != nil {
		return fmt.Errorf("tuidriver: routing %s's hooks: %w", c.opts.Session, err)
	}
	var once sync.Once
	c.unroute = func() { once.Do(unroute) }
	return nil
}

// watch starts the exit and screen watchers.
func (c *Conversation) watch() {
	c.wg.Add(2)
	go func() {
		defer c.wg.Done()
		c.watchExit()
	}()
	go func() {
		defer c.wg.Done()
		c.watchScreen()
	}()
}

func (c *Conversation) awaitReady(ctx context.Context) error {
	select {
	case <-c.readyCh:
		return nil
	case <-c.exited:
		// exitErr is set before exited closes, and nil for a clean exit.
		if c.exitErr == nil {
			return fmt.Errorf("tuidriver: %s exited before it was ready", c.p.Harness)
		}
		return fmt.Errorf("tuidriver: %s exited before it was ready: %w", c.p.Harness, c.exitErr)
	case <-ctx.Done():
		screen, _ := c.host.Capture(context.Background(), c.opts.Session)
		return fmt.Errorf("tuidriver: %s not ready: %w (screen: %s)", c.p.Harness, ctx.Err(), driverkit.LastLine(screen))
	}
}

// apply runs a state change and emits the events it returns, in order with
// every other source's.
func (c *Conversation) apply(change func() []harness.Event) {
	c.emitMu.Lock()
	defer c.emitMu.Unlock()
	c.mu.Lock()
	evs := change()
	c.mu.Unlock()
	if c.eventsClosed {
		return
	}
	// Never waiting for the consumer (driverkit.Events): a hook's answer,
	// which the harness waits on, comes after this.
	for i := range evs {
		if evs[i].At.IsZero() {
			evs[i].At = c.opts.Clock.Now()
		}
	}
	c.events.Push(evs...)
}

// The state transitions; c.mu is held.

func (c *Conversation) markReady() harness.Event {
	if !c.ready {
		c.ready = true
		close(c.readyCh)
	}
	return harness.Event{Kind: harness.Ready}
}

func (c *Conversation) turnStarted() []harness.Event {
	if !c.turns.Announce() {
		return nil
	}
	c.signalSubmitted()
	return []harness.Event{{Kind: harness.TurnStarted}}
}

func (c *Conversation) turnEnded(outcome harness.TurnOutcome) []harness.Event {
	ended, announced := c.turns.End()
	if !ended {
		return nil
	}
	c.afterTurn()
	if outcome == "" {
		outcome = harness.TurnCompleted
	}
	// A turn opened for a prompt that never started one ends quietly: a
	// TurnEnded without its TurnStarted would mislead the core.
	if !announced {
		return nil
	}
	return []harness.Event{{Kind: harness.TurnEnded, Outcome: outcome}}
}

// afterTurn clears what belonged to the turn that just ended, and sends on
// what was held for its end.
func (c *Conversation) afterTurn() {
	// A tool call the harness never reported ending (one refused at its
	// own prompt) ends with its turn.
	c.toolOpen = false
	c.endUnknownStretch()
	if len(c.pending) > 0 {
		c.spawnFlush()
	}
}

func (c *Conversation) signalSubmitted() {
	close(c.submitted)
	c.submitted = make(chan struct{})
}

// Ref implements harness.Conversation.
func (c *Conversation) Ref() harness.ConversationRef {
	c.mu.Lock()
	defer c.mu.Unlock()
	return harness.ConversationRef{Harness: c.p.Harness, Driver: Driver, ID: c.id}
}

// Events implements harness.Conversation.
func (c *Conversation) Events() <-chan harness.Event { return c.events.C() }

// usable says whether the conversation takes a Send or Interrupt: it
// still drives its session, and no Stop has begun.
func (c *Conversation) usable() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.released(); err != nil {
		return err
	}
	return c.turns.Refusal()
}

// live says whether the conversation still drives its session.
func (c *Conversation) live() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.released()
}

// released is why the conversation no longer drives its session: it
// exited, or Close let go of it. c.mu is held.
func (c *Conversation) released() error {
	if c.turns.Gone() {
		return errExited
	}
	if c.closing {
		return ErrClosed
	}
	return nil
}

// AttachPlan implements harness.Conversation: a person joins the session
// itself.
func (c *Conversation) AttachPlan(context.Context) (*harness.AttachPlan, error) {
	argv := c.host.AttachCommand(c.opts.Session)
	return &harness.AttachPlan{
		Kind: harness.Join, Command: &harness.LaunchSpec{Path: argv[0], Args: argv[1:]},
		Display: &harness.LaunchSpec{Path: argv[0], Args: append(argv[1:], "-f", "read-only", "-E")},
		Input:   func(ctx context.Context, data []byte) error { return c.host.Input(ctx, c.opts.Session, data) },
	}, nil
}

// Undelivered implements harness.Conversation: the messages Send took that
// no hook or pointer has delivered yet.
func (c *Conversation) Undelivered() []*harness.Message {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]*harness.Message(nil), c.pending...)
}
