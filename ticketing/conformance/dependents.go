package conformance

import (
	"slices"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Cancelling a ticket that unfinished ones wait on: see tickets.CheckDependents.

// cancelMode is how a ticket is cancelled: outside the team workflow through
// Update, in it through ChangeWorkflow. The rule is the same.
type cancelMode struct {
	name     string
	workflow bool
}

var cancelModes = []cancelMode{{"off", false}, {"on", true}}

type cancelFixture struct {
	*fixture
	mode cancelMode
}

var dependentsTests = []struct {
	name string
	run  func(f *cancelFixture)
}{
	{"RefusedWithoutADecision", (*cancelFixture).refusedWithoutDecision},
	{"NoneActiveNeedsNoDecision", (*cancelFixture).noneActive},
	{"KeepBlocked", (*cancelFixture).keepBlocked},
	{"UnblockLeavesOtherBlockers", (*cancelFixture).unblockLeavesOthers},
	{"UnblockResumesOnce", (*cancelFixture).unblockResumesOnce},
	{"ReplaceNeverShowsUnblocked", (*cancelFixture).replaceStaysBlocked},
	{"ReplaceWithADoneTicketResumesOnce", (*cancelFixture).replaceWithDone},
	{"ReplaceWithATicketAlreadyWaitedOn", (*cancelFixture).replaceAlreadyWaitedOn},
	{"BadDecisionsChangeNothing", (*cancelFixture).badDecisions},
	{"AReplacementCycleIsJudgedWithoutTheLiftedEdge", (*cancelFixture).replacementCycle},
	{"ADependentTheDeciderDidntSeeIsRefused", (*cancelFixture).unseenDependent},
	{"AnAgentLiftsOnlyWhatItMay", (*cancelFixture).agentAuthority},
	{"ADecisionSettlesACancelledTicket", (*cancelFixture).settleLater},
	{"RacingABlockerNeverStallsUnseen", (*cancelFixture).race},
}

func keepBlocked() *tickets.DependentsDecision {
	return &tickets.DependentsDecision{Choice: tickets.DependentsKeepBlocked}
}

func unblock() *tickets.DependentsDecision {
	return &tickets.DependentsDecision{Choice: tickets.DependentsUnblock}
}

func replaceWith(id ident.TicketID) *tickets.DependentsDecision {
	return &tickets.DependentsDecision{Choice: tickets.DependentsReplace, ReplaceWith: id}
}

// target is an open ticket to cancel, in the workflow when the mode is.
func (f *cancelFixture) target(title string) *tickets.Ticket {
	f.t.Helper()
	t := f.ticket(title)
	f.enrol(t.ID, "")
	return t
}

func (f *cancelFixture) enrol(id ident.TicketID, lead ident.AgentID) {
	f.t.Helper()
	if f.mode.workflow {
		f.ensureWorkflow(id, &tickets.Workflow{Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: lead}})
	}
}

func (f *cancelFixture) cancel(by ident.Principal, id ident.TicketID, d *tickets.DependentsDecision) error {
	if !f.mode.workflow || f.get(id).Status == tickets.StatusCancelled {
		return f.updateCancelled(by, id, d)
	}
	who := tickets.Actor{Kind: tickets.ActorUser}
	if !by.IsUser() {
		who = tickets.Actor{Kind: tickets.ActorAgent, Agent: by.Agent}
	}
	_, err := f.sys.ChangeWorkflow(f.ctx, by, id, &tickets.WorkflowChange{
		Event: tickets.WorkflowCancel{WorkflowEventBase: tickets.WorkflowEventBase{Who: who}, Dependents: d}})
	return err
}

func (f *cancelFixture) updateCancelled(by ident.Principal, id ident.TicketID, d *tickets.DependentsDecision) error {
	_, err := f.sys.Update(f.ctx, by, id, &tickets.TicketChange{Status: ptr(tickets.StatusCancelled), Dependents: d})
	return err
}

func (f *fixture) blockerIDs(id ident.TicketID) []ident.TicketID {
	f.t.Helper()
	return ids(f.get(id).BlockedBy)
}

