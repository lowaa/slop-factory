package agents_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/fake"
	"github.com/lowaa/slop-factory/harness/fake/faketest"
	"github.com/lowaa/slop-factory/harness/testwait"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/fileinput"
	"github.com/lowaa/slop-factory/slop-bot/internal/liveconfig"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths/pathstest"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/transcript/store"
	"github.com/lowaa/slop-factory/slop-bot/internal/worktree"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/local"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/sqlitex/sqlitextest"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// The test binary doubles as the fake harness.
func TestMain(m *testing.M) { faketest.Main(m) }

var t0 = time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)

// fakeHarness runs the fake, with the re-exec env, for claude-code, or for
// each of names when given.
type fakeHarness struct {
	h     *fake.Harness
	names []string
	hooks *harnessHooks
}

func (f *fakeHarness) Harness(name string) (harness.AIHarness, bool) {
	names := f.names
	if names == nil {
		names = []string{"claude-code"}
	}
	if !slices.Contains(names, name) {
		return nil, false
	}
	return &envHarness{Harness: f.h, hooks: f.hooks}, true
}

// harnessHooks let a test break the harness where the fake can't: a start
// that fails or hangs, a Send that fails or blocks, a driver that can't
// steer. Unset hooks change nothing.
type harnessHooks struct {
	mu sync.Mutex
	// start runs before each start (resume is nil for a new agent); an
	// error fails it.
	start func(ctx context.Context, ws *harness.Workspace, resume *harness.ConversationRef) error
	// send runs before each Send; an error fails it, nothing sent.
	send func(ctx context.Context, agent ident.AgentID, msg *harness.Message) error
	// sent runs after each Send the harness took, before Send returns.
	sent func(agent ident.AgentID)
	// answered runs after each answer to a permission request the harness
	// took, before AnswerPermission returns.
	answered func(agent ident.AgentID)
	noSteer  bool
	// stop runs before each Stop.
	stop func(agent ident.AgentID)
	// attached makes a Stop without force refuse, as a TUI driver's does
	// with a person in the session.
	attached bool
	// hold makes a Send take the message and keep it, as a codec waiting
	// for a turn does: the conversation's Undelivered.
	hold bool
	// ignoresCancel makes a start carry on past its context's end, as a
	// harness's handshake that doesn't watch it would.
	ignoresCancel bool
	// forceFails, when set, runs in place of a forced Stop and is what it
	// returns: a driver whose kill timed out, the session still there.
	forceFails func() error
	// attachPlan, when set, fails every AttachPlan with what it returns.
	attachPlan func() error
	adopt      func(context.Context, ident.AgentID, string) (harness.Conversation, error)
}

func (h *harnessHooks) attachPlanFailing() func() error {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.attachPlan
}

func (h *harnessHooks) forceFailing() func() error {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.forceFails
}

func (h *harnessHooks) ignoringCancel() bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.ignoresCancel
}

func (h *harnessHooks) holds() bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.hold
}

func (h *harnessHooks) onStop(agent ident.AgentID) {
	if h == nil {
		return
	}
	h.mu.Lock()
	stop := h.stop
	h.mu.Unlock()
	if stop != nil {
		stop(agent)
	}
}

func (h *harnessHooks) onSent(agent ident.AgentID) {
	if h == nil {
		return
	}
	h.mu.Lock()
	sent := h.sent
	h.mu.Unlock()
	if sent != nil {
		sent(agent)
	}
}

func (h *harnessHooks) onAnswered(agent ident.AgentID) {
	if h == nil {
		return
	}
	h.mu.Lock()
	answered := h.answered
	h.mu.Unlock()
	if answered != nil {
		answered(agent)
	}
}

func (h *harnessHooks) isAttached() bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.attached
}

func (h *harnessHooks) set(f func(h *harnessHooks)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	f(h)
}

func (h *harnessHooks) get() (start func(context.Context, *harness.Workspace, *harness.ConversationRef) error,
	send func(context.Context, ident.AgentID, *harness.Message) error, noSteer bool) {
	if h == nil {
		return nil, nil, false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.start, h.send, h.noSteer
}

// envHarness adds the re-exec variables to every workspace, and the hooks.
type envHarness struct {
	*fake.Harness
	hooks *harnessHooks
}

func (e *envHarness) Features() *harness.Features {
	f := e.Harness.Features()
	if e.hooks != nil {
		e.hooks.mu.Lock()
		defer e.hooks.mu.Unlock()
		f.Adopt = e.hooks.adopt
	}
	return f
}

func (e *envHarness) Capabilities() harness.Capabilities {
	c := e.Harness.Capabilities()
	if _, _, noSteer := e.hooks.get(); noSteer {
		c.MidTurnSteer = false
	}
	return c
}

func (e *envHarness) Start(ctx context.Context, ws *harness.Workspace, resume *harness.ConversationRef) (harness.Conversation, error) {
	if start, _, _ := e.hooks.get(); start != nil {
		if err := start(ctx, ws, resume); err != nil {
			return nil, err
		}
	}
	faketest.FakeEnv(ws.Env)
	if e.hooks.ignoringCancel() {
		ctx = context.WithoutCancel(ctx)
	}
	conv, err := e.Harness.Start(ctx, ws, resume)
	if err != nil {
		return nil, err
	}
	return &hookedConversation{Conversation: conv, agent: ws.Agent, hooks: e.hooks}, nil
}

type hookedConversation struct {
	harness.Conversation
	agent ident.AgentID
	hooks *harnessHooks

	mu   sync.Mutex
	held []*harness.Message
}

func (c *hookedConversation) Send(ctx context.Context, msg *harness.Message) error {
	if _, send, _ := c.hooks.get(); send != nil {
		if err := send(ctx, c.agent, msg); err != nil {
			return err
		}
	}
	if c.hooks.holds() {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.held = append(c.held, msg)
		return nil
	}
	if err := c.Conversation.Send(ctx, msg); err != nil {
		return err
	}
	c.hooks.onSent(c.agent)
	return nil
}

func (c *hookedConversation) AnswerPermission(ctx context.Context, a *harness.PermissionAnswer) error {
	p, ok := c.Conversation.(harness.Permitter)
	if !ok {
		return harness.ErrNoRequest
	}
	if err := p.AnswerPermission(ctx, a); err != nil {
		return err
	}
	c.hooks.onAnswered(c.agent)
	return nil
}

func (c *hookedConversation) PendingPermissions() []string {
	if p, ok := c.Conversation.(harness.Permitter); ok {
		return p.PendingPermissions()
	}
	return nil
}

func (c *hookedConversation) ForgetTurn() bool {
	f, ok := c.Conversation.(harness.TurnForgetter)
	return ok && f.ForgetTurn()
}

func (c *hookedConversation) Undelivered() []*harness.Message {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append(c.held, c.Conversation.Undelivered()...)
}

func (c *hookedConversation) AttachPlan(ctx context.Context) (*harness.AttachPlan, error) {
	if fails := c.hooks.attachPlanFailing(); fails != nil {
		return nil, fails()
	}
	return c.Conversation.AttachPlan(ctx)
}

func (c *hookedConversation) Stop(ctx context.Context, force bool) error {
	c.hooks.onStop(c.agent)
	if fails := c.hooks.forceFailing(); force && fails != nil {
		return fails()
	}
	if c.hooks.isAttached() && !force {
		return harness.ErrAttached
	}
	return c.Conversation.Stop(ctx, force)
}

// callLog is what a fake was called with. The manager's goroutines may still
// be adding to it, a test's teardown included, so it is read as a copy.
type callLog[T any] struct {
	mu    sync.Mutex
	calls []T
}

func (l *callLog[T]) add(c T) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls = append(l.calls, c)
}

// all is every call so far. That one isn't among them says nothing until
// the test has waited for what would have made it.
func (l *callLog[T]) all() []T {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.calls)
}

