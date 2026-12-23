package conformance

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/api"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

var permissionTests = []test{
	{"Permissions/AutoMergeIsTheUsers", testAutoMergeIsTheUsers},
	{"Permissions/UrgentWhenAgentsMaySetIt", testUrgentAllowed},
	{"Permissions/UrgentWhenAgentsMayNot", testUrgentNotAllowed},
	{"Permissions/AgentsEditOnlyTheirOwnWork", testAgentEditScope},
	{"Permissions/AgentsStartTheirTicketsPreparing", testAgentStartsPreparing},
	{"Permissions/AgentOfAMissingTicket", testAgentOfAMissingTicket},
	{"Permissions/AgentsMoveOnlyTheirOwnTicketsStatus", testAgentStatusAuthority},
	{"Permissions/AFilingWithAutoMergeIsTheFilersNoMore", testAutoMergeLocksTheFilingsScope},
	{"Permissions/OnlyTheUserEndsADiscussion", testOnlyTheUserEndsADiscussion},
	{"Permissions/AgentsNameCapabilitiesNotHosts", testNeedsAuthority},
	{"Permissions/BackgroundIsSetByAnyoneClearedByTheUser", testBackground},
	{"Permissions/OnlyTheUserPutsAFilingOff", testPutOff},
}

// "Not now" is the user's answer to a filing no one has taken. It lasts
// until someone takes the ticket or it finishes, and doesn't come back.
func testPutOff(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	a := f.agent("builder-1")
	later := &tickets.TicketChange{PutOff: &tickets.PutOffChange{PutOff: true, Reason: " after the release "}}
	putOff := func(id ident.TicketID) *tickets.Ticket {
		t.Helper()
		_, err := f.sys.Update(f.ctx, user, id, later)
		require.NoError(t, err)
		return f.get(id)
	}
	filed := f.filedBy(a, "follow-up")
	assert.False(t, filed.PutOff)

	_, err := f.sys.Update(f.ctx, a, filed.ID, later)
	if errors.Is(err, api.ErrUnsupported) {
		assert.Equal(t, filed.Version, f.get(filed.ID).Version, "refused whole")
		t.Skip("backend predates putting tickets off")
	}
	require.ErrorIs(t, err, tickets.ErrUserOnly, "the agent that filed it can't")
	got := putOff(filed.ID)
	assert.True(t, got.PutOff)
	assert.Equal(t, "after the release", got.PutOffReason)
	assert.NotEqual(t, filed.Version, got.Version)
	listed, err := f.list(&tickets.Query{IDs: []ident.TicketID{filed.ID}})
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.True(t, listed[0].PutOff)
	_, err = f.sys.Update(f.ctx, user, filed.ID, &tickets.TicketChange{Title: ptr("renamed")})
	require.NoError(t, err)
	assert.True(t, f.get(filed.ID).PutOff, "another edit leaves it")

	_, err = f.sys.Update(f.ctx, user, filed.ID, &tickets.TicketChange{PutOff: &tickets.PutOffChange{}})
	require.NoError(t, err)
	back := f.get(filed.ID)
	assert.False(t, back.PutOff, "the user takes it back")
	assert.Empty(t, back.PutOffReason)

	putOff(filed.ID)
	for _, to := range []tickets.UserID{"aaron", ""} {
		_, err = f.sys.Assign(f.ctx, user, filed.ID, to)
		require.NoError(t, err)
		assert.False(t, f.get(filed.ID).PutOff, "assigned to %q", to)
		assert.Empty(t, f.get(filed.ID).PutOffReason)
	}

	putOff(filed.ID)
	for _, to := range []tickets.Status{tickets.StatusCancelled, tickets.StatusPreparing} {
		_, err = f.setStatus(user, filed.ID, to)
		require.NoError(t, err)
		assert.False(t, f.get(filed.ID).PutOff, "moved to %s", to)
	}

	own := f.create(user, &tickets.NewTicket{Title: "the user's own"})
	_, err = f.sys.Update(f.ctx, user, own.ID, later)
	require.ErrorIs(t, err, tickets.ErrInvalid, "one no agent filed")
	_, err = f.sys.Assign(f.ctx, user, filed.ID, "aaron")
	require.NoError(t, err)
	_, err = f.sys.Update(f.ctx, user, filed.ID, later)
	require.ErrorIs(t, err, tickets.ErrInvalid, "one someone has taken")
}