// watch gives the events each ticket gets from here to the call.
func (f *fixture) watch(of ...ident.TicketID) func() map[ident.TicketID][]seen {
	f.t.Helper()
	m := newMarker(f)
	ch := start(f.t, f.sys, "")
	m.upTo(ch, of...)
	return func() map[ident.TicketID][]seen { return m.upTo(ch, of...).seen() }
}

func (f *cancelFixture) refusedWithoutDecision() {
	t := f.t
	prereq, first, second := f.target("prereq"), f.ticket("first"), f.ticket("second")
	finished := f.ticket("finished")
	for _, w := range []*tickets.Ticket{first, second, finished} {
		f.blockedBy(w.ID, prereq.ID)
	}
	f.reach(finished.ID, tickets.StatusCancelled)
	events := f.watch(prereq.ID, first.ID, second.ID)
	before := f.get(prereq.ID)

	err := f.cancel(user, prereq.ID, nil)
	require.ErrorIs(t, err, tickets.ErrNeedsDependentsDecision)
	refused := (*tickets.DependentsError)(nil)
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, &tickets.DependentsError{
		Ticket: prereq.ID,
		Dependents: []tickets.Dependent{
			{Ticket: tickets.TicketRef{ID: first.ID, Title: "first", Status: tickets.StatusOpen}, WaitsOn: prereq.ID},
			{Ticket: tickets.TicketRef{ID: second.ID, Title: "second", Status: tickets.StatusOpen}, WaitsOn: prereq.ID},
		},
		Choices: []tickets.DependentsChoice{tickets.DependentsKeepBlocked, tickets.DependentsUnblock, tickets.DependentsReplace},
	}, refused)
	for _, want := range []ident.TicketID{prereq.ID, first.ID, second.ID} {
		assert.Contains(t, err.Error(), string(want))
	}

	assert.Equal(t, before, f.get(prereq.ID), "nothing written")
	assert.Equal(t, map[ident.TicketID][]seen{prereq.ID: {}, first.ID: {}, second.ID: {}}, events(), "nobody told")
	if f.mode.workflow {
		w, err := f.sys.GetWorkflow(f.ctx, prereq.ID)
		require.NoError(t, err)
		assert.Equal(t, tickets.StageDevReady, w.Stage)
	}
}

func (f *cancelFixture) noneActive() {
	alone, prereq, finished := f.target("alone"), f.target("prereq"), f.ticket("finished")
	f.blockedBy(finished.ID, prereq.ID)
	f.reach(finished.ID, tickets.StatusCancelled)
	require.NoError(f.t, f.cancel(user, alone.ID, nil))
	require.NoError(f.t, f.cancel(user, prereq.ID, nil))
	assert.Equal(f.t, tickets.StatusCancelled, f.get(alone.ID).Status)
	assert.Equal(f.t, tickets.StatusCancelled, f.get(prereq.ID).Status)

	eager := f.target("decided for nobody")
	require.NoError(f.t, f.cancel(user, eager.ID, unblock()), "a decision for nobody is no mistake")
}

func (f *cancelFixture) keepBlocked() {
	t := f.t
	prereq, work := f.target("prereq"), f.ticket("work")
	f.blockedBy(work.ID, prereq.ID)
	events := f.watch(work.ID)
	require.NoError(t, f.cancel(user, prereq.ID, keepBlocked()))
	assert.Equal(t, tickets.StatusCancelled, f.get(prereq.ID).Status)
	assert.Equal(t, []tickets.TicketRef{{ID: prereq.ID, Title: "prereq", Status: tickets.StatusCancelled}}, f.get(work.ID).BlockedBy)
	assert.Empty(t, events()[work.ID])
	_, err := f.setStatus(user, work.ID, tickets.StatusInProgress)
	require.ErrorIs(t, err, tickets.ErrBlocked, "a cancelled prerequisite still blocks")
}

