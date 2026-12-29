package ticketsvc_test

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/hosts"
	"github.com/lowaa/slop-factory/slop-bot/internal/teamflow"
	"github.com/lowaa/slop-factory/slop-bot/internal/ticketsvc"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/local"
	"github.com/lowaa/slop-factory/ticketing/sqlitex/sqlitextest"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

const user = tickets.UserID("alice")

// A budget of two: one ticket per slot, a normal and an urgent slot.
const baseYAML = `
user: alice
harnesses: {claude-code: {}, codex: {}}
repos: [{name: a, path: /a}, {name: b, path: /b}]
concurrency: {max_active: 1}
autonomy: {tickets_per_agent: 1}
host: {name: den}
`

type fakeLive struct {
	mu   sync.Mutex
	live bool
}

func (f *fakeLive) HasLiveAgent(context.Context, ident.TicketID) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.live
}

type fakeAutonomy struct{ on bool }

func (f *fakeAutonomy) Autonomous(context.Context) bool { return f.on }

type fakeTeller struct {
	mu   sync.Mutex
	told []string
}

func (f *fakeTeller) TellUser(_ context.Context, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.told = append(f.told, body)
}

func (f *fakeTeller) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.told)
}

// hookedTickets runs a test's hook inside the next Create, so a second
// filing can land between another's budget check and its create; or just
// after the next Get, so a second edit can land between another's read and
// its write.
type hookedTickets struct {
	tickets.TicketingSystem
	deleter    *local.System
	mu         sync.Mutex
	inCreate   func()
	afterGet   func()
	gets       atomic.Int32
	lists      atomic.Int32
	getErr     error
	commentErr error
	changeErr  error
	// beforeUpdate runs ahead of every Update.
	beforeUpdate func()
}

func (h *hookedTickets) Update(ctx context.Context, by ident.Principal, id ident.TicketID, ch *tickets.TicketChange) (*tickets.Ticket, error) {
	if h.beforeUpdate != nil {
		h.beforeUpdate()
	}
	return h.TicketingSystem.Update(ctx, by, id, ch)
}

func (h *hookedTickets) Delete(ctx context.Context, by ident.Principal, id ident.TicketID, opts *tickets.DeleteOptions) error {
	return h.deleter.Delete(ctx, by, id, opts)
}

func (h *hookedTickets) List(ctx context.Context, q *tickets.Query) (*tickets.TicketPage, error) {
	h.lists.Add(1)
	return h.TicketingSystem.List(ctx, q)
}

func (h *hookedTickets) Get(ctx context.Context, id ident.TicketID) (*tickets.Ticket, error) {
	if h.getErr != nil {
		return nil, h.getErr
	}
	h.gets.Add(1)
	h.mu.Lock()
	hook := h.afterGet
	h.afterGet = nil
	h.mu.Unlock()
	t, err := h.TicketingSystem.Get(ctx, id)
	if hook != nil {
		hook()
	}
	return t, err
}

func (h *hookedTickets) Create(ctx context.Context, by ident.Principal, nt *tickets.NewTicket) (*tickets.Ticket, error) {
	h.mu.Lock()
	hook := h.inCreate
	h.inCreate = nil
	h.mu.Unlock()
	if hook != nil {
		hook()
	}
	return h.TicketingSystem.Create(ctx, by, nt)
}

func (h *hookedTickets) Comment(ctx context.Context, by ident.Principal, id ident.TicketID, body string) (*tickets.Comment, error) {
	if h.commentErr != nil {
		return nil, h.commentErr
	}
	return h.TicketingSystem.Comment(ctx, by, id, body)
}

func (h *hookedTickets) ChangeWorkflow(ctx context.Context, by ident.Principal, id ident.TicketID, ch *tickets.WorkflowChange) (*tickets.WorkflowResult, error) {
	if h.changeErr != nil {
		return nil, h.changeErr
	}
	return h.TicketingSystem.ChangeWorkflow(ctx, by, id, ch)
}

// A ticket says why this host won't start it only while it waits for one:
// not once it has ended, or a machine works it.
func TestUnmetNeedsAreSaidOfWaitingTicketsOnly(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	ctx := context.Background()
	gpu := r.userTicket(t, &tickets.NewTicket{Title: "render", Assignee: user, Needs: []string{"gpu", "host:den"}})
	assert.Equal(t, "needs gpu; this host provides host:den", r.svc.UnmetNeeds(gpu))
	assert.Empty(t, r.svc.UnmetNeeds(r.userTicket(t, &tickets.NewTicket{Title: "here", Assignee: user, Needs: []string{"host:den"}})))
	r.userTicket(t, &tickets.NewTicket{Title: "someone else's", Assignee: "bob", Needs: []string{"gpu"}})
	waiting, err := r.svc.Unstartable(ctx)
	require.NoError(t, err)
	require.Len(t, waiting, 1)
	assert.Equal(t, gpu.ID, waiting[0].Ticket.ID)
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	_, err = r.svc.Unstartable(cancelled)
	require.ErrorIs(t, err, context.Canceled, "a failed read isn't none waiting")

	claimed, err := r.store.Claim(ctx, ident.UserPrincipal(), gpu.ID, &tickets.Machine{ID: "other", Provides: []string{"gpu", "host:den"}})
	require.NoError(t, err)
	assert.Empty(t, r.svc.UnmetNeeds(claimed), "another machine works it")
	ended := *gpu
	ended.Status = tickets.StatusCancelled
	assert.Empty(t, r.svc.UnmetNeeds(&ended))
}