// Background lowers a ticket's priority, so anyone who may edit a ticket
// may set it; taking work out of the background claims capacity the user
// kept for other work, so only the user may clear it. No ticket is both
// urgent and background.
func testBackground(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	a := f.agent("auditor-1")
	normal := f.filedBy(a, "a follow-up")
	filed := f.create(a, &tickets.NewTicket{Title: "paydown", Background: true})
	assert.True(t, f.get(filed.ID).Background, "an agent files background work")
	assert.False(t, normal.Background)

	bg, err := f.list(&tickets.Query{Background: ptr(true)})
	require.NoError(t, err)
	assert.Equal(t, []ident.TicketID{filed.ID}, refIDs(bg))
	fg, err := f.list(&tickets.Query{Background: ptr(false)})
	require.NoError(t, err)
	assert.NotContains(t, refIDs(fg), filed.ID)

	marked, err := f.sys.Update(f.ctx, a, normal.ID, &tickets.TicketChange{Background: ptr(true)})
	require.NoError(t, err, "an agent puts a ticket it may edit into the background")
	assert.True(t, marked.Background)
	_, err = f.sys.Update(f.ctx, a, normal.ID, &tickets.TicketChange{Background: ptr(false)})
	require.ErrorIs(t, err, tickets.ErrBackgroundUserOnly, "but doesn't take it out")
	_, err = f.sys.Update(f.ctx, a, normal.ID, &tickets.TicketChange{Background: ptr(true)})
	require.NoError(t, err, "restating it is no change")
	cleared, err := f.sys.Update(f.ctx, user, normal.ID, &tickets.TicketChange{Background: ptr(false)})
	require.NoError(t, err)
	assert.False(t, cleared.Background, "the user takes it out")

	_, err = f.sys.Create(f.ctx, user, &tickets.NewTicket{Title: "both", Urgent: true, Background: true})
	require.ErrorIs(t, err, tickets.ErrUrgentAndBackground)
	_, err = f.sys.Update(f.ctx, user, filed.ID, &tickets.TicketChange{Urgent: &tickets.UrgentChange{Urgent: true}})
	require.ErrorIs(t, err, tickets.ErrUrgentAndBackground, "marking background work urgent")
	urgent := f.create(user, &tickets.NewTicket{Title: "burning", Urgent: true})
	_, err = f.sys.Update(f.ctx, user, urgent.ID, &tickets.TicketChange{Background: ptr(true)})
	require.ErrorIs(t, err, tickets.ErrUrgentAndBackground, "putting urgent work in the background")
	swapped, err := f.sys.Update(f.ctx, user, urgent.ID, &tickets.TicketChange{
		Urgent: &tickets.UrgentChange{}, Background: ptr(true),
	})
	require.NoError(t, err, "one change may swap them")
	assert.True(t, swapped.Background)
	assert.False(t, swapped.Urgent)
}

// An agent raises a discussion on its own ticket, but only a person ends
// it: the risky decision it holds is the person's to review, so no agent
// move takes the ticket out, and none walks it on to done.
func testOnlyTheUserEndsADiscussion(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	a := f.agent("builder-1")
	_, err := f.setStatus(a, a.Ticket, tickets.StatusDiscussion)
	require.NoError(t, err, "the agent raises it")
	for _, to := range []tickets.Status{tickets.StatusPreparing, tickets.StatusOpen, tickets.StatusInProgress, tickets.StatusCancelled} {
		_, err := f.setStatus(a, a.Ticket, to)
		require.ErrorIs(t, err, tickets.ErrUserOnly, "the agent moving it to %s", to)
	}
	assert.Equal(t, tickets.StatusDiscussion, f.get(a.Ticket).Status)
	_, err = f.setStatus(a, a.Ticket, tickets.StatusDiscussion)
	require.NoError(t, err, "restating the status it has is no move")
	resolved, err := f.setStatus(user, a.Ticket, tickets.StatusInProgress)
	require.NoError(t, err, "the user resolves it")
	assert.Equal(t, tickets.StatusInProgress, resolved.Status)
}

// The user accepts a filing and grants it AutoMerge, having read it: its
// filer may not then rewrite it. The agent working it, and blockers, are
// unaffected.
func testAutoMergeLocksTheFilingsScope(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	a := f.agent("builder-1")
	filed := f.filedBy(a, "follow-up")
	_, err := f.sys.Update(f.ctx, user, filed.ID, &tickets.TicketChange{AutoMerge: ptr(true)})
	require.NoError(t, err)

	for name, change := range map[string]*tickets.TicketChange{
		"title": {Title: ptr("bigger")}, "body": {Body: ptr("more")},
		"repos": {Repos: &[]string{"elsewhere"}}, "agent": {Agent: &tickets.AgentSpec{Harness: "pi"}},
	} {
		_, err := f.sys.Update(f.ctx, a, filed.ID, change)
		require.ErrorIs(t, err, tickets.ErrAutoMergeScopeLocked, name)
	}
	got := f.get(filed.ID)
	assert.Equal(t, "follow-up", got.Title)
	assert.Empty(t, got.Repos)

	blocker := f.ticket("Blocker")
	_, err = f.sys.AddBlocker(f.ctx, a, filed.ID, blocker.ID)
	require.NoError(t, err, "it may still chain it")
	f.claimed(filed.ID)
	refiner := ident.AgentPrincipal("builder-2", filed.ID)
	_, err = f.sys.Update(f.ctx, refiner, filed.ID, &tickets.TicketChange{Body: ptr("refined")})
	require.NoError(t, err, "the agent working it refines it")
}