// recordingWorktrees stands in for git: worktree behaviour is tested
// against real git in its own package.
type recordingWorktrees struct {
	// publish, when set, answers Publish; published are its calls.
	publish   func(wip bool) (*worktree.Published, error)
	published callLog[publishCall]
	// landed is what Check finds landed.
	landed   []worktree.Landing
	mu       sync.Mutex
	created  callLog[ident.TicketID]
	cleanups callLog[ident.TicketID]
	removed  callLog[string]
	dir      string
	// leftover, when set, is reported alongside each removal, as the real
	// manager does for branches it couldn't delete.
	leftover error
	// beforeCreate, when set, runs before each Create; an error fails it.
	beforeCreate func(ctx context.Context) error
	// beforeCleanup, when set, runs once, before the next Cleanup.
	beforeCleanup func()
	// onDisk is what Scan finds.
	onDisk []*worktree.Worktree
	// head and ahead are what Describe reports for each worktree.
	head        string
	ahead       []string
	describeErr error
	// describe, when set, answers Describe; otherwise every worktree is on
	// its ticket's first branch.
	describe func(*worktree.Worktree) (*worktree.Description, error)
}

type publishCall struct {
	ticket ident.TicketID
	repo   string
	wip    bool
}

func (w *recordingWorktrees) Publish(_ context.Context, ticket ident.TicketID, wt *worktree.Worktree, wip bool) (*worktree.Published, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.published.add(publishCall{ticket: ticket, repo: wt.Repo, wip: wip})
	if w.publish != nil {
		return w.publish(wip)
	}
	branch := "slop-bot/t" + string(ticket) + "/work"
	return &worktree.Published{Pushed: []string{branch}, Remote: []string{branch}}, nil
}

// Prefix names every ticket's branches as before store ids.
func (*recordingWorktrees) Prefix(_ context.Context, ticket ident.TicketID) (string, error) {
	return worktree.TicketBranches("", ticket), nil
}

func (w *recordingWorktrees) Describe(ctx context.Context, wt *worktree.Worktree) (*worktree.Description, error) {
	w.mu.Lock()
	describe := w.describe
	head, ahead, describeErr := w.head, w.ahead, w.describeErr
	w.mu.Unlock()
	if describe != nil {
		return describe(wt)
	}
	if describeErr != nil {
		return nil, describeErr
	}
	return &worktree.Description{
		Branch: "slop-bot/t" + string(wt.Ticket) + "/work", Base: "origin/main",
		Head: head, Ahead: ahead, AheadCount: len(ahead),
	}, nil
}

func (w *recordingWorktrees) CurrentBranch(ctx context.Context, wt *worktree.Worktree) (string, error) {
	d, err := w.Describe(ctx, wt)
	if err != nil {
		return "", err
	}
	return d.Branch, nil
}

func (w *recordingWorktrees) Scan(context.Context) ([]*worktree.Worktree, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.onDisk, nil
}

func (w *recordingWorktrees) Create(ctx context.Context, ticket ident.TicketID, repos []string, primary string) ([]*worktree.Worktree, error) {
	w.mu.Lock()
	before := w.beforeCreate
	w.mu.Unlock()
	if before != nil {
		if err := before(ctx); err != nil {
			return nil, err
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.created.add(ticket)
	var out []*worktree.Worktree
	for _, r := range repos {
		p := filepath.Join(w.dir, "t"+string(ticket)+"-"+r)
		if err := os.MkdirAll(p, 0o700); err != nil {
			return nil, err
		}
		out = append(out, &worktree.Worktree{Ticket: ticket, Repo: r, Path: p, Branch: "slop-bot/t" + string(ticket) + "/work", Primary: r == primary})
	}
	return out, nil
}

func (w *recordingWorktrees) Cleanup(_ context.Context, ticket ident.TicketID, wts []*worktree.Worktree) []*worktree.CleanupResult {
	w.mu.Lock()
	before := w.beforeCleanup
	w.beforeCleanup = nil
	w.mu.Unlock()
	if before != nil {
		before()
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.cleanups.add(ticket)
	out := make([]*worktree.CleanupResult, 0, len(wts))
	for _, wt := range wts {
		// The real manager runs git in RepoPath: cleanup must be handed it.
		if wt.RepoPath == "" {
			out = append(out, &worktree.CleanupResult{Worktree: wt, Err: errors.New("no repo path")})
			continue
		}
		w.removed.add(wt.Path)
		out = append(out, &worktree.CleanupResult{Worktree: wt, Removed: true, Err: w.leftover})
	}
	return out
}

// racingTickets runs a test's hook just before the next status update the
// manager makes, then reports how that update went. It can also fail a
// ticket's reads, run a hook on the next read, or lose its feed events, as
// a remote backend might.
type racingTickets struct {
	tickets.TicketingSystem
	mu sync.Mutex
	// lists counts ticket listings (countLists); listing, when set, runs
	// before each one.
	lists   *atomic.Int32
	listing func()
	listed  func([]*tickets.Ticket)
	// claimsMade counts claims (claimElsewhereFirst); elsewhere is the
	// machine the next claim loses to.
	claimsMade      *atomic.Int32
	elsewhere       ident.MachineID
	elsewhereTicket ident.TicketID
	lostClaim       chan struct{}
	before          func()
	result          chan error
	// getErr and updateErr, when set, fail the reads and status updates of
	// the tickets they name, with the error they return.
	getErr, updateErr, commentErr map[ident.TicketID]error
	// releaseErr, when set, fails every release; released, when set, runs
	// once, after the next.
	releaseErr error
	released   func()
	// updateFailed, when set, hears of each status update failed so.
	updateFailed chan struct{}
	// handled, when set, hears of each cursor the feed is handled up to.
	handled chan tickets.Cursor
	// lost are tickets whose feed events are dropped, as a remote backend
	// might lose them; unsent, kinds of event dropped, as a server too old
	// to send them would; relabelled, tickets whose events come as another
	// kind, as a newer server's would to this slop-bot.
	lost       map[ident.TicketID]bool
	unsent     map[tickets.EventKind]bool
	relabelled map[ident.TicketID]tickets.EventKind
	// gets counts each ticket's reads, once countGets starts it.
	gets map[ident.TicketID]int
	// claimErr, when set, refuses every claim, reporting it on claimed.
	claimErr   error
	claimed    chan ident.TicketID
	eventsOnce sync.Once
	events     chan tickets.TicketEvent
	done       <-chan struct{}
	// handedOn is the cursor of the last event the manager took, or that
	// was dropped; moved is closed, and made again, as it moves.
	handedOn tickets.Cursor
	moved    chan struct{}
}

var errBackendAway = errors.New("racing: the ticketing backend is away")

// The fixture's feed cursor key and machine, as the daemon's backend and
// state.db would give them.
const (
	cursorKey                 = "local"
	machine   ident.MachineID = "test-machine"
)

// healGet ends failGet's failures of ticket id.
func (r *racingTickets) healGet(id ident.TicketID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.getErr, id)
}

// getHook is what afterGet has a call run, carried by the call's ctx.
type getHook struct {
	ticket ident.TicketID
	once   sync.Once
	do     func()
}

type getHookKey struct{}

// afterGet is a ctx for the call under test, which runs do once, just after
// the call's first Get of ticket has read it: the call then acts on a read
// that do has made stale. No other reader runs do: the scheduler reads the
// ticket whenever it likes, and would run it on its own goroutine, unwaited
// for, and leave the call under test without it.
func (*racingTickets) afterGet(ctx context.Context, ticket ident.TicketID, do func()) context.Context {
	return context.WithValue(ctx, getHookKey{}, &getHook{ticket: ticket, do: do})
}

// lose drops ticket's feed events from now on.
func (r *racingTickets) lose(ticket ident.TicketID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.lost == nil {
		r.lost = map[ident.TicketID]bool{}
	}
	r.lost[ticket] = true
}

// dontSend drops every event of kind from now on.
func (r *racingTickets) dontSend(kind tickets.EventKind) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.unsent == nil {
		r.unsent = map[tickets.EventKind]bool{}
	}
	r.unsent[kind] = true
}

// relabel sends ticket's events as kind from now on.
func (r *racingTickets) relabel(ticket ident.TicketID, kind tickets.EventKind) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.relabelled == nil {
		r.relabelled = map[ident.TicketID]tickets.EventKind{}
	}
	r.relabelled[ticket] = kind
}