type rig struct {
	cfg      *config.Config
	store    *hookedTickets
	svc      *ticketsvc.Service
	live     *fakeLive
	autonomy *fakeAutonomy
	teller   *fakeTeller
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := newRigWith(t, baseYAML)
	require.Equal(t, 2, r.cfg.AutonomyBudget())
	return r
}

// newRigWith is a rig on yml's config.
func newRigWith(t *testing.T, yml string) *rig {
	t.Helper()
	cfg, err := config.Parse([]byte(yml), "/c", "/h")
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "tickets.db")
	sqlitextest.Seed(t, path, local.Migrations())
	store, err := local.Open(context.Background(), &local.Options{
		Path:   path,
		Config: tickets.Config{},
		Logger: slog.New(slog.DiscardHandler),
		Clock:  clock.NewFake(time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)),
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	r := &rig{cfg: cfg, store: &hookedTickets{TicketingSystem: store, deleter: store}, live: &fakeLive{}, autonomy: &fakeAutonomy{}, teller: &fakeTeller{}}
	r.svc = ticketsvc.New(&ticketsvc.Options{
		Tickets: r.store, Config: cfg, User: user, Live: r.live, Autonomy: r.autonomy, Teller: r.teller,
	})
	return r
}

// userTicket files a ticket as the user.
func (r *rig) userTicket(t *testing.T, nt *tickets.NewTicket) *tickets.Ticket {
	t.Helper()
	got, err := r.svc.Create(context.Background(), ident.UserPrincipal(), nt, &ticketsvc.Filing{})
	require.NoError(t, err)
	return got
}

// agentOf is an agent working parent.
func agentOf(parent *tickets.Ticket) ident.Principal {
	return ident.AgentPrincipal("agent-1", parent.ID)
}

func (r *rig) agentFiles(t *testing.T, parent *tickets.Ticket) (*tickets.Ticket, error) {
	t.Helper()
	return r.svc.Create(context.Background(), agentOf(parent), &tickets.NewTicket{Title: "child"}, &ticketsvc.Filing{})
}

func (r *rig) cancel(t *testing.T, id ident.TicketID) {
	t.Helper()
	st := tickets.StatusCancelled
	_, err := r.svc.Update(context.Background(), ident.UserPrincipal(), id, &tickets.TicketChange{Status: &st}, nil)
	require.NoError(t, err)
}

func TestAnAgentsFilingPastTheAutonomyBudgetIsRefused(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	parent := r.userTicket(t, &tickets.NewTicket{Title: "parent"})
	for range 2 {
		_, err := r.agentFiles(t, parent)
		require.NoError(t, err)
	}
	_, err := r.agentFiles(t, parent)
	require.ErrorIs(t, err, ticketsvc.ErrBudget)

	n, err := r.svc.Outstanding(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 2, n, "the refused ticket was not filed")
}

// Two agents filing at once with one place left: both count before either
// has created, so the count alone would let both through. The first is
// held inside its create while the second files.
func TestTwoFilingsRacingForTheLastBudgetPlaceGetOne(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	parent := r.userTicket(t, &tickets.NewTicket{Title: "parent"})
	_, err := r.agentFiles(t, parent)
	require.NoError(t, err)

	entered, release := make(chan struct{}), make(chan struct{})
	r.store.mu.Lock()
	r.store.inCreate = func() { close(entered); <-release }
	r.store.mu.Unlock()
	first := make(chan error, 1)
	go func() {
		_, err := r.svc.Create(context.Background(), agentOf(parent), &tickets.NewTicket{Title: "two"}, &ticketsvc.Filing{})
		first <- err
	}()
	<-entered
	_, err = r.agentFiles(t, parent)
	assert.ErrorIs(t, err, ticketsvc.ErrBudget, "the place the first is filing into is taken")
	close(release)
	require.NoError(t, <-first)
	n, err := r.svc.Outstanding(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 2, n)
}

// A budget that can't be counted refuses the filing with that failure,
// not as over budget, and holds no place for it.
func TestAFilingWhoseBudgetCantBeCountedFails(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	parent := r.userTicket(t, &tickets.NewTicket{Title: "parent"})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := r.svc.Create(ctx, agentOf(parent), &tickets.NewTicket{Title: "child"}, &ticketsvc.Filing{})
	require.Error(t, err)
	assert.NotErrorIs(t, err, ticketsvc.ErrBudget)
	for range 2 {
		_, err := r.agentFiles(t, parent)
		require.NoError(t, err, "no place was held")
	}
}