func (f *cancelFixture) unblockLeavesOthers() {
	t := f.t
	prereq, other, work := f.target("prereq"), f.ticket("other"), f.ticket("work")
	f.blockedBy(work.ID, prereq.ID)
	f.blockedBy(work.ID, other.ID)
	events := f.watch(work.ID)
	require.NoError(t, f.cancel(user, prereq.ID, unblock()))
	assert.Equal(t, []ident.TicketID{other.ID}, f.blockerIDs(work.ID))
	assert.Equal(t, []seen{{tickets.EventBlockersChanged, work.ID, user}}, events()[work.ID], "still blocked, so not unblocked")
}

func (f *cancelFixture) unblockResumesOnce() {
	t := f.t
	prereq, work := f.target("prereq"), f.ticket("work")
	f.blockedBy(work.ID, prereq.ID)
	events := f.watch(work.ID)
	require.NoError(t, f.cancel(user, prereq.ID, unblock()))
	require.NoError(t, f.cancel(user, prereq.ID, unblock()), "asked again, there is nobody left to decide for")
	assert.Equal(t, []seen{{tickets.EventBlockersChanged, work.ID, user}, {tickets.EventUnblocked, work.ID, user}}, events()[work.ID])
	bodies := f.bodies(work.ID)
	assert.Equal(t, 1, countPrefix(bodies, "No longer blocked on #"+string(prereq.ID)), "%v", bodies)
	_, err := f.setStatus(user, work.ID, tickets.StatusInProgress)
	require.NoError(t, err)
}

func (f *fixture) bodies(id ident.TicketID) []string {
	f.t.Helper()
	var out []string
	for _, c := range f.comments(id) {
		out = append(out, c.Body)
	}
	return out
}

func countPrefix(in []string, prefix string) int {
	n := 0
	for _, s := range in {
		if len(s) >= len(prefix) && s[:len(prefix)] == prefix {
			n++
		}
	}
	return n
}

func (f *cancelFixture) replaceStaysBlocked() {
	t := f.t
	prereq, instead, work := f.target("prereq"), f.ticket("instead"), f.ticket("work")
	f.blockedBy(work.ID, prereq.ID)
	events := f.watch(work.ID)
	require.NoError(t, f.cancel(user, prereq.ID, replaceWith(instead.ID)))
	assert.Equal(t, []ident.TicketID{instead.ID}, f.blockerIDs(work.ID))
	assert.Equal(t, []seen{{tickets.EventBlockersChanged, work.ID, user}}, events()[work.ID], "one change, and never unblocked")
	bodies := f.bodies(work.ID)
	assert.Equal(t, 1, countPrefix(bodies, "No longer blocked on #"+string(prereq.ID)), "%v", bodies)
	assert.Equal(t, 1, countPrefix(bodies, "Blocked on #"+string(instead.ID)), "%v", bodies)
	f.reach(instead.ID, tickets.StatusDone)
	assert.Empty(t, f.blockerIDs(work.ID))
}

func (f *cancelFixture) replaceWithDone() {
	t := f.t
	prereq, landed, work := f.target("prereq"), f.ticket("landed"), f.ticket("work")
	f.reach(landed.ID, tickets.StatusDone)
	f.blockedBy(work.ID, prereq.ID)
	events := f.watch(work.ID)
	require.NoError(t, f.cancel(user, prereq.ID, replaceWith(landed.ID)))
	assert.Empty(t, f.blockerIDs(work.ID))
	assert.Equal(t, []seen{{tickets.EventBlockersChanged, work.ID, user}, {tickets.EventUnblocked, work.ID, user}}, events()[work.ID])
}

func (f *cancelFixture) replaceAlreadyWaitedOn() {
	t := f.t
	prereq, instead, work := f.target("prereq"), f.ticket("instead"), f.ticket("work")
	f.blockedBy(work.ID, prereq.ID)
	f.blockedBy(work.ID, instead.ID)
	events := f.watch(work.ID)
	require.NoError(t, f.cancel(user, prereq.ID, replaceWith(instead.ID)))
	assert.Equal(t, []ident.TicketID{instead.ID}, f.blockerIDs(work.ID))
	assert.Equal(t, []seen{{tickets.EventBlockersChanged, work.ID, user}}, events()[work.ID])
}