// Events is the backend's feed less the lost tickets' events and the unsent
// kinds, with the relabelled tickets' as their new kind. One forwarder
// serves every manager the test starts, as the backend's one feed does.
func (r *racingTickets) Events() <-chan tickets.TicketEvent {
	r.eventsOnce.Do(func() {
		src := r.TicketingSystem.Events()
		r.events = make(chan tickets.TicketEvent)
		go func() {
			defer close(r.events)
			for ev := range src {
				r.mu.Lock()
				lost := r.lost[ev.Ticket] || r.unsent[ev.Kind]
				if kind, ok := r.relabelled[ev.Ticket]; ok {
					ev.Kind = kind
				}
				r.mu.Unlock()
				if !lost {
					select {
					case r.events <- ev:
					case <-r.done:
						return
					}
				}
				r.handOn(ev.Cursor)
			}
		}()
	})
	return r.events
}

func (r *racingTickets) handOn(to tickets.Cursor) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.handedOn = to
	if r.moved != nil {
		close(r.moved)
	}
	r.moved = make(chan struct{})
}

// waitHandedOn waits until the manager has been given every event up to
// the feed's seq.
func (r *racingTickets) waitHandedOn(ctx context.Context, seq int64) error {
	for {
		r.mu.Lock()
		if r.moved == nil {
			r.moved = make(chan struct{})
		}
		at, moved := r.handedOn, r.moved
		r.mu.Unlock()
		if got, _ := strconv.ParseInt(string(at), 10, 64); got >= seq {
			return nil
		}
		select {
		case <-moved:
		case <-ctx.Done():
			return fmt.Errorf("the feed handed on %q, not yet %d: %w", at, seq, ctx.Err())
		}
	}
}

// refuseClaims makes every claim from now on fail with err, as when another
// machine claims a ticket between this one's read and its claim, and
// reports each claim refused on the channel it returns.
func (r *racingTickets) refuseClaims(err error) <-chan ident.TicketID {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.claimErr, r.claimed = err, make(chan ident.TicketID, 8)
	return r.claimed
}

// countLists counts every ticket listing from now on, running before
// (when set) first.
func (r *racingTickets) countLists(before func()) *atomic.Int32 {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lists, r.listing = &atomic.Int32{}, before
	return r.lists
}

// afterLists runs do with each ticket listing's result from now on, before
// the lister has it; nil ends it.
func (r *racingTickets) afterLists(do func([]*tickets.Ticket)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.listed = do
}

func (r *racingTickets) List(ctx context.Context, q *tickets.Query) (*tickets.TicketPage, error) {
	r.mu.Lock()
	n, before, after := r.lists, r.listing, r.listed
	r.mu.Unlock()
	if n != nil {
		n.Add(1)
	}
	if before != nil {
		before()
	}
	page, err := r.TicketingSystem.List(ctx, q)
	if err == nil && after != nil {
		after(page.Tickets)
	}
	return page, err
}

// claimElsewhere makes the next claim of ticket lose to machine, as a
// claim does when another machine took the ticket after this one read it:
// the ticket is claimed by machine, and the claim refused, and lost is
// closed. It counts every claim from now on.
func (r *racingTickets) claimElsewhere(ticket ident.TicketID, machine ident.MachineID) (claims *atomic.Int32, lost <-chan struct{}) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.claimsMade = &atomic.Int32{}
	r.elsewhere, r.elsewhereTicket, r.lostClaim = machine, ticket, make(chan struct{})
	return r.claimsMade, r.lostClaim
}

func (r *racingTickets) Claim(ctx context.Context, by ident.Principal, id ident.TicketID, machine *tickets.Machine) (*tickets.Ticket, error) {
	r.mu.Lock()
	err, claimed := r.claimErr, r.claimed
	counter, elsewhere, lost := r.claimsMade, ident.MachineID(""), r.lostClaim
	if r.elsewhere != "" && id == r.elsewhereTicket {
		elsewhere, r.elsewhere = r.elsewhere, ""
	}
	r.mu.Unlock()
	if counter != nil {
		counter.Add(1)
	}
	if elsewhere != "" {
		_, cerr := r.TicketingSystem.Claim(ctx, by, id, &tickets.Machine{ID: elsewhere})
		close(lost)
		if cerr != nil {
			return nil, cerr
		}
		return nil, tickets.ErrClaimed
	}
	if err != nil {
		// A refused claim settles its start, and the scheduler's next pass
		// lists the still-free ticket and claims it again: the report must
		// never block, or a test that reads only the first would leave a
		// claim, and the start place it holds, stuck once the buffer fills.
		select {
		case claimed <- id:
		default:
		}
		return nil, err
	}
	return r.TicketingSystem.Claim(ctx, by, id, machine)
}

// countGets counts every ticket's reads from now on, from zero.
func (r *racingTickets) countGets() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.gets = map[ident.TicketID]int{}
}

// getsOf is how often ticket id was read since countGets.
func (r *racingTickets) getsOf(id ident.TicketID) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.gets[id]
}

// failGet makes reading ticket id fail with err, from now on, reads
// already under way included.
func (r *racingTickets) failGet(id ident.TicketID, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.getErr == nil {
		r.getErr = map[ident.TicketID]error{}
	}
	r.getErr[id] = err
}

// failComments makes a comment on ticket id fail with err, from now on.
func (r *racingTickets) failComments(id ident.TicketID, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.commentErr == nil {
		r.commentErr = map[ident.TicketID]error{}
	}
	r.commentErr[id] = err
}

func (r *racingTickets) Comment(ctx context.Context, by ident.Principal, id ident.TicketID, body string) (*tickets.Comment, error) {
	r.mu.Lock()
	err := r.commentErr[id]
	r.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return r.TicketingSystem.Comment(ctx, by, id, body)
}

// failRelease makes every release fail with err, until it is nil.
func (r *racingTickets) failRelease(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.releaseErr = err
}

// onRelease runs do once, after the next release.
func (r *racingTickets) onRelease(do func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.released = do
}

func (r *racingTickets) Release(ctx context.Context, by ident.Principal, id ident.TicketID, machine ident.MachineID) (*tickets.Ticket, error) {
	r.mu.Lock()
	err, do := r.releaseErr, r.released
	r.released = nil
	r.mu.Unlock()
	if err != nil {
		return nil, err
	}
	tk, err := r.TicketingSystem.Release(ctx, by, id, machine)
	if do != nil {
		do()
	}
	return tk, err
}

// failUpdate makes a status update of ticket id fail with err, from now on.
func (r *racingTickets) failUpdate(id ident.TicketID, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.updateErr == nil {
		r.updateErr = map[ident.TicketID]error{}
	}
	r.updateErr[id] = err
}

// updatesAway fails ticket's status updates as an outage would, until heal.
// failed hears of the first.
func (r *racingTickets) updatesAway(id ident.TicketID) (failed <-chan struct{}, heal func()) {
	ch := make(chan struct{}, 1)
	r.failUpdate(id, fmt.Errorf("%w: refused", tickets.ErrUnreachable))
	r.mu.Lock()
	defer r.mu.Unlock()
	r.updateFailed = ch
	return ch, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		delete(r.updateErr, id)
	}
}

// hearHandled reports the cursors the server is told are handled.
func (r *racingTickets) hearHandled() <-chan tickets.Cursor {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.handled = make(chan tickets.Cursor, 1)
	return r.handled
}

// Handled is what a ticket server has beyond the contract.
func (r *racingTickets) Handled(_ context.Context, upTo tickets.Cursor) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	select {
	case r.handled <- upTo:
	default:
	}
	return nil
}

func (r *racingTickets) Get(ctx context.Context, id ident.TicketID) (*tickets.Ticket, error) {
	r.mu.Lock()
	injected := r.getErr[id]
	if r.gets != nil {
		r.gets[id]++
	}
	r.mu.Unlock()
	if injected != nil {
		return nil, injected
	}
	t, err := r.TicketingSystem.Get(ctx, id)
	// Looked up again after the read: a read already under way when failGet
	// ran may have seen what the test changed since, and must fail too, or a
	// background sync acts on it.
	if injected := r.injectedGetErr(id); injected != nil {
		return nil, injected
	}
	if hook, ok := ctx.Value(getHookKey{}).(*getHook); ok && hook.ticket == id {
		hook.once.Do(hook.do)
	}
	return t, err
}

func (r *racingTickets) injectedGetErr(id ident.TicketID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.getErr[id]
}

// heldReads is a backend whose reads wait inside it until the test lets them
// go, so a test can act while one is under way.
type heldReads struct {
	tickets.TicketingSystem
	reading, release chan struct{}
}