// A filing the store refuses gives its place back.
func TestAFailedFilingGivesItsBudgetPlaceBack(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	parent := r.userTicket(t, &tickets.NewTicket{Title: "parent"})
	_, err := r.svc.Create(context.Background(), agentOf(parent), &tickets.NewTicket{Title: ""}, &ticketsvc.Filing{})
	require.Error(t, err, "a ticket needs a title")
	for range 2 {
		_, err := r.agentFiles(t, parent)
		require.NoError(t, err)
	}
}

func TestAUsersFilingIsNotCountedAgainstTheBudget(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	for range 5 {
		r.userTicket(t, &tickets.NewTicket{Title: "mine"})
	}
	parent := r.userTicket(t, &tickets.NewTicket{Title: "parent"})
	_, err := r.agentFiles(t, parent)
	require.NoError(t, err)
}

func TestTheUserIsToldOncePerFillingUpOfTheBudget(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	parent := r.userTicket(t, &tickets.NewTicket{Title: "parent"})
	var filed []*tickets.Ticket
	for range 2 {
		c, err := r.agentFiles(t, parent)
		require.NoError(t, err)
		filed = append(filed, c)
	}
	assert.Zero(t, r.teller.count(), "nothing refused yet")

	_, err := r.agentFiles(t, parent)
	require.ErrorIs(t, err, ticketsvc.ErrBudget)
	assert.Equal(t, 1, r.teller.count())
	_, err = r.agentFiles(t, parent)
	require.ErrorIs(t, err, ticketsvc.ErrBudget)
	assert.Equal(t, 1, r.teller.count(), "a second refusal of the same filling-up is not told again")

	// Room again: the next filing is accepted, which re-arms the telling.
	r.cancel(t, filed[0].ID)
	_, err = r.agentFiles(t, parent)
	require.NoError(t, err)
	assert.Equal(t, 1, r.teller.count())

	_, err = r.agentFiles(t, parent)
	require.ErrorIs(t, err, ticketsvc.ErrBudget)
	require.Equal(t, 2, r.teller.count(), "it filled up again, so the user is told again")
	assert.Contains(t, r.teller.told[1], "budget")
}

func TestAnAgentsFilingIsAssignedToTheUserOnlyWhileAutonomyIsOn(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		autonomous bool
		want       tickets.UserID
	}{
		"autonomy on":  {true, user},
		"autonomy off": {false, ""},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			r.autonomy.on = tc.autonomous
			parent := r.userTicket(t, &tickets.NewTicket{Title: "parent"})
			// The agent asks for an assignee; the bot decides regardless.
			got, err := r.svc.Create(context.Background(), agentOf(parent), &tickets.NewTicket{Title: "c", Assignee: "someone"}, &ticketsvc.Filing{Assign: true})
			require.NoError(t, err)
			assert.Equal(t, tc.want, got.AssigneeID)
		})
	}
}

func TestAUsersFilingIsAssignedToThemOnlyWhenAsked(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.autonomy.on = true
	ctx := context.Background()

	plain, err := r.svc.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "plain"}, &ticketsvc.Filing{})
	require.NoError(t, err)
	assert.Empty(t, plain.AssigneeID, "autonomy doesn't assign a user's filing")

	assigned, err := r.svc.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "mine"}, &ticketsvc.Filing{Assign: true})
	require.NoError(t, err)
	assert.Equal(t, user, assigned.AssigneeID)
}

func TestASpecChangeIsRefusedWhileTheTicketsAgentLives(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	tk := r.userTicket(t, &tickets.NewTicket{Title: "t", Agent: tickets.AgentSpec{Harness: "claude-code", Model: "m1"}})
	r.live.live = true
	model := "m2"

	_, err := r.svc.Update(context.Background(), ident.UserPrincipal(), tk.ID, &tickets.TicketChange{}, &ticketsvc.SpecChange{Model: &model})
	require.ErrorIs(t, err, ticketsvc.ErrAgentLive)

	got, err := r.svc.Ticket(context.Background(), tk.ID)
	require.NoError(t, err)
	assert.Equal(t, "m1", got.Agent.Model)

	title := "renamed"
	_, err = r.svc.Update(context.Background(), ident.UserPrincipal(), tk.ID, &tickets.TicketChange{Title: &title}, nil)
	require.NoError(t, err, "only the spec is locked")
}

func TestASpecChangeWithNoLiveAgentChangesOnlyTheGivenFields(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	ctx := context.Background()
	tk := r.userTicket(t, &tickets.NewTicket{Title: "t", Agent: tickets.AgentSpec{Harness: "claude-code", Model: "m1", Effort: "high"}})

	model := "m2"
	got, err := r.svc.Update(ctx, ident.UserPrincipal(), tk.ID, &tickets.TicketChange{}, &ticketsvc.SpecChange{Model: &model})
	require.NoError(t, err)
	assert.Equal(t, tickets.AgentSpec{Harness: "claude-code", Model: "m2", Effort: "high"}, got.Agent)

	blank := ""
	got, err = r.svc.Update(ctx, ident.UserPrincipal(), tk.ID, &tickets.TicketChange{}, &ticketsvc.SpecChange{Effort: &blank})
	require.NoError(t, err)
	assert.Equal(t, tickets.AgentSpec{Harness: "claude-code", Model: "m2"}, got.Agent, "blank clears one field")
}