// A filing is refined by the agent working it, not pushed on by its filer.
func testAgentStatusAuthority(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	a := f.agent("builder-1")
	filed := f.filedBy(a, "follow-up")
	for _, to := range []tickets.Status{tickets.StatusOpen, tickets.StatusDiscussion, tickets.StatusMisconfigured} {
		_, err := f.setStatus(a, filed.ID, to)
		require.ErrorIs(t, err, tickets.ErrStatusNotPermitted, "the filer moving it to %s", to)
	}
	f.reach(filed.ID, tickets.StatusOpen)
	_, err := f.setStatus(a, filed.ID, tickets.StatusInProgress)
	require.ErrorIs(t, err, tickets.ErrStatusNotPermitted, "nor starting it")
	assert.Equal(t, tickets.StatusOpen, f.get(filed.ID).Status)

	second := f.filedBy(a, "second")
	f.claimed(second.ID)
	refiner := ident.AgentPrincipal("builder-2", second.ID)
	moved, err := f.setStatus(refiner, second.ID, tickets.StatusOpen)
	require.NoError(t, err, "the agent working it moves it on")
	assert.Equal(t, tickets.StatusOpen, moved.Status)

	_, err = f.setStatus(a, filed.ID, tickets.StatusOpen)
	require.NoError(t, err, "restating the status it has is no move")
	_, err = f.sys.Update(f.ctx, a, second.ID, &tickets.TicketChange{Status: ptr(tickets.StatusOpen), Body: ptr("notes")})
	require.NoError(t, err, "nor, with an edit of a filing it may edit")
	cancelled, err := f.setStatus(a, filed.ID, tickets.StatusCancelled)
	require.NoError(t, err, "a filer may drop its own filing")
	assert.Equal(t, tickets.StatusCancelled, cancelled.Status)
}

func testAutoMergeIsTheUsers(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	a := f.agent("builder-1")

	for _, v := range []bool{true, false} {
		_, err := f.sys.Update(f.ctx, a, a.Ticket, &tickets.TicketChange{AutoMerge: ptr(v)})
		require.ErrorIs(t, err, tickets.ErrAutoMergeUserOnly, "not even on its own ticket, to %v", v)
	}
	_, err := f.sys.Create(f.ctx, a, &tickets.NewTicket{Title: "grant myself", AutoMerge: true})
	require.ErrorIs(t, err, tickets.ErrAutoMergeUserOnly)
	assert.False(t, f.get(a.Ticket).AutoMerge)

	set, err := f.sys.Update(f.ctx, user, a.Ticket, &tickets.TicketChange{AutoMerge: ptr(true)})
	require.NoError(t, err)
	assert.True(t, set.AutoMerge)
	// What an agent may change alongside is still refused whole: the change
	// is atomic.
	_, err = f.sys.Update(f.ctx, a, a.Ticket, &tickets.TicketChange{Title: ptr("renamed"), AutoMerge: ptr(false)})
	require.ErrorIs(t, err, tickets.ErrAutoMergeUserOnly)
	got := f.get(a.Ticket)
	assert.True(t, got.AutoMerge)
	assert.NotEqual(t, "renamed", got.Title)
}