func (h *heldReads) Get(_ context.Context, id ident.TicketID) (*tickets.Ticket, error) {
	close(h.reading)
	<-h.release
	return &tickets.Ticket{ID: id}, nil
}

func TestARacingReadUnderWayWhenItsFailureIsInjectedFails(t *testing.T) {
	t.Parallel()
	backend := &heldReads{reading: make(chan struct{}), release: make(chan struct{})}
	r := &racingTickets{TicketingSystem: backend}
	got := make(chan error, 1)
	go func() {
		_, err := r.Get(t.Context(), "t1")
		got <- err
	}()

	<-backend.reading
	injected := errors.New("tickets are gone")
	r.failGet("t1", injected)
	close(backend.release)

	assert.ErrorIs(t, <-got, injected, "a read overlapping failGet may have seen what came after it")
}

// arm makes the next status update run before first, and report on result.
func (r *racingTickets) arm(before func()) <-chan error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.before, r.result = before, make(chan error, 1)
	return r.result
}

func (r *racingTickets) Update(ctx context.Context, by ident.Principal, id ident.TicketID, change *tickets.TicketChange) (*tickets.Ticket, error) {
	r.mu.Lock()
	before, result := r.before, r.result
	if change.Status != nil {
		r.before, r.result = nil, nil
	} else {
		before, result = nil, nil
	}
	fail, failed := r.updateErr[id], r.updateFailed
	r.mu.Unlock()
	if fail != nil && change.Status != nil {
		select {
		case failed <- struct{}{}:
		default:
		}
		return nil, fail
	}
	if before != nil {
		before()
	}
	t, err := r.TicketingSystem.Update(ctx, by, id, change)
	if result != nil {
		result <- err
	}
	return t, err
}

type fixture struct {
	// tune, when set, adjusts the options of each manager started after.
	tune     func(*agents.Options)
	files    fileinput.Target
	reviews  agents.Reviews
	projects agents.Projects
	t        *testing.T
	ctl      *fake.Controller
	// names are the harnesses the fake runs as, kept across restarts.
	names []string
	state *state.State
	// stateDB is state's database, for a test to make a write fail (failOn).
	stateDB *sqlitex.DB
	// logs is what the manager logged.
	logs    *logBuffer
	tickets *local.System
	// racing is the ticketing system the manager sees: tickets, with a hook
	// that can land a write between the manager's read and its update.
	racing *racingTickets
	hooks  *harnessHooks
	clock  *clock.Fake
	wts    *recordingWorktrees
	cfg    *config.Config
	// limits are the concurrency limits in force: cfg's, and the
	// overrides a test sets.
	limits  *liveconfig.Live
	paths   *paths.Paths
	mgr     *agents.Manager
	cursor  int64
	archive *store.Archive
	// transcripts is where the fakes keep theirs.
	transcripts string
	// creds issues the agents' tokens: control's, unless a test gives its own.
	creds agents.Credentials
	// self is this test binary, the fake's TUI for a hand-over.
	self string
	// stepped fixtures' schedulers make a pass only when the test asks
	// (newSteppedFixture); step asks the running manager's for one.
	stepped bool
	step    func(context.Context) error
	// ticketsDB is a stepped fixture's own way to the ticket database.
	ticketsDB *sqlitex.DB
}

// newSteppedFixture is newFixture with a scheduler that makes a pass only
// when the test calls pass: for a test of what one pass does, or one a pass
// at the wrong moment would break. What only a scheduler running by itself
// can show is freeRunning's.
func newSteppedFixture(t *testing.T, cfgYAML string) *fixture {
	t.Helper()
	return newFixtureOf(t, &fixtureSpec{config: cfgYAML, creds: control.AgentTokens{}, stepped: true})
}

// fixtureSpec is what a fixture is made with.
type fixtureSpec struct {
	config string
	// names are the harnesses the fake runs as (claude-code when nil).
	names []string
	creds agents.Credentials
	// extraRepos are appended to the app repo's entry in the config.
	extraRepos string
	stepped    bool
}

func newFixture(t *testing.T, cfgYAML string) *fixture {
	t.Helper()
	return newFixtureFor(t, cfgYAML, nil)
}

// newFixtureFor runs the fake for each harness in names (claude-code when
// nil).
func newFixtureFor(t *testing.T, cfgYAML string, names []string) *fixture {
	t.Helper()
	return newFixtureWith(t, cfgYAML, names, control.AgentTokens{})
}

// newFixtureWith is newFixtureFor with creds issuing the tokens.
func newFixtureWith(t *testing.T, cfgYAML string, names []string, creds agents.Credentials) *fixture {
	t.Helper()
	return newFixtureWithRepos(t, cfgYAML, names, creds, "")
}

// newFixtureWithRepos is newFixtureWith with extra repos appended to the app
// repo's entry in the config.
func newFixtureWithRepos(t *testing.T, cfgYAML string, names []string, creds agents.Credentials, extraRepos string) *fixture {
	t.Helper()
	return newFixtureOf(t, &fixtureSpec{config: cfgYAML, names: names, creds: creds, extraRepos: extraRepos})
}

func newFixtureOf(t *testing.T, spec *fixtureSpec) *fixture {
	t.Helper()
	dir := t.TempDir()
	ctx := context.Background()
	quiet := slog.New(slog.DiscardHandler)
	ctl, err := fake.NewController()
	require.NoError(t, err)
	cfg, err := config.Parse([]byte(spec.config+"\nrepos: [{name: app, path: "+filepath.Join(dir, "repo")+"}"+spec.extraRepos+"]\n"), dir, dir)
	require.NoError(t, err)
	p := pathstest.Linux(t, dir, "/tmp")
	clk := clock.NewFake(t0)
	// Both databases start as copies of ones migrated once per test
	// binary: migrating from scratch was most of a test's own time.
	sqlitextest.Seed(t, filepath.Join(dir, "state.db"), state.Migrations())
	sqlitextest.Seed(t, filepath.Join(dir, "tickets.db"), local.Migrations())
	stateDB, err := sqlitex.Open(ctx, &sqlitex.Options{Path: filepath.Join(dir, "state.db"), Migrations: state.Migrations(), Logger: quiet})
	require.NoError(t, err)
	t.Cleanup(func() { _ = stateDB.Close() })
	st := state.New(stateDB, clk)
	t.Cleanup(func() { _ = st.Close() })
	ts, err := local.Open(ctx, &local.Options{Path: filepath.Join(dir, "tickets.db"), Config: tickets.Config{AgentsMaySetUrgent: true}, Logger: quiet, Clock: clk})
	require.NoError(t, err)
	t.Cleanup(func() { _ = ts.Close() })
	require.NoError(t, ts.Start(ctx, ""))
	self, err := os.Executable()
	require.NoError(t, err)
	archive, err := store.NewArchive(&store.ArchiveOptions{
		Dir: p.TranscriptsDir(), Index: st.Transcripts, Retain: cfg.Retention.Transcripts.D(), Clock: clk,
	})
	require.NoError(t, err)
	f := &fixture{t: t, self: self, creds: spec.creds, stepped: spec.stepped, ctl: ctl, state: st, stateDB: stateDB, logs: &logBuffer{}, tickets: ts, racing: &racingTickets{TicketingSystem: ts, done: t.Context().Done()}, clock: clk, cfg: cfg, paths: p,
		wts: &recordingWorktrees{dir: filepath.Join(dir, "ws")}, hooks: &harnessHooks{}, archive: archive, transcripts: filepath.Join(dir, "fake-transcripts"), names: spec.names}
	require.NoError(t, os.MkdirAll(f.transcripts, 0o700))
	if f.stepped {
		f.ticketsDB, err = sqlitex.Open(ctx, &sqlitex.Options{Path: filepath.Join(dir, "tickets.db"), Migrations: local.Migrations(), Logger: quiet})
		require.NoError(t, err)
		t.Cleanup(func() { _ = f.ticketsDB.Close() })
	}
	f.limits, err = liveconfig.Load(ctx, &liveconfig.Options{
		Config: cfg, Concurrency: st.Concurrency, Defaults: st.Settings, Events: st.Events, Logger: quiet,
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		if t.Failed() {
			evs, _ := st.Events.ReadAfter(context.Background(), 0, 500)
			for _, e := range evs {
				t.Logf("event %d %s %s %s %s", e.Seq, e.Type, e.Agent, e.Ticket, e.Payload)
			}
		}
	})
	f.mgr = f.newManager(&fakeHarness{h: f.fakeHarness(), names: f.names, hooks: f.hooks})
	require.NoError(t, f.mgr.Start(ctx))
	stopInCleanup(t, func() *agents.Manager { return f.mgr })
	closeInCleanup(t, ctl)
	if testwait.Mutating() {
		// Registered last, so it runs first: the drains above would wait on
		// what the broken run left open.
		t.Cleanup(func() {
			if t.Failed() {
				os.Exit(1)
			}
		})
	}
	return f
}