// Two partial spec edits at once: each merges its field onto the spec it
// read, so without a condition the second write undoes the first's field.
// The first edit's read is overtaken by the second edit, whole.
func TestPartialSpecEditsDontUndoEachOther(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	ctx := context.Background()
	tk := r.userTicket(t, &tickets.NewTicket{Title: "t", Agent: tickets.AgentSpec{Harness: "claude-code"}})
	model, effort := "opus", "high"
	r.store.mu.Lock()
	r.store.afterGet = func() {
		_, err := r.svc.Update(ctx, ident.UserPrincipal(), tk.ID, &tickets.TicketChange{}, &ticketsvc.SpecChange{Model: &model})
		require.NoError(t, err)
	}
	r.store.mu.Unlock()
	got, err := r.svc.Update(ctx, ident.UserPrincipal(), tk.ID, &tickets.TicketChange{}, &ticketsvc.SpecChange{Effort: &effort})
	require.NoError(t, err)
	assert.Equal(t, tickets.AgentSpec{Harness: "claude-code", Model: model, Effort: effort}, got.Agent, "the other edit's model stands")
}

func TestASpecChangeThisMachineCantRunIsRefused(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	tk := r.userTicket(t, &tickets.NewTicket{Title: "t"})
	harness := "nope"
	_, err := r.svc.Update(context.Background(), ident.UserPrincipal(), tk.ID, &tickets.TicketChange{}, &ticketsvc.SpecChange{Harness: &harness})
	require.Error(t, err)
}

func TestReposNotInTheConfigOrNamedTwiceAreRefused(t *testing.T) {
	t.Parallel()
	cases := map[string][]string{
		"unknown":     {"a", "zzz"},
		"named twice": {"a", "a"},
	}
	for name, repos := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			ctx := context.Background()

			_, err := r.svc.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "t", Repos: repos}, &ticketsvc.Filing{})
			require.ErrorIs(t, err, tickets.ErrInvalid)

			tk := r.userTicket(t, &tickets.NewTicket{Title: "t", Repos: []string{"a"}})
			_, err = r.svc.Update(ctx, ident.UserPrincipal(), tk.ID, &tickets.TicketChange{Repos: &repos}, nil)
			require.ErrorIs(t, err, tickets.ErrInvalid)

			got, err := r.svc.Ticket(ctx, tk.ID)
			require.NoError(t, err)
			assert.Equal(t, []string{"a"}, got.Repos, "the refused edit changed nothing")
		})
	}
}

func TestConfiguredReposAreAccepted(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	got := r.userTicket(t, &tickets.NewTicket{Title: "t", Repos: []string{"a", "b"}})
	assert.Equal(t, []string{"a", "b"}, got.Repos)
}

func TestMeIsTheConfiguredUser(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	assert.Equal(t, user, r.svc.User(ticketsvc.Me))
	assert.Equal(t, tickets.UserID("bob"), r.svc.User("bob"))

	tk := r.userTicket(t, &tickets.NewTicket{Title: "t"})
	got, err := r.svc.Assign(context.Background(), ident.UserPrincipal(), tk.ID, ticketsvc.Me)
	require.NoError(t, err)
	assert.Equal(t, user, got.AssigneeID)
}

func TestDiscussionsAreOnlyTheTicketsInDiscussionWithTheirComments(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	ctx := context.Background()
	talk := r.userTicket(t, &tickets.NewTicket{Title: "talk"})
	r.userTicket(t, &tickets.NewTicket{Title: "other"})
	st := tickets.StatusDiscussion
	_, err := r.svc.Update(ctx, ident.UserPrincipal(), talk.ID, &tickets.TicketChange{Status: &st}, nil)
	require.NoError(t, err)
	_, err = r.svc.Comment(ctx, ident.UserPrincipal(), talk.ID, "what do we do?")
	require.NoError(t, err)

	got, err := r.svc.Discussions(ctx)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, talk.ID, got[0].ID)
	require.Len(t, got[0].Comments, 1)
	assert.Equal(t, "what do we do?", got[0].Comments[0].Body)
}

// Reading each discussion again for its comments costs a query per ticket.
func TestDiscussionsReadTheirCommentsInOneList(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	ctx := context.Background()
	st := tickets.StatusDiscussion
	for _, title := range []string{"one", "two", "three"} {
		tk := r.userTicket(t, &tickets.NewTicket{Title: title})
		_, err := r.svc.Update(ctx, ident.UserPrincipal(), tk.ID, &tickets.TicketChange{Status: &st}, nil)
		require.NoError(t, err)
	}
	gets, lists := r.store.gets.Load(), r.store.lists.Load()

	got, err := r.svc.Discussions(ctx)
	require.NoError(t, err)

	assert.Len(t, got, 3)
	assert.Equal(t, gets, r.store.gets.Load(), "no ticket is read on its own")
	assert.Equal(t, lists+1, r.store.lists.Load())
}