func testUrgentAllowed(t *testing.T, nb NewBackend) {
	f := newFixtureWith(t, nb, &tickets.Config{AgentsMaySetUrgent: true})
	a := f.agent("builder-1")

	_, err := f.sys.Create(f.ctx, a, &tickets.NewTicket{Title: "no reason", Urgent: true})
	require.ErrorIs(t, err, tickets.ErrUrgentReasonRequired)
	_, err = f.sys.Create(f.ctx, a, &tickets.NewTicket{Title: "blank reason", Urgent: true, UrgentReason: "  "})
	require.ErrorIs(t, err, tickets.ErrUrgentReasonRequired)

	filed := f.create(a, &tickets.NewTicket{Title: "main is red", Urgent: true, UrgentReason: "main is red: e2e"})
	assert.True(t, filed.Urgent)
	assert.Equal(t, "main is red: e2e", filed.UrgentReason)
	requireUrgentComment(t, filed.Comments, a, "main is red: e2e")

	_, err = f.sys.Update(f.ctx, a, a.Ticket, &tickets.TicketChange{Urgent: &tickets.UrgentChange{Urgent: true}})
	require.ErrorIs(t, err, tickets.ErrUrgentReasonRequired)
	marked, err := f.sys.Update(f.ctx, a, a.Ticket, &tickets.TicketChange{
		Urgent: &tickets.UrgentChange{Urgent: true, Reason: "the build is broken"},
	})
	require.NoError(t, err)
	assert.True(t, marked.Urgent)
	assert.Equal(t, "the build is broken", marked.UrgentReason)
	requireUrgentComment(t, marked.Comments, a, "the build is broken")
	edited, err := f.sys.Update(f.ctx, a, a.Ticket, &tickets.TicketChange{Body: ptr("progress notes")})
	require.NoError(t, err)
	assert.Len(t, edited.Comments, len(marked.Comments), "an edit of an urgent ticket doesn't repeat the reason")

	cleared, err := f.sys.Update(f.ctx, a, a.Ticket, &tickets.TicketChange{Urgent: &tickets.UrgentChange{}})
	require.NoError(t, err)
	assert.False(t, cleared.Urgent)
	assert.Empty(t, cleared.UrgentReason)
}

func requireUrgentComment(t *testing.T, comments []tickets.Comment, by ident.Principal, reason string) {
	t.Helper()
	require.NotEmpty(t, comments)
	last := comments[len(comments)-1]
	assert.Equal(t, by, last.Author)
	assert.Contains(t, last.Body, reason)
}

func testUrgentNotAllowed(t *testing.T, nb NewBackend) {
	f := newFixtureWith(t, nb, &tickets.Config{AgentsMaySetUrgent: false})
	a := f.agent("builder-1")

	_, err := f.sys.Create(f.ctx, a, &tickets.NewTicket{Title: "urgent", Urgent: true, UrgentReason: "main is red"})
	require.ErrorIs(t, err, tickets.ErrUrgentNotAllowed)
	_, err = f.sys.Update(f.ctx, a, a.Ticket, &tickets.TicketChange{
		Urgent: &tickets.UrgentChange{Urgent: true, Reason: "main is red"},
	})
	require.ErrorIs(t, err, tickets.ErrUrgentNotAllowed)
	assert.False(t, f.get(a.Ticket).Urgent)
	f.create(a, &tickets.NewTicket{Title: "not urgent"}) // the flag only gates Urgent

	// The user may always, with or without a reason.
	marked, err := f.sys.Update(f.ctx, user, a.Ticket, &tickets.TicketChange{Urgent: &tickets.UrgentChange{Urgent: true}})
	require.NoError(t, err)
	assert.True(t, marked.Urgent)
	_, err = f.sys.Update(f.ctx, a, a.Ticket, &tickets.TicketChange{Urgent: &tickets.UrgentChange{}})
	require.ErrorIs(t, err, tickets.ErrUrgentNotAllowed, "nor may it clear one")
	f.create(user, &tickets.NewTicket{Title: "users may", Urgent: true})

	padded, err := f.sys.Update(f.ctx, user, a.Ticket, &tickets.TicketChange{
		Urgent: &tickets.UrgentChange{Urgent: true, Reason: "  main is red  "},
	})
	require.NoError(t, err)
	assert.Equal(t, "main is red", padded.UrgentReason, "stored trimmed")
	blank := f.create(user, &tickets.NewTicket{Title: "blank reason", Urgent: true, UrgentReason: "  "})
	assert.Empty(t, blank.UrgentReason)
	assert.Empty(t, blank.Comments, "no reason, no comment")
	cleared, err := f.sys.Update(f.ctx, user, a.Ticket, &tickets.TicketChange{
		Urgent: &tickets.UrgentChange{Urgent: false, Reason: "  "},
	})
	require.NoError(t, err)
	assert.Empty(t, cleared.UrgentReason, "clearing clears the reason")
}