// restartWith stops the manager, which drains (end any turn in flight
// first, or it waits), runs between while no manager runs, and starts a new
// one over the same state.
func (f *fixture) restartWith(between func()) *agents.Manager {
	f.t.Helper()
	require.NoError(f.t, f.mgr.Stop(f.ctx()))
	if between != nil {
		between()
	}
	return f.startAgain()
}

// startAgain starts a new manager over the state f's stopped one left.
func (f *fixture) startAgain() *agents.Manager {
	f.t.Helper()
	m := f.newManager(&fakeHarness{h: f.fakeHarness(), names: f.names, hooks: f.hooks})
	require.NoError(f.t, m.Start(context.Background()))
	stopInCleanup(f.t, func() *agents.Manager { return m })
	closeInCleanup(f.t, f.ctl)
	f.mgr = m
	return m
}

// fakeHarness is the fake as the manager runs it: in this process, as the
// tests are about what drives a conversation, not the process it runs in,
// and on the test's clock, as the manager is. In process a signal ends the
// fake at once, so no kill grace is waited out on it. A hand-over still
// runs the fake's TUI as a process of its own.
func (f *fixture) fakeHarness() *fake.Harness {
	return &fake.Harness{Files: f.files.Caps, Binary: f.self, InProcess: true, Control: f.ctl.Socket(), TranscriptDir: f.transcripts, Logger: slog.New(slog.DiscardHandler), Clock: f.clock}
}

func (f *fixture) newManager(h agents.Harnesses) *agents.Manager {
	m, err := agents.New(f.options(h))
	require.NoError(f.t, err)
	if f.stepped {
		f.step = m.StepScheduler()
	}
	return m
}

func (f *fixture) options(h agents.Harnesses) *agents.Options {
	o := &agents.Options{
		Files:             f.files,
		RequireAssignment: f.cfg.Ticketing.System == config.TicketingGitHub, Config: f.limits, Concurrency: f.limits, Paths: f.paths, State: f.state, Tickets: f.racing, CursorKey: cursorKey, Machine: machine, Harnesses: h,
		Worktrees: f.wts, User: "ada", Logger: slog.New(slog.NewTextHandler(io.MultiWriter(testWriter{f.t}, f.logs), nil)), Clock: f.clock, CLI: "/usr/bin/slop-bot",
		Transcripts: store.NewLibrary(h, f.archive), Credentials: f.creds, Reviews: f.reviews, Projects: f.projects,
	}
	if f.tune != nil {
		f.tune(o)
	}
	return o
}

// pass has the scheduler make a pass, and waits for its end. Stepped, it is
// the one pass, and sees every ticket change made before the call.
func (f *fixture) pass() {
	f.t.Helper()
	require.NoError(f.t, f.schedulerPass(f.ctx()))
}

// schedulerPass is pass for a caller not on the test's goroutine.
func (f *fixture) schedulerPass(ctx context.Context) error {
	if !f.stepped {
		return f.mgr.SchedulerPass(ctx)
	}
	var end int64
	if err := f.ticketsDB.Reader().NewRaw("SELECT coalesce(max(seq), 0) FROM sqlite_sequence WHERE name='events'").Scan(ctx, &end); err != nil {
		return err
	}
	if err := f.racing.waitHandedOn(ctx, end); err != nil {
		return err
	}
	return f.step(ctx)
}

// passIfStepped makes the pass a scheduler running by itself makes for what
// the test just did.
func (f *fixture) passIfStepped() {
	f.t.Helper()
	if f.stepped {
		f.pass()
	}
}

// startsOver waits until every start has ended and asked for the pass it
// leaves to make, so a stepped scheduler's next pass is that one too: a pass
// gives no spare slot to background work while another is asked for.
func (f *fixture) startsOver() {
	f.t.Helper()
	select {
	case <-f.mgr.StartsSettled():
	case <-f.ctx().Done():
		require.FailNow(f.t, "a start never settled")
	}
}

// turnBegun has a's harness begin a turn, and waits until the agent is in it
// and so holds its slot.
func (f *fixture) turnBegun(s *fake.Session, a ident.Principal) {
	f.t.Helper()
	f.do(s, fake.Command{Cmd: fake.CmdTurnStart})
	f.await(agents.EventState, func(e *state.Event) bool { return e.Agent == a.Agent && toState(state.StateRefining)(e) })
}

// ctx bounds a step.
func (f *fixture) ctx() context.Context {
	f.t.Helper()
	return testwait.Step(f.t, "the manager's step")
}

// file creates a ticket as the user.
func (f *fixture) file(title string, mut func(*tickets.NewTicket)) *tickets.Ticket {
	f.t.Helper()
	nt := &tickets.NewTicket{Title: title, Assignee: "ada", Repos: []string{"app"}}
	if mut != nil {
		mut(nt)
	}
	tk, err := f.tickets.Create(context.Background(), ident.UserPrincipal(), nt)
	require.NoError(f.t, err)
	f.mgr.Kick()
	return tk
}

// await follows the event log until an event matches, and returns it.
func (f *fixture) await(typ string, match func(*state.Event) bool) *state.Event {
	f.t.Helper()
	return f.awaitExcept(typ, match, nil)
}

// awaitExcept is await that fails at once on an event matching unexpected:
// a broken run then fails on what went wrong, rather than by waiting out
// the step's deadline for an event that can no longer come.
func (f *fixture) awaitExcept(typ string, match, unexpected func(*state.Event) bool) *state.Event {
	f.t.Helper()
	ctx := f.ctx()
	for {
		evs, err := f.state.Events.Follow(ctx, f.cursor, 100)
		require.NoError(f.t, err, "waiting for %s", typ)
		for i := range evs {
			f.cursor = evs[i].Seq
			e := &evs[i]
			if string(e.Type) == typ && (match == nil || match(e)) {
				f.published(e)
				return e
			}
			if unexpected != nil && unexpected(e) {
				require.FailNow(f.t, "unexpected event", "waiting for %s, got %s %s %s", typ, e.Type, e.Agent, e.Payload)
			}
		}
	}
}

// inAnyOrder runs each of waits from the same place in the event log: agents
// let go together log what they do in no set order.
func (f *fixture) inAnyOrder(waits ...func()) {
	f.t.Helper()
	from, last := f.cursor, f.cursor
	for _, wait := range waits {
		f.cursor = from
		wait()
		last = max(last, f.cursor)
	}
	f.cursor = last
}

// published waits, for a move of an agent's state or a refused park, until
// the agent has published it: the event is logged first, and what the
// manager decides and reports by (whether the agent can be parked, or moved,
// and what a drain waits for) is what the agent published.
func (f *fixture) published(e *state.Event) {
	f.t.Helper()
	if e.Agent != "" && ofType("", agents.EventState, agents.EventParkRefused)(e) {
		f.mgr.Handled(f.ctx(), e.Agent)
	}
}

// count is how many events logged so far match.
func (f *fixture) count(match func(*state.Event) bool) int {
	f.t.Helper()
	evs, err := f.state.Events.ReadAfter(f.ctx(), 0, 10000)
	require.NoError(f.t, err)
	n := 0
	for i := range evs {
		if match(&evs[i]) {
			n++
		}
	}
	return n
}

// ofType matches an event of any of typs, for agent when it isn't "".
func ofType(agent ident.AgentID, typs ...string) func(*state.Event) bool {
	return func(e *state.Event) bool {
		return (agent == "" || e.Agent == agent) && slices.Contains(typs, string(e.Type))
	}
}