const sharedYAML = baseYAML + "ticketing: {system: slop-tickets, url: 'http://127.0.0.1:1', token_file: /token}\n"

// newSharedRig is newRig for a host, m-den, whose tickets others work too.
func newSharedRig(t *testing.T) *rig {
	t.Helper()
	r := newRig(t)
	cfg, err := config.Parse([]byte(sharedYAML), "/c", "/h")
	require.NoError(t, err)
	r.svc = ticketsvc.New(&ticketsvc.Options{
		Tickets: r.store, Config: cfg, User: user, Machine: "m-den", Live: r.live, Autonomy: r.autonomy, Teller: r.teller,
	})
	return r
}

func (r *rig) claim(t *testing.T, id ident.TicketID, by *tickets.Machine) *tickets.Ticket {
	t.Helper()
	tk, err := r.store.Claim(t.Context(), ident.UserPrincipal(), id, by)
	require.NoError(t, err)
	return tk
}

func TestATicketSaysWhichOtherHostWorksIt(t *testing.T) {
	t.Parallel()
	r := newSharedRig(t)
	theirs := r.userTicket(t, &tickets.NewTicket{Title: "theirs"})
	assert.Empty(t, r.svc.WorkedOn(theirs), "nobody does")
	theirs = r.claim(t, theirs.ID, &tickets.Machine{ID: "m-attic", Provides: []string{"host:attic"}})
	assert.Equal(t, "attic", r.svc.WorkedOn(theirs))
	mine := r.userTicket(t, &tickets.NewTicket{Title: "mine"})
	assert.Empty(t, r.svc.WorkedOn(r.claim(t, mine.ID, &tickets.Machine{ID: "m-den"})))
	ended := *theirs
	ended.Status = tickets.StatusCancelled
	assert.Empty(t, r.svc.WorkedOn(&ended))
	assert.Empty(t, newRig(t).svc.WorkedOn(theirs), "with tickets of its own, a host is alone")
}

// What another host is to run is judged by that host's config, not this
// one's; what may run here is still checked here.
func TestATicketForAnotherHostMayNameWhatThisOneLacks(t *testing.T) {
	t.Parallel()
	r := newSharedRig(t)
	nt := func(needs ...string) *tickets.NewTicket {
		return &tickets.NewTicket{Title: "t", Repos: []string{"elsewhere"}, Agent: tickets.AgentSpec{Harness: "pi"}, Needs: needs}
	}
	_, err := r.svc.Create(t.Context(), ident.UserPrincipal(), nt(), &ticketsvc.Filing{})
	require.Error(t, err)
	_, err = r.svc.Create(t.Context(), ident.UserPrincipal(), nt("host:den"), &ticketsvc.Filing{})
	require.Error(t, err)
	filed, err := r.svc.Create(t.Context(), ident.UserPrincipal(), nt("host:attic"), &ticketsvc.Filing{})
	require.NoError(t, err)
	require.NoError(t, r.svc.SpecError(filed))
	assert.Contains(t, r.svc.UnmetNeeds(filed), "this host doesn't have elsewhere")
	assert.Contains(t, r.svc.UnmetNeeds(filed), "this host doesn't run pi")
	_, err = newRig(t).svc.Create(t.Context(), ident.UserPrincipal(), nt("host:attic"), &ticketsvc.Filing{})
	require.Error(t, err, "no other host shares these")
}

func TestASpecChangeOfATicketWorkedElsewhereIsRefused(t *testing.T) {
	t.Parallel()
	r := newSharedRig(t)
	tk := r.userTicket(t, &tickets.NewTicket{Title: "theirs"})
	r.claim(t, tk.ID, &tickets.Machine{ID: "m-attic", Provides: []string{"host:attic"}})
	model := "other"
	_, err := r.svc.Update(t.Context(), ident.UserPrincipal(), tk.ID, &tickets.TicketChange{}, &ticketsvc.SpecChange{Model: &model})
	require.ErrorIs(t, err, hosts.ErrElsewhere)
	assert.ErrorContains(t, err, "is on attic")
}

// The repos of a ticket another host works, or will, are that host's to
// know.
func TestReposThisHostLacksMayBeSetOnlyOnAnothersTicket(t *testing.T) {
	t.Parallel()
	r := newSharedRig(t)
	repos := []string{"elsewhere"}
	set := func(id ident.TicketID, needs *[]string) error {
		_, err := r.svc.Update(t.Context(), ident.UserPrincipal(), id, &tickets.TicketChange{Repos: &repos, Needs: needs}, nil)
		return err
	}
	anyones := r.userTicket(t, &tickets.NewTicket{Title: "anyone's"})
	require.Error(t, set(anyones.ID, nil))
	require.Error(t, set(anyones.ID, &[]string{"host:den"}))
	require.NoError(t, set(anyones.ID, &[]string{"host:attic"}), "as it will be")
	theirs := r.userTicket(t, &tickets.NewTicket{Title: "theirs"})
	r.claim(t, theirs.ID, &tickets.Machine{ID: "m-attic", Provides: []string{"host:attic"}})
	require.NoError(t, set(theirs.ID, nil))
	require.ErrorIs(t, set("999", nil), tickets.ErrNotFound)

	alone := newRig(t)
	own := alone.userTicket(t, &tickets.NewTicket{Title: "own"})
	_, err := alone.svc.Update(t.Context(), ident.UserPrincipal(), own.ID, &tickets.TicketChange{Repos: &repos}, nil)
	require.Error(t, err)
}