// The same scope as blockers: its own live ticket, or one it filed that
// nobody has started.
func testAgentEditScope(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	a, b := f.agent("builder-1"), f.agent("builder-2")

	_, err := f.sys.Update(f.ctx, a, a.Ticket, &tickets.TicketChange{Body: ptr("notes")})
	require.NoError(t, err, "its own ticket")
	filed := f.filedBy(a, "follow-up")
	_, err = f.sys.Update(f.ctx, a, filed.ID, &tickets.TicketChange{Body: ptr("more")})
	require.NoError(t, err, "one it filed, preparing")

	started := f.filedBy(a, "started")
	f.reach(started.ID, tickets.StatusInProgress)
	for name, id := range map[string]ident.TicketID{
		"a person's ticket":      f.ticket("person's").ID,
		"another agent's ticket": b.Ticket,
		"another agent's filing": f.filedBy(b, "b's").ID,
		"its filing, started":    started.ID,
	} {
		_, err := f.sys.Update(f.ctx, a, id, &tickets.TicketChange{Body: ptr("meddling")})
		require.ErrorIs(t, err, tickets.ErrNotEditable, name)
		assert.NotEqual(t, "meddling", f.get(id).Body, name)
	}
}

func testAgentStartsPreparing(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	a := f.agent("builder-1")
	_, err := f.sys.Create(f.ctx, a, &tickets.NewTicket{Title: "straight to work", Status: tickets.StatusOpen})
	require.ErrorIs(t, err, tickets.ErrNotPermitted, "another agent refines it first")
	assert.Equal(t, tickets.StatusPreparing, f.create(a, &tickets.NewTicket{Title: "x", Status: tickets.StatusPreparing}).Status)
}

func testAgentOfAMissingTicket(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	ghost := ident.AgentPrincipal("ghost", missing)
	work := f.ticket("Work")
	blocker := f.ticket("Blocker")

	_, err := f.sys.Create(f.ctx, ghost, &tickets.NewTicket{Title: "x"})
	require.ErrorIs(t, err, tickets.ErrInvalidPrincipal)
	_, err = f.sys.Update(f.ctx, ghost, work.ID, &tickets.TicketChange{Body: ptr("x")})
	require.ErrorIs(t, err, tickets.ErrInvalidPrincipal)
	_, err = f.sys.AddBlocker(f.ctx, ghost, work.ID, blocker.ID)
	require.ErrorIs(t, err, tickets.ErrInvalidPrincipal)
	_, err = f.sys.Assign(f.ctx, ghost, work.ID, "")
	require.ErrorIs(t, err, tickets.ErrUserOnly, "which no agent may do, of a real ticket or not")
	_, err = f.sys.Claim(f.ctx, ghost, work.ID, machine("m1"))
	require.ErrorIs(t, err, tickets.ErrInvalidPrincipal)
	_, err = f.sys.AddBlocker(f.ctx, ident.Principal{Kind: ident.Agent, Agent: "no-ticket"}, work.ID, blocker.ID)
	require.ErrorIs(t, err, tickets.ErrInvalidPrincipal)
}

// An agent says what the work needs; which machine it is tied to is the
// user's call, so an agent neither adds a host pin nor drops one.
func testNeedsAuthority(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	a := f.agent("builder-1")
	needs := func(by ident.Principal, id ident.TicketID, labels ...string) error {
		_, err := f.sys.Update(f.ctx, by, id, &tickets.TicketChange{Needs: &labels})
		return err
	}
	require.NoError(t, needs(user, a.Ticket, "host:den", "gpu"))

	followUp := f.filedBy(a, "follow-up")
	assert.Empty(t, followUp.Needs, "a filing inherits neither its parent's pin nor its capabilities")
	filed := f.create(a, &tickets.NewTicket{Title: "render", Needs: []string{"gpu"}})
	assert.Equal(t, []string{"gpu"}, filed.Needs)
	_, err := f.sys.Create(f.ctx, a, &tickets.NewTicket{Title: "here", Needs: []string{"host:den"}})
	require.ErrorIs(t, err, tickets.ErrHostPinUserOnly)

	require.ErrorIs(t, needs(a, filed.ID, "gpu", "host:den"), tickets.ErrHostPinUserOnly)
	require.NoError(t, needs(a, filed.ID, "blender"))
	require.ErrorIs(t, needs(a, a.Ticket, "gpu"), tickets.ErrHostPinUserOnly, "leaving the pin out would lift it")
	require.ErrorIs(t, needs(a, a.Ticket, "host:attic"), tickets.ErrHostPinUserOnly)
	require.NoError(t, needs(a, a.Ticket, "blender", "host:den"))
	assert.Equal(t, []string{"blender", "host:den"}, f.get(a.Ticket).Needs)

	other := f.ticket("someone else's")
	require.ErrorIs(t, needs(a, other.ID, "gpu"), tickets.ErrNotEditable)
	require.NoError(t, needs(user, a.Ticket))
	assert.Empty(t, f.get(a.Ticket).Needs)
}