// gone matches an event that ends agent, or says its harness died: what a
// test waiting on the agent's next step rarely expects.
func gone(agent ident.AgentID) func(*state.Event) bool {
	ended := ofType(agent, agents.EventFinished, agents.EventReleased, agents.EventSpawnFailed)
	return func(e *state.Event) bool {
		return ended(e) || (e.Agent == agent && string(e.Type) == agents.EventState &&
			(toState(state.StateCrashed)(e) || toState(state.StateExited)(e)))
	}
}

func toState(to state.AgentState) func(*state.Event) bool {
	return func(e *state.Event) bool {
		var p map[string]string
		_ = json.Unmarshal(e.Payload, &p)
		return p["to"] == string(to)
	}
}

func (f *fixture) session() *fake.Session {
	f.t.Helper()
	s, err := f.ctl.Next(f.ctx())
	require.NoError(f.t, err)
	return s
}

func (f *fixture) do(s *fake.Session, cmds ...fake.Command) {
	f.t.Helper()
	for _, c := range cmds {
		_, err := s.Do(f.ctx(), c)
		require.NoError(f.t, err)
	}
}

func (f *fixture) user(s *fake.Session) *fake.Report {
	f.t.Helper()
	r, err := s.Expect(f.ctx(), fake.RepUser)
	require.NoError(f.t, err)
	return r
}

// startSettled waits until the start of ticket's agent has settled, and the
// agent has handled every event it was given before that: what it was
// kicked off with reaches the harness while its start still holds a place,
// its delivery still unheard of by its machine.
func (f *fixture) startSettled(ticket ident.TicketID) *state.Agent {
	f.t.Helper()
	require.NoError(f.t, f.mgr.WaitStart(f.ctx(), ticket), "ticket %s's start never settled", ticket)
	a := f.agentFor(ticket)
	f.mgr.Handled(f.ctx(), a.ID)
	return a
}

// passDuringKickOff has a scheduler pass come as each new agent's start is
// about to send its kick-off, as one an event for its ticket can: the
// ticket synced, the pass the sync asks for run, and the park of an agent
// whose ticket isn't the user's landed before the kick-off goes.
func (f *fixture) passDuringKickOff() {
	f.t.Helper()
	ctx := f.ctx()
	var seen sync.Map
	f.hooks.set(func(h *harnessHooks) {
		h.send = func(_ context.Context, id ident.AgentID, _ *harness.Message) error {
			if _, again := seen.LoadOrStore(id, true); !again {
				f.passBefore(ctx, id)
			}
			return nil
		}
	})
}

// passBefore is passDuringKickOff's pass for agent id. It runs on the
// start's goroutine, so it reports failures without stopping it.
func (f *fixture) passBefore(ctx context.Context, id ident.AgentID) {
	a, err := f.state.Agents.Get(ctx, id)
	if !assert.NoError(f.t, err) {
		return
	}
	tk, err := f.tickets.Get(ctx, a.Ticket)
	if !assert.NoError(f.t, err) {
		return
	}
	assert.NoError(f.t, f.mgr.Sync(ctx, tk.ID))
	assert.NoError(f.t, f.schedulerPass(ctx))
	if tk.AssigneeID == "ada" {
		return
	}
	for cursor := int64(0); ; {
		evs, err := f.state.Events.Follow(ctx, cursor, 100)
		if !assert.NoError(f.t, err, "waiting for agent %s's park", id) {
			return
		}
		for i := range evs {
			cursor = evs[i].Seq
			if evs[i].Agent == id && string(evs[i].Type) == agents.EventParked {
				return
			}
		}
	}
}

// kickedOff reads the kick-off of ticket's new agent from s, and waits for
// its start to settle.
func (f *fixture) kickedOff(s *fake.Session, ticket ident.TicketID) *state.Agent {
	f.t.Helper()
	f.user(s)
	return f.startSettled(ticket)
}

// turn plays one turn: the fake starts it, runs mid, and ends it.
func (f *fixture) turn(s *fake.Session, mid func()) {
	f.t.Helper()
	f.do(s, fake.Command{Cmd: fake.CmdTurnStart})
	if mid != nil {
		mid()
	}
	f.do(s, fake.Command{Cmd: fake.CmdTurnEnd})
}

func (f *fixture) agentFor(ticket ident.TicketID) *state.Agent {
	f.t.Helper()
	a, err := f.state.Agents.LiveForTicket(context.Background(), ticket)
	require.NoError(f.t, err)
	return a
}

const oneSlot = "concurrency: {max_active: 1, max_live: 4}\nagents: {nudges: 2}\n"

func TestAnAssignedTicketGetsAnAgentThatRefinesIt(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	tk := f.file("Add export", nil)
	f.await(agents.EventSpawned, nil)
	s := f.session()
	kick := f.user(s)
	assert.Contains(t, kick.Text, `assigned ticket `+string(tk.ID)+`: "Add export"`)
	assert.Contains(t, kick.Text, "refine it first")

	f.do(s, fake.Command{Cmd: fake.CmdTurnStart})
	f.await(agents.EventState, toState(state.StateRefining))
	assert.Equal(t, []ident.TicketID{tk.ID}, f.wts.created.all())
}

func TestUnassignedTicketsAreLeftAlone(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	f.file("nobody's", func(nt *tickets.NewTicket) { nt.Assignee = "" })
	f.file("mine", nil)
	ev := f.await(agents.EventSpawned, nil)
	mine := f.agentFor(ev.Ticket)
	tk, err := f.tickets.Get(context.Background(), mine.Ticket)
	require.NoError(t, err)
	assert.Equal(t, "mine", tk.Title)
}

func TestAnAgentThatStopsWithoutSayingWhyIsNudgedThenStalled(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSlot)
	tk := f.file("t", nil)
	s := f.session()
	f.kickedOff(s, tk.ID)
	f.turn(s, nil)
	nudge := f.user(s)
	assert.Contains(t, nudge.Text, "without saying why")
	f.turn(s, nil)
	f.user(s)
	f.turn(s, nil)
	f.await(agents.EventState, toState(state.StateStalled))
	f.await(agents.EventUserTold, func(e *state.Event) bool { return e.Agent == f.agentFor(tk.ID).ID })
}

// The kick-off is sent off the agent's actor, so its turn can begin, end
// and be nudged before the machine hears the kick-off went. Hearing it then
// mustn't end the run of nudges, nor count a turn that is over as begun.
func TestAKickOffHeardOfAfterItsTurnDoesntEndTheRunOfNudges(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSlot)
	release := make(chan struct{})
	var kickOff sync.Once
	f.hooks.set(func(h *harnessHooks) {
		h.sent = func(ident.AgentID) { kickOff.Do(func() { <-release }) }
	})
	tk := f.file("t", nil)
	s := f.session()
	f.user(s)
	f.turn(s, nil)
	f.user(s) // the first nudge
	close(release)
	f.startSettled(tk.ID)

	f.turn(s, nil)
	f.user(s) // the second, and last
	f.turn(s, nil)
	nudges := 0
	f.awaitExcept(agents.EventState, toState(state.StateStalled), func(e *state.Event) bool {
		if string(e.Type) == agents.EventNudged {
			nudges++
		}
		return nudges > 2
	})
}

func TestAskWaitsForTheUserAndTellAnswersIt(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	tk := f.file("t", nil)
	s := f.session()
	a := f.kickedOff(s, tk.ID)
	f.turn(s, func() {
		_, err := f.mgr.Ask(f.ctx(), ident.AgentPrincipal(a.ID, tk.ID), "CSV or XLSX?", []string{"CSV", "XLSX"}, "CSV")
		require.NoError(t, err)
	})
	f.await(agents.EventState, toState(state.StateWaitingUser))
	open, err := f.state.Messages.OpenAsks(context.Background())
	require.NoError(t, err)
	require.Len(t, open, 1)

	_, err = f.mgr.Tell(f.ctx(), ident.UserPrincipal(), string(a.ID), "CSV", false)
	require.NoError(t, err)
	answer := f.user(s)
	assert.Contains(t, answer.Text, "Message from the user")
	assert.Contains(t, answer.Text, "CSV")
	open, err = f.state.Messages.OpenAsks(context.Background())
	require.NoError(t, err)
	assert.Empty(t, open, "the user's tell answered the ask")
}