func TestAWorkflowTicketStatusGoesThroughTheChartAndValidatesFieldsFirst(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.svc = ticketsvc.New(&ticketsvc.Options{
		Tickets: r.store, Config: r.cfg, User: user, Live: r.live, Autonomy: r.autonomy, Teller: r.teller,
		Workflow: teamflow.New(teamflow.Options{Tickets: r.store}),
	})
	ctx := context.Background()
	tk := r.userTicket(t, &tickets.NewTicket{Title: "workflow task"})
	_, err := r.store.ImportWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{
		Ticket: tk.ID, Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask},
	})
	require.NoError(t, err)
	// done plus a title is checked and applied, moving the stage too.
	title, done := "new title", tickets.StatusDone
	got, err := r.svc.Update(ctx, ident.UserPrincipal(), tk.ID, &tickets.TicketChange{Title: &title, Status: &done}, nil)
	require.NoError(t, err)
	assert.Equal(t, "new title", got.Title)
	wf, err := r.store.GetWorkflow(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StageDone, wf.Stage)
	// An invalid title fails before the workflow event is applied.
	blank, cancelled := " ", tickets.StatusCancelled
	_, err = r.svc.Update(ctx, ident.UserPrincipal(), tk.ID, &tickets.TicketChange{Title: &blank, Status: &cancelled}, nil)
	require.Error(t, err)
	wf, err = r.store.GetWorkflow(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StageDone, wf.Stage)
	// Comment plus status uses the chart path too.
	comment, reopen := "please look", tickets.StatusOpen
	got, err = r.svc.Update(ctx, ident.UserPrincipal(), tk.ID, &tickets.TicketChange{Status: &reopen, Comment: &comment}, nil)
	require.NoError(t, err)
	assert.Equal(t, tickets.StatusOpen, got.Status)
	// A bad repo on a workflow status edit fails validation first.
	bad := r.userTicket(t, &tickets.NewTicket{Title: "bad"})
	_, err = r.store.ImportWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{
		Ticket: bad.ID, Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask},
	})
	require.NoError(t, err)
	doneBad, missing := tickets.StatusDone, []string{"missing"}
	_, err = r.svc.Update(ctx, ident.UserPrincipal(), bad.ID, &tickets.TicketChange{Status: &doneBad, Repos: &missing}, nil)
	require.Error(t, err)
	// A blank title with a workflow status fails before the workflow moves.
	bad2 := r.userTicket(t, &tickets.NewTicket{Title: "bad2"})
	_, err = r.store.ImportWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{
		Ticket: bad2.ID, Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask},
	})
	require.NoError(t, err)
	blank2, badCancel := " ", tickets.StatusCancelled
	_, err = r.svc.Update(ctx, ident.UserPrincipal(), bad2.ID, &tickets.TicketChange{Title: &blank2, Status: &badCancel}, nil)
	require.Error(t, err)
	// A blank comment with a workflow status fails when it is posted, and
	// nothing was written first.
	bad3 := r.userTicket(t, &tickets.NewTicket{Title: "bad3"})
	_, err = r.store.ImportWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{
		Ticket: bad3.ID, Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask},
	})
	require.NoError(t, err)
	beforeBad3, err := r.store.Get(ctx, bad3.ID)
	require.NoError(t, err)
	blankComment, badDone, editedTitle := "   ", tickets.StatusDone, "renamed"
	_, err = r.svc.Update(ctx, ident.UserPrincipal(), bad3.ID, &tickets.TicketChange{
		Title: &editedTitle, Status: &badDone, Comment: &blankComment,
	}, nil)
	require.Error(t, err)
	afterBad3, err := r.store.Get(ctx, bad3.ID)
	require.NoError(t, err)
	assert.Equal(t, beforeBad3.Version, afterBad3.Version)
	assert.Equal(t, "bad3", afterBad3.Title)
	wf, err = r.store.GetWorkflow(ctx, bad3.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StageDevReady, wf.Stage)

	// A stale conditional guard refuses a workflow status change before any
	// of the edit is written.
	guarded := r.userTicket(t, &tickets.NewTicket{Title: "guarded"})
	_, err = r.store.ImportWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{
		Ticket: guarded.ID, Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask},
	})
	require.NoError(t, err)
	beforeGuarded, err := r.store.Get(ctx, guarded.ID)
	require.NoError(t, err)
	wrongStatus := tickets.StatusInProgress
	doneGuarded, note := tickets.StatusDone, "note"
	_, err = r.svc.Update(ctx, ident.UserPrincipal(), guarded.ID, &tickets.TicketChange{
		Title: &editedTitle, Status: &doneGuarded, Comment: &note, IfStatus: &wrongStatus,
	}, nil)
	require.ErrorIs(t, err, tickets.ErrStatusChanged)
	afterGuarded, err := r.store.Get(ctx, guarded.ID)
	require.NoError(t, err)
	assert.Equal(t, beforeGuarded.Version, afterGuarded.Version)
	assert.Equal(t, "guarded", afterGuarded.Title)
	assert.Equal(t, beforeGuarded.Status, afterGuarded.Status)
	assert.Equal(t, beforeGuarded.Comments, afterGuarded.Comments)
	// Guards on a status-only change still refuse it.
	_, err = r.svc.Update(ctx, ident.UserPrincipal(), guarded.ID, &tickets.TicketChange{
		Status: &doneGuarded, IfStatus: &wrongStatus,
	}, nil)
	require.ErrorIs(t, err, tickets.ErrStatusChanged)
	wrongVersion := beforeGuarded.Version + "-stale"
	_, err = r.svc.Update(ctx, ident.UserPrincipal(), guarded.ID, &tickets.TicketChange{
		Status: &doneGuarded, IfVersion: &wrongVersion,
	}, nil)
	require.ErrorIs(t, err, tickets.ErrVersionChanged)
	afterGuarded, err = r.store.Get(ctx, guarded.ID)
	require.NoError(t, err)
	assert.Equal(t, beforeGuarded.Version, afterGuarded.Version)
	assert.Equal(t, beforeGuarded.Status, afterGuarded.Status)
	wf, err = r.store.GetWorkflow(ctx, guarded.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StageDevReady, wf.Stage)
	// Matching conditions apply the whole edit.
	rightVersion := beforeGuarded.Version
	_, err = r.svc.Update(ctx, ident.UserPrincipal(), guarded.ID, &tickets.TicketChange{
		Title: &editedTitle, Status: &doneGuarded, Comment: &note, IfVersion: &rightVersion,
	}, nil)
	require.NoError(t, err)
	final, err := r.store.Get(ctx, guarded.ID)
	require.NoError(t, err)
	assert.Equal(t, "renamed", final.Title)
	assert.Equal(t, tickets.StatusDone, final.Status)
	require.Len(t, final.Comments, 1)
	assert.Equal(t, "note", final.Comments[0].Body)
	// A ticket with no workflow row takes the plain path.
	plain := r.userTicket(t, &tickets.NewTicket{Title: "plain"})
	plainCancel := tickets.StatusCancelled
	_, err = r.svc.Update(ctx, ident.UserPrincipal(), plain.ID, &tickets.TicketChange{Status: &plainCancel}, nil)
	require.NoError(t, err)
}