func (f *cancelFixture) badDecisions() {
	t := f.t
	prereq, gone, work, behind := f.target("prereq"), f.ticket("gone"), f.ticket("work"), f.ticket("behind")
	f.reach(gone.ID, tickets.StatusCancelled)
	f.blockedBy(work.ID, prereq.ID)
	f.blockedBy(behind.ID, work.ID)
	events := f.watch(prereq.ID, work.ID)
	for name, c := range map[string]struct {
		d    *tickets.DependentsDecision
		want error
	}{
		"an unknown choice":            {&tickets.DependentsDecision{Choice: "shrug"}, tickets.ErrInvalid},
		"no choice":                    {&tickets.DependentsDecision{}, tickets.ErrInvalid},
		"no replacement":               {replaceWith(""), tickets.ErrInvalid},
		"a replacement and unblocking": {&tickets.DependentsDecision{Choice: tickets.DependentsUnblock, ReplaceWith: gone.ID}, tickets.ErrInvalid},
		"a missing replacement":        {replaceWith(missing), tickets.ErrNotFound},
		"a malformed replacement":      {replaceWith("no-such-id"), tickets.ErrNotFound},
		"itself":                       {replaceWith(prereq.ID), tickets.ErrInvalid},
		"a cancelled replacement":      {replaceWith(gone.ID), tickets.ErrInvalid},
		"the waiting ticket":           {replaceWith(work.ID), tickets.ErrCycle},
		"one that waits on it":         {replaceWith(behind.ID), tickets.ErrCycle},
	} {
		require.ErrorIs(t, f.cancel(user, prereq.ID, c.d), c.want, name)
		assert.Equal(t, []ident.TicketID{prereq.ID}, f.blockerIDs(work.ID), name)
		assert.Equal(t, tickets.StatusOpen, f.get(prereq.ID).Status, name)
	}
	_, err := f.sys.Update(f.ctx, user, work.ID, &tickets.TicketChange{Title: ptr("renamed"), Dependents: unblock()})
	require.ErrorIs(t, err, tickets.ErrInvalid, "only with cancelling")
	assert.Equal(t, map[ident.TicketID][]seen{prereq.ID: {}, work.ID: {}}, events())
}

func (f *cancelFixture) replacementCycle() {
	t := f.t
	// instead waits on prereq, which waits on nothing: work may still wait on
	// instead, but instead, itself held by the cancelled ticket, can't.
	prereq, instead, work := f.target("prereq"), f.ticket("instead"), f.ticket("work")
	f.blockedBy(work.ID, prereq.ID)
	f.blockedBy(instead.ID, prereq.ID)
	require.ErrorIs(t, f.cancel(user, prereq.ID, replaceWith(instead.ID)), tickets.ErrCycle)
	assert.Equal(t, []ident.TicketID{prereq.ID}, f.blockerIDs(work.ID), "nor is the other half done")
	assert.Equal(t, []ident.TicketID{prereq.ID}, f.blockerIDs(instead.ID))

	// late reaches held only through the edge being lifted, which no longer
	// counts.
	held, old, late := f.ticket("held"), f.target("old"), f.ticket("late")
	f.blockedBy(held.ID, old.ID)
	f.blockedBy(old.ID, late.ID)
	require.NoError(t, f.cancel(user, old.ID, replaceWith(late.ID)))
	assert.Equal(t, []ident.TicketID{late.ID}, f.blockerIDs(held.ID))
}

func (f *cancelFixture) unseenDependent() {
	t := f.t
	prereq, shown, since := f.target("prereq"), f.ticket("shown"), f.ticket("since")
	f.blockedBy(shown.ID, prereq.ID)
	f.blockedBy(since.ID, prereq.ID)
	d := unblock()
	d.Expect = []ident.TicketID{shown.ID}
	err := f.cancel(user, prereq.ID, d)
	refused := (*tickets.DependentsError)(nil)
	require.ErrorAs(t, err, &refused)
	assert.Len(t, refused.Dependents, 2, "the list as it is now")
	assert.Equal(t, []ident.TicketID{prereq.ID}, f.blockerIDs(shown.ID))

	d.Expect = append(d.Expect, since.ID, missing)
	require.NoError(t, f.cancel(user, prereq.ID, d), "one that stopped waiting needs nothing")
}