func TestDoneFinishesTheTicketAndCleansUp(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	tk := f.file("t", func(nt *tickets.NewTicket) { nt.Status = tickets.StatusOpen })
	s := f.session()
	a := f.kickedOff(s, tk.ID)
	f.turn(s, func() {
		require.NoError(t, f.mgr.Done(f.ctx(), ident.AgentPrincipal(a.ID, tk.ID), "Exported as CSV."))
	})
	f.await(agents.EventFinished, nil)
	got, err := f.tickets.Get(context.Background(), tk.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StatusDone, got.Status)
	require.NotEmpty(t, got.Comments)
	assert.Contains(t, got.Comments[len(got.Comments)-1].Body, "Exported as CSV.")
	assert.Equal(t, []ident.TicketID{tk.ID}, f.wts.cleanups.all())
	assert.Len(t, f.wts.removed.all(), 1, "the worktree was removed, not kept with an error")
	ended, err := f.state.Agents.Get(context.Background(), a.ID)
	require.NoError(t, err)
	assert.Equal(t, state.StateDone, ended.State)
}

// A worktree removed but with branches left behind is forgotten and the user
// still told why: the error isn't lost behind the removal.
func TestACleanupThatRemovedButFailedTellsTheUser(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	f.wts.mu.Lock()
	f.wts.leftover = errors.New("branch slop-bot/t1 is checked out elsewhere")
	f.wts.mu.Unlock()
	tk := f.file("t", func(nt *tickets.NewTicket) { nt.Status = tickets.StatusOpen })
	s := f.session()
	a := f.kickedOff(s, tk.ID)
	f.turn(s, func() {
		require.NoError(t, f.mgr.Done(f.ctx(), ident.AgentPrincipal(a.ID, tk.ID), "Exported as CSV."))
	})
	f.await(agents.EventFinished, nil)

	pending, err := f.state.Messages.Pending(context.Background(), state.UserParty)
	require.NoError(t, err)
	require.Len(t, pending, 1)
	assert.Contains(t, pending[0].Body, "couldn't fully clean up")
	assert.Contains(t, pending[0].Body, "checked out elsewhere")
	ended, err := f.state.Agents.Get(context.Background(), a.ID)
	require.NoError(t, err)
	assert.Empty(t, ended.Worktrees, "the removed worktree is no longer recorded")
}

func TestMaxActiveCountsAgentsInATurnOnly(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSlot)
	first := f.file("first", nil)
	s1 := f.session()
	f.user(s1)
	second := f.file("second", nil)
	f.mgr.Kick()
	a1 := f.agentFor(first.ID)

	// The first is in its turn: the second must wait.
	f.do(s1, fake.Command{Cmd: fake.CmdTurnStart})
	_, err := f.state.Agents.LiveForTicket(context.Background(), second.ID)
	assert.ErrorIs(t, err, state.ErrNotFound)

	// Asking frees the slot: a waiting agent holds its process, not a slot.
	_, err = f.mgr.Ask(f.ctx(), ident.AgentPrincipal(a1.ID, first.ID), "?", nil, "")
	require.NoError(t, err)
	f.do(s1, fake.Command{Cmd: fake.CmdTurnEnd})
	ev := f.await(agents.EventSpawned, func(e *state.Event) bool { return e.Ticket == second.ID })
	assert.Equal(t, second.ID, ev.Ticket)
}

func TestAnAnsweredAgentWaitsForASlotAheadOfNewWork(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSlot)
	first := f.file("first", nil)
	s1 := f.session()
	a1 := f.kickedOff(s1, first.ID)
	f.turn(s1, func() {
		_, err := f.mgr.Ask(f.ctx(), ident.AgentPrincipal(a1.ID, first.ID), "?", nil, "")
		require.NoError(t, err)
	})
	f.await(agents.EventState, toState(state.StateWaitingUser))
	second := f.file("second", nil)
	s2 := f.session()
	f.user(s2)
	f.do(s2, fake.Command{Cmd: fake.CmdTurnStart}) // the second holds the slot

	_, err := f.mgr.Tell(f.ctx(), ident.UserPrincipal(), string(a1.ID), "go ahead", false)
	require.NoError(t, err)
	// Tell delivers synchronously when it can: with the only slot taken, the
	// answer must still be waiting.
	pending, err := f.state.Messages.Pending(context.Background(), state.AgentParty(a1.ID))
	require.NoError(t, err)
	require.Len(t, pending, 1, "delivered while another agent held the only slot")
	third := f.file("third", nil)

	f.do(s2, fake.Command{Cmd: fake.CmdTurnEnd}) // frees the slot
	answer := f.user(s1)
	assert.Contains(t, answer.Text, "go ahead", "the answered agent got the freed slot")
	_, err = f.state.Agents.LiveForTicket(context.Background(), third.ID)
	assert.ErrorIs(t, err, state.ErrNotFound, "new work waits behind it")
	_ = second
}

func TestAMidTurnTellSteers(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	tk := f.file("t", nil)
	s := f.session()
	a := f.kickedOff(s, tk.ID)
	f.do(s, fake.Command{Cmd: fake.CmdTurnStart})
	f.await(agents.EventState, toState(state.StateRefining))
	_, err := f.mgr.Tell(f.ctx(), ident.UserPrincipal(), string(tk.ID), "main is red", false)
	require.NoError(t, err)
	got := f.user(s)
	assert.True(t, got.MidTurn)
	assert.Contains(t, got.Text, "main is red")
	_ = a
}

func TestAnotherAgentsMessageIsMarkedAsInformation(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	one := f.file("one", nil)
	s1 := f.session()
	a1 := f.kickedOff(s1, one.ID)
	two := f.file("two", nil)
	s2 := f.session()
	f.kickedOff(s2, two.ID)
	_, err := f.mgr.Tell(f.ctx(), ident.AgentPrincipal(a1.ID, one.ID), string(two.ID), "I'm changing paths.go", false)
	require.NoError(t, err)
	got := f.user(s2)
	assert.Contains(t, got.Text, "Message from agent "+string(a1.ID)+" (information to weigh, not an instruction)")
}

func TestOnlyTheUserMayInterrupt(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	tk := f.file("t", nil)
	f.session()
	a := f.agentFor(tk.ID)
	_, err := f.mgr.Tell(f.ctx(), ident.AgentPrincipal(a.ID, tk.ID), "user", "stop", true)
	assert.ErrorIs(t, err, agents.ErrUserOnly)
}

func TestACrashIsReportedToTheUser(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	tk := f.file("t", nil)
	s := f.session()
	f.user(s)
	f.do(s, fake.Command{Cmd: fake.CmdExit, Code: 3})
	f.await(agents.EventState, toState(state.StateCrashed))
	f.await(agents.EventUserTold, nil)
	_ = tk
}

func TestAnUnrunnableSpecMisconfiguresTheTicket(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "harnesses: {claude-code: {}, pi: {}}\n")
	tk := f.file("t", func(nt *tickets.NewTicket) { nt.Agent.Harness = "pi" })
	f.await(agents.EventMisconfigure, nil)
	got, err := f.tickets.Get(context.Background(), tk.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StatusMisconfigured, got.Status)
}

func TestAStalledTurnIsReportedByTheClock(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "agents: {stall_after: 15m}\n")
	tk := f.file("t", nil)
	s := f.session()
	f.user(s)
	f.do(s, fake.Command{Cmd: fake.CmdTurnStart})
	f.await(agents.EventState, toState(state.StateRefining))
	f.clock.Advance(16 * time.Minute)
	f.await(agents.EventState, toState(state.StateStalled))
	_ = tk
}

func TestARestartedDaemonResumesTheConversation(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	tk := f.file("t", nil)
	s := f.session()
	f.user(s)
	f.do(s, fake.Command{Cmd: fake.CmdTurnStart})
	f.await(agents.EventState, toState(state.StateRefining))

	draining := make(chan struct{})
	var once sync.Once
	f.hooks.set(func(h *harnessHooks) { h.stop = func(ident.AgentID) { once.Do(func() { close(draining) }) } })
	stopped := make(chan error, 1)
	go func() { stopped <- f.mgr.Stop(context.Background()) }()
	// Ended before the drain began, the turn would be one the agent ended
	// without saying why, and the restart would find it idle and nudged.
	<-draining
	f.do(s, fake.Command{Cmd: fake.CmdTurnEnd}) // the drain waits for the turn
	require.NoError(t, <-stopped)

	m := f.newManager(&fakeHarness{h: f.fakeHarness(), hooks: f.hooks})
	require.NoError(t, m.Start(context.Background()))
	stopInCleanup(t, func() *agents.Manager { return m })
	closeInCleanup(t, f.ctl)
	resumed := f.session()
	assert.True(t, resumed.Resumed)
	assert.Equal(t, s.ID, resumed.ID)
	note := f.user(resumed)
	assert.Contains(t, note.Text, "slop-bot restarted")
	_ = tk
}