func TestWorkflowStatusChangeReportsGuardAndStoreErrors(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	ctx := context.Background()
	tk := r.userTicket(t, &tickets.NewTicket{Title: "task"})
	r.svc = ticketsvc.New(&ticketsvc.Options{
		Tickets: r.store, Config: r.cfg, User: user, Live: r.live, Autonomy: r.autonomy, Teller: r.teller,
		Workflow: teamflow.New(teamflow.Options{Tickets: r.store}),
	})
	_, err := r.store.ImportWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{
		Ticket: tk.ID, Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask},
	})
	require.NoError(t, err)
	cur, err := r.store.Get(ctx, tk.ID)
	require.NoError(t, err)
	boom := errors.New("boom")
	done := tickets.StatusDone
	version := cur.Version
	r.store.getErr = boom
	_, err = r.svc.Update(ctx, ident.UserPrincipal(), tk.ID, &tickets.TicketChange{Status: &done, IfVersion: &version}, nil)
	require.ErrorIs(t, err, boom)
	r.store.getErr = nil

	wrongAgent := tickets.AgentSpec{Harness: "other"}
	_, err = r.svc.Update(ctx, ident.UserPrincipal(), tk.ID, &tickets.TicketChange{Status: &done, IfAgent: &wrongAgent}, nil)
	require.ErrorIs(t, err, tickets.ErrSpecChanged)
	wrongShare := tickets.Share{Project: "owner/app", Issue: 1}
	_, err = r.svc.Update(ctx, ident.UserPrincipal(), tk.ID, &tickets.TicketChange{Status: &done, IfShare: &wrongShare}, nil)
	require.ErrorIs(t, err, tickets.ErrShareChanged)

	note := "note"
	r.store.commentErr = boom
	_, err = r.svc.Update(ctx, ident.UserPrincipal(), tk.ID, &tickets.TicketChange{Status: &done, Comment: &note}, nil)
	require.ErrorIs(t, err, boom)
	r.store.commentErr = nil
	after, err := r.store.Get(ctx, tk.ID)
	require.NoError(t, err)
	assert.Empty(t, after.Comments, "a failed comment leaves none behind")

	tk2 := r.userTicket(t, &tickets.NewTicket{Title: "task2"})
	_, err = r.store.ImportWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{
		Ticket: tk2.ID, Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask},
	})
	require.NoError(t, err)
	r.store.changeErr = boom
	_, err = r.svc.Update(ctx, ident.UserPrincipal(), tk2.ID, &tickets.TicketChange{Status: &done, Comment: &note}, nil)
	require.ErrorIs(t, err, boom)
	r.store.changeErr = nil
	after2, err := r.store.Get(ctx, tk2.ID)
	require.NoError(t, err)
	assert.Empty(t, after2.Comments, "a refused status change writes no comment")
}