func (f *cancelFixture) agentAuthority() {
	t := f.t
	a := f.agent("builder-1")
	// Its own ticket, so that it may cancel it in either mode.
	f.enrol(a.Ticket, a.Agent)
	mine, theirs := f.filedBy(a, "mine", a.Ticket), f.ticket("theirs")
	f.blockedBy(theirs.ID, a.Ticket)

	err := f.cancel(a, a.Ticket, nil)
	refused := (*tickets.DependentsError)(nil)
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, []tickets.DependentsChoice{tickets.DependentsKeepBlocked}, refused.Choices, "only what it may do")
	require.ErrorIs(t, f.cancel(a, a.Ticket, unblock()), tickets.ErrNotPermitted)
	require.ErrorIs(t, f.cancel(a, a.Ticket, replaceWith(mine.ID)), tickets.ErrNotPermitted)
	assert.Equal(t, []ident.TicketID{a.Ticket}, f.blockerIDs(mine.ID), "not half done")
	assert.Equal(t, tickets.StatusInProgress, f.get(a.Ticket).Status)

	// On a ticket it filed itself, an edge a person added stays theirs.
	_, err = f.sys.RemoveBlocker(f.ctx, user, theirs.ID, a.Ticket)
	require.NoError(t, err)
	filed := f.filedBy(a, "filed")
	f.blockedBy(filed.ID, a.Ticket)
	require.ErrorIs(t, f.cancel(a, a.Ticket, unblock()), tickets.ErrBlockerNotRemovable)
	_, err = f.sys.RemoveBlocker(f.ctx, user, filed.ID, a.Ticket)
	require.NoError(t, err)

	require.NoError(t, f.cancel(a, a.Ticket, unblock()), "its own edge on its own filing")
	assert.Empty(t, f.blockerIDs(mine.ID))
}

func (f *cancelFixture) settleLater() {
	t := f.t
	prereq, instead, work := f.target("prereq"), f.ticket("instead"), f.ticket("work")
	f.blockedBy(work.ID, prereq.ID)
	require.NoError(t, f.cancel(user, prereq.ID, keepBlocked()))
	if !f.mode.workflow { // in it, the chart refuses cancelling twice
		require.NoError(t, f.cancel(user, prereq.ID, nil), "a hold already decided isn't asked about again")
	}
	require.NoError(t, f.cancel(user, prereq.ID, replaceWith(instead.ID)))
	assert.Equal(t, []ident.TicketID{instead.ID}, f.blockerIDs(work.ID))
	assert.Equal(t, tickets.StatusCancelled, f.get(prereq.ID).Status)
}

// sentAgain is of RunDependentsRetried.
func (f *cancelFixture) sentAgain() {
	t := f.t
	prereq, work := f.target("prereq"), f.ticket("work")
	f.blockedBy(work.ID, prereq.ID)
	events := f.watch(prereq.ID, work.ID)
	ctx := tickets.WithRequestID(f.ctx, "cancel-once")
	change := &tickets.WorkflowChange{Event: tickets.WorkflowCancel{WorkflowEventBase: userEvent(tickets.WorkflowEventBase{}), Dependents: unblock()}}
	for range 2 {
		if f.mode.workflow {
			_, err := f.sys.ChangeWorkflow(ctx, user, prereq.ID, change)
			require.NoError(t, err)
			continue
		}
		_, err := f.sys.Update(ctx, user, prereq.ID, &tickets.TicketChange{
			Status: ptr(tickets.StatusCancelled), IfStatus: ptr(tickets.StatusOpen), Dependents: unblock()})
		require.NoError(t, err, "its condition held when it was done")
	}
	got := events()
	assert.Equal(t, []seen{{tickets.EventBlockersChanged, work.ID, user}, {tickets.EventUnblocked, work.ID, user}}, got[work.ID])
	assert.Equal(t, 1, countPrefix(f.bodies(work.ID), "No longer blocked on #"))
}