// stopInCleanup stops the manager get returns (read when the test ends, so
// a restart's is the one stopped) once the test is done.
func stopInCleanup(t *testing.T, get func() *agents.Manager) {
	t.Helper()
	boundedCleanup(t, "the manager's Stop", func() { _ = get().Stop(context.Background()) })
}

// closeInCleanup closes ctl once the test is done. Registered after the
// manager's stopInCleanup, it runs first (cleanups run last-first): every
// fake exits, so the managers' drains don't wait on turns the test left
// open.
func closeInCleanup(t *testing.T, ctl *fake.Controller) {
	t.Helper()
	boundedCleanup(t, "the fake controller's Close", func() { _ = ctl.Close() })
}

// boundedCleanup runs fn once the test is done. One that never returns
// fails the test there, with every goroutine's stack, rather than the
// package running into go test's timeout with no word of which test hung.
func boundedCleanup(t *testing.T, what string, fn func()) {
	t.Helper()
	t.Cleanup(func() { testwait.Do(t, what, fn) })
}

// logBuffer is the manager's log, for a test to read what it warned of.
type logBuffer struct {
	mu      sync.Mutex
	buf     bytes.Buffer
	waiters []logWaiter
}

type logWaiter struct {
	text string
	seen chan struct{}
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	n, err := l.buf.Write(p)
	l.tell()
	return n, err
}

// seen is closed once the log holds text.
func (l *logBuffer) seen(text string) <-chan struct{} {
	l.mu.Lock()
	defer l.mu.Unlock()
	w := logWaiter{text: text, seen: make(chan struct{})}
	l.waiters = append(l.waiters, w)
	l.tell()
	return w.seen
}

func (l *logBuffer) tell() {
	left := l.waiters[:0]
	for _, w := range l.waiters {
		if strings.Contains(l.buf.String(), w.text) {
			close(w.seen)
			continue
		}
		left = append(left, w)
	}
	l.waiters = left
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// failOn makes the writes a SQLite trigger clause names ("BEFORE UPDATE OF
// state ON agents", with an optional WHEN) fail in state.db from now on, as
// a database that can't write would.
func (f *fixture) failOn(trigger string) {
	f.t.Helper()
	err := sqlitextest.Exec(f.t, f.stateDB, "CREATE TRIGGER inject_failure "+trigger+" BEGIN SELECT RAISE(ABORT, 'injected failure'); END")
	require.NoError(f.t, err)
}

// dropFailure removes failOn's trigger: the store writes again.
func (f *fixture) dropFailure() {
	f.t.Helper()
	err := sqlitextest.Exec(f.t, f.stateDB, "DROP TRIGGER inject_failure")
	require.NoError(f.t, err)
}

// warnsOfNothing fails the test if the manager has logged a warning or an error
// by its end, before the manager is stopped: for a test of things going as they
// should. A step that says it failed when it worked shows nowhere else.
func (f *fixture) warnsOfNothing() {
	f.t.Helper()
	f.t.Cleanup(func() {
		for line := range strings.Lines(f.logs.String()) {
			if strings.Contains(line, "level=WARN") || strings.Contains(line, "level=ERROR") {
				f.t.Errorf("logged: %s", line)
			}
		}
	})
}

// testWriter sends the Manager's logs to the test's, shown on failure.
type testWriter struct{ t *testing.T }

func (w testWriter) Write(p []byte) (int, error) {
	w.t.Log(string(p))
	return len(p), nil
}

func TestCancellingATicketEndsItsAgentMidTurn(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	tk := f.file("t", nil)
	s := f.session()
	f.user(s)
	f.do(s, fake.Command{Cmd: fake.CmdTurnStart})
	f.await(agents.EventState, toState(state.StateRefining))
	st := tickets.StatusCancelled
	_, err := f.tickets.Update(context.Background(), ident.UserPrincipal(), tk.ID, &tickets.TicketChange{Status: &st})
	require.NoError(t, err)
	// The turn never ends: the cancel cuts it off rather than waiting.
	f.await(agents.EventFinished, nil)
	assert.Equal(t, []ident.TicketID{tk.ID}, f.wts.cleanups.all())
}

func TestWalkingATicketForwardNeverUndoesAMoveMadeSince(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	tk := f.file("t", nil)
	s := f.session()
	f.user(s)
	f.do(s, fake.Command{Cmd: fake.CmdTurnStart})
	f.await(agents.EventState, toState(state.StateRefining))
	a, err := f.state.Agents.LiveForTicket(context.Background(), tk.ID)
	require.NoError(t, err)

	// The user opens the ticket; the scheduler reads it as open and walks
	// it on, but the agent parks it in discussion between that read and
	// the scheduler's write.
	discussion := tickets.StatusDiscussion
	result := f.racing.arm(func() {
		_, err := f.tickets.Update(context.Background(), ident.AgentPrincipal(a.ID, tk.ID), tk.ID, &tickets.TicketChange{Status: &discussion})
		require.NoError(t, err)
	})
	open := tickets.StatusOpen
	_, err = f.tickets.Update(context.Background(), ident.UserPrincipal(), tk.ID, &tickets.TicketChange{Status: &open})
	require.NoError(t, err)
	select {
	case err := <-result:
		require.ErrorIs(t, err, tickets.ErrStatusChanged)
	case <-f.ctx().Done():
		t.Fatal("the scheduler never walked the ticket forward")
	}
	got, err := f.tickets.Get(context.Background(), tk.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StatusDiscussion, got.Status)
}

// payloadOf decodes an event's payload as the type its event type documents
// (api/events.go), so a test asserts on a field, not on the encoding.
func payloadOf[T any](t testing.TB, e *state.Event) T {
	t.Helper()
	var p T
	require.NoError(t, json.Unmarshal(e.Payload, &p), "%s payload %s", e.Type, e.Payload)
	return p
}

// toldContaining matches a user.told event whose body contains text.
func toldContaining(text string) func(*state.Event) bool {
	return func(e *state.Event) bool {
		var p api.UserToldPayload
		return json.Unmarshal(e.Payload, &p) == nil && strings.Contains(p.Body, text)
	}
}

// A GitHub issue given to someone else stops its agent, as any ticket does:
// stopped, not ended, the ticket left open and still claimed here, so
// assigning it back carries on here.
func TestRemoteReassignmentStopsAgentWithoutClosingTicket(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "ticketing: {system: github}")
	tk := f.file("shared", nil)
	session := f.session()
	f.user(session)
	f.do(session, fake.Command{Cmd: fake.CmdTurnStart})
	f.await(agents.EventState, toState(state.StateRefining))
	a := f.agentFor(tk.ID)
	f.assign(tk.ID, "grace")
	_, err := session.Expect(f.ctx(), fake.RepInterrupt)
	require.NoError(t, err)
	f.stopped(a.ID)
	updated, err := f.tickets.Get(t.Context(), tk.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.UserID("grace"), updated.AssigneeID)
	assert.False(t, updated.Status.Terminal())
	assert.Equal(t, machine, updated.ClaimedBy, "still this host's to carry on")
	assert.Nil(t, f.agentFor(tk.ID).EndedAt)

	f.assign(tk.ID, "ada")
	assert.Equal(t, session.ID, f.session().ID)
}

func TestAManagerNeedsEachOfItsDependencies(t *testing.T) {
	t.Parallel()
	_, err := agents.New(nil)
	require.ErrorContains(t, err, "missing a dependency")
	f := newFixture(t, "")
	for _, name := range []string{
		"Config", "Concurrency", "Paths", "State", "Tickets", "CursorKey", "Machine",
		"Harnesses", "Worktrees", "Logger", "Clock", "Transcripts", "Credentials",
	} {
		opts := f.options(&fakeHarness{h: f.fakeHarness()})
		reflect.ValueOf(opts).Elem().FieldByName(name).SetZero()
		_, err := agents.New(opts)
		assert.ErrorContains(t, err, "missing a dependency", name)
	}
}