// taskWaitedOn is a rig with the workflow on, and a task in it another
// ticket waits on.
func taskWaitedOn(t *testing.T) (r *rig, task, waiting *tickets.Ticket) {
	t.Helper()
	r = newRig(t)
	r.svc = ticketsvc.New(&ticketsvc.Options{
		Tickets: r.store, Config: r.cfg, User: user, Live: r.live, Autonomy: r.autonomy, Teller: r.teller,
		Workflow: teamflow.New(teamflow.Options{Tickets: r.store}),
	})
	task, waiting = r.userTicket(t, &tickets.NewTicket{Title: "task"}), r.userTicket(t, &tickets.NewTicket{Title: "waiting"})
	_, err := r.store.ImportWorkflow(t.Context(), ident.UserPrincipal(), &tickets.Workflow{
		Ticket: task.ID, Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask},
	})
	require.NoError(t, err)
	return r, task, waiting
}

func TestAWorkflowCancellationGoesWithOtherEdits(t *testing.T) {
	t.Parallel()
	r, task, waiting := taskWaitedOn(t)
	by := ident.UserPrincipal()
	_, err := r.store.AddBlocker(t.Context(), by, waiting.ID, task.ID)
	require.NoError(t, err)
	got, err := r.svc.Update(t.Context(), by, task.ID, &tickets.TicketChange{
		Title: new("superseded"), Status: new(tickets.StatusCancelled),
		Dependents: &tickets.DependentsDecision{Choice: tickets.DependentsUnblock},
	}, nil)
	require.NoError(t, err)
	assert.Equal(t, "superseded", got.Title)
	assert.Equal(t, tickets.StatusCancelled, got.Status)
	freed, err := r.store.Get(t.Context(), waiting.ID)
	require.NoError(t, err)
	assert.Empty(t, freed.BlockedBy)
}

// A ticket that starts to wait between the check of the edit and the
// cancellation still refuses it, and the answer says what was written.
func TestACancellationRefusedLateSaysTheRestWasSaved(t *testing.T) {
	t.Parallel()
	r, task, waiting := taskWaitedOn(t)
	by := ident.UserPrincipal()
	r.store.beforeUpdate = func() {
		_, err := r.store.AddBlocker(context.Background(), by, waiting.ID, task.ID)
		assert.NoError(t, err)
	}
	_, err := r.svc.Update(t.Context(), by, task.ID, &tickets.TicketChange{Title: new("superseded"), Status: new(tickets.StatusCancelled)}, nil)
	require.ErrorIs(t, err, ticketsvc.ErrRestSaved)
	refused := (*tickets.DependentsError)(nil)
	require.ErrorAs(t, err, &refused)
	got, err := r.store.Get(t.Context(), task.ID)
	require.NoError(t, err)
	assert.Equal(t, "superseded", got.Title)
	assert.False(t, got.Status.Terminal())
}

// A ticket this host works that has come to need what it lacks: said of no
// other ticket, and only where another host could take it.
func TestATicketOutgrowsTheHostThatWorksIt(t *testing.T) {
	t.Parallel()
	r := newSharedRig(t)
	tk := r.userTicket(t, &tickets.NewTicket{Title: "render"})
	tk = r.claim(t, tk.ID, &tickets.Machine{ID: "m-den", Provides: []string{"host:den"}})
	assert.Empty(t, r.svc.OutgrewHost(tk))
	tk.Needs = []string{"gpu"}
	assert.Contains(t, r.svc.OutgrewHost(tk), "needs gpu; this host provides")
	assert.Empty(t, r.svc.UnmetNeeds(tk), "it isn't waiting to start")
	assert.Empty(t, newRig(t).svc.OutgrewHost(tk), "no other host shares these")

	ended, free := *tk, *tk
	ended.Status = tickets.StatusDone
	assert.Empty(t, r.svc.OutgrewHost(&ended))
	free.ClaimedBy = ""
	assert.Empty(t, r.svc.OutgrewHost(&free))
	tk.ClaimedBy = "m-attic"
	assert.Empty(t, r.svc.OutgrewHost(tk))
}

func TestATicketTheHostLetGoSaysSo(t *testing.T) {
	t.Parallel()
	r := newRigWith(t, sharedYAML)
	gone := r.userTicket(t, &tickets.NewTicket{Title: "gone"})
	here := r.userTicket(t, &tickets.NewTicket{Title: "here"})
	svc := ticketsvc.New(&ticketsvc.Options{Tickets: r.store, Config: r.cfg, User: user, Machine: "m-den",
		LetGo: func(id ident.TicketID) bool { return id == gone.ID }})
	assert.Contains(t, svc.UnmetNeeds(gone), "this host let it go for another to work; needing host:")
	assert.Empty(t, svc.UnmetNeeds(here))
}