// Whichever of the two lands first, no ticket ends up waiting on a cancelled
// one unless someone who knew chose that.
func (f *cancelFixture) race() {
	t := f.t
	for range 8 {
		prereq, work := f.target("prereq"), f.ticket("work")
		var wg sync.WaitGroup
		var cancelErr, blockErr error
		wg.Go(func() { cancelErr = f.cancel(user, prereq.ID, nil) })
		wg.Go(func() { _, blockErr = f.sys.AddBlocker(f.ctx, user, work.ID, prereq.ID) })
		wg.Wait()
		require.NoError(t, blockErr)
		if cancelErr != nil {
			require.ErrorIs(t, cancelErr, tickets.ErrNeedsDependentsDecision)
			assert.Equal(t, tickets.StatusOpen, f.get(prereq.ID).Status)
			continue
		}
		assert.Equal(t, tickets.StatusCancelled, f.get(prereq.ID).Status, "it was cancelled first, and the blocker added knowingly")
	}
}

var epicDependentsTests = []test{
	{"Epic/ChildrenAreRefusedFirst", epicChildrenFirst},
	{"Epic/WithChildrenCoversWhatWaitsOnThem", epicWithChildren},
}

// epic is an epic with two open children, the second waiting on the first.
func (f *fixture) epic() (epic, first, second *tickets.Ticket) {
	f.t.Helper()
	epic, first, second = f.ticket("epic"), f.ticket("first child"), f.ticket("second child")
	f.importWorkflow(epic.ID, &tickets.Workflow{Stage: tickets.StageLeadIntake, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic}})
	for _, c := range []*tickets.Ticket{first, second} {
		f.importWorkflow(c.ID, &tickets.Workflow{Stage: tickets.StageDevReady, Parent: epic.ID, Epic: epic.ID,
			Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}})
	}
	f.blockedBy(second.ID, first.ID)
	return epic, first, second
}

func epicChildrenFirst(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	epic, _, _ := f.epic()
	outside := f.ticket("outside")
	f.blockedBy(outside.ID, epic.ID)
	_, err := f.change(epic.ID, user, tickets.WorkflowCancel{WorkflowEventBase: userEvent(tickets.WorkflowEventBase{}), Dependents: unblock()}, "")
	require.ErrorIs(t, err, tickets.ErrWorkflowRefused, "a decision about what waits isn't one about the children")
	require.NotErrorIs(t, err, tickets.ErrNeedsDependentsDecision)
	assert.Equal(t, []ident.TicketID{epic.ID}, f.blockerIDs(outside.ID))
}

func epicWithChildren(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	epic, first, second := f.epic()
	outside := f.ticket("outside")
	f.blockedBy(outside.ID, epic.ID)
	f.blockedBy(outside.ID, second.ID)
	cancel := func(d *tickets.DependentsDecision) error {
		_, err := f.change(epic.ID, user, tickets.WorkflowCancel{
			WorkflowEventBase: userEvent(tickets.WorkflowEventBase{}), WithChildren: true, Dependents: d}, "")
		return err
	}
	refused := (*tickets.DependentsError)(nil)
	require.ErrorAs(t, cancel(nil), &refused)
	want := []tickets.Dependent{
		{Ticket: tickets.TicketRef{ID: outside.ID, Title: "outside", Status: tickets.StatusOpen}, WaitsOn: epic.ID},
		{Ticket: tickets.TicketRef{ID: outside.ID, Title: "outside", Status: tickets.StatusOpen}, WaitsOn: second.ID},
	}
	assert.Equal(t, want, refused.Dependents, "not the children that wait on each other")
	require.ErrorIs(t, cancel(replaceWith(first.ID)), tickets.ErrInvalid, "a child goes with the epic")

	events := f.watch(outside.ID)
	require.NoError(t, cancel(unblock()))
	assert.Empty(t, f.blockerIDs(outside.ID))
	assert.Equal(t, []seen{{tickets.EventBlockersChanged, outside.ID, user}, {tickets.EventUnblocked, outside.ID, user}}, events()[outside.ID])
	assert.True(t, slices.Equal([]ident.TicketID{first.ID}, f.blockerIDs(second.ID)), "the children's own edges stay")
}
