package conformance

import (
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

var statusTests = []test{
	{"Status/EveryTransitionAsTheTableSays", testEveryTransition},
	{"Status/OnlyTheUserReopens", testOnlyTheUserReopens},
	{"Status/StartingTheWorkWaitsOnBlockers", testStartingWaitsOnBlockers},
	{"Status/IfStatusMakesAChangeConditional", testIfStatus},
	{"Status/IfStatusRaceHasOneWinner", testIfStatusRace},
	{"Status/IfAgentMakesASpecEditConditional", testIfAgent},
	{"Status/ARefusedChangeAppliesNothingOfIt", testPartialRefusalIsAtomic},
	{"Status/AnUrgentReasonIsCommentedOnceWhenItChanges", testUrgentReasonComment},
	{"Status/ACommentGoesWithItsChange", testCommentWithChange},
	{"Status/IfVersionMakesAnEditConditional", testIfVersion},
}

// A ticket's version moves with every change to its own fields, and an
// edit made from a version its caller read applies only while the ticket
// is still at it: two people editing one ticket can't overwrite each other.
func testIfVersion(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	work, blocker := f.ticket("versioned"), f.ticket("blocker")
	read := work.Version
	require.NotEmpty(t, read)

	same, err := f.sys.Update(f.ctx, user, work.ID, &tickets.TicketChange{Title: ptr("versioned")})
	require.NoError(t, err)
	assert.Equal(t, read, same.Version, "a change that changes nothing leaves it")
	_, err = f.sys.Comment(f.ctx, user, work.ID, "a comment isn't an edit")
	require.NoError(t, err)
	f.blockedBy(work.ID, blocker.ID)
	assert.Equal(t, read, f.get(work.ID).Version, "nor are comments or blockers")

	edited, err := f.sys.Update(f.ctx, user, work.ID, &tickets.TicketChange{Body: ptr("mine"), IfVersion: &read})
	require.NoError(t, err)
	assert.NotEqual(t, read, edited.Version)
	_, err = f.sys.Update(f.ctx, user, work.ID, &tickets.TicketChange{Body: ptr("theirs"), IfVersion: &read})
	require.ErrorIs(t, err, tickets.ErrVersionChanged)
	got := f.get(work.ID)
	assert.Equal(t, "mine", got.Body, "a refused edit changes nothing")
	assert.Equal(t, edited.Version, got.Version)

	assigned, err := f.sys.Assign(f.ctx, user, work.ID, "aaron")
	require.NoError(t, err)
	assert.NotEqual(t, edited.Version, assigned.Version, "an assignment is an edit")
	_, err = f.sys.Update(f.ctx, user, work.ID, &tickets.TicketChange{Body: ptr("late"), IfVersion: &edited.Version})
	require.ErrorIs(t, err, tickets.ErrVersionChanged)
	_, err = f.sys.Update(f.ctx, user, work.ID, &tickets.TicketChange{Body: ptr("current"), IfVersion: &assigned.Version})
	require.NoError(t, err)
}

// A spec edit made from a spec its caller read applies only while the
// ticket still has that spec, so a partial edit merged onto a stale read
// can't undo another edit made since.
func testIfAgent(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	work := f.ticket("spec")
	was := work.Agent
	first := tickets.AgentSpec{Harness: "codex", Model: "m1"}
	_, err := f.sys.Update(f.ctx, user, work.ID, &tickets.TicketChange{Agent: &first, IfAgent: &was})
	require.NoError(t, err)
	stale := tickets.AgentSpec{Harness: was.Harness, Effort: "high"}
	_, err = f.sys.Update(f.ctx, user, work.ID, &tickets.TicketChange{Agent: &stale, IfAgent: &was})
	require.ErrorIs(t, err, tickets.ErrSpecChanged)
	assert.Equal(t, first, f.get(work.ID).Agent, "a refused edit changes nothing")
}

// A change's comment is written in the change's own write: posted when the
// change is made, and not at all when it is refused, so a move can't land
// without the comment that explains it.
func testCommentWithChange(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	a := f.agent("discussing")
	f.reach(a.Ticket, tickets.StatusInProgress)
	discussion, done := tickets.StatusDiscussion, tickets.StatusDone
	why := "Which schema?"
	moved, err := f.sys.Update(f.ctx, a, a.Ticket, &tickets.TicketChange{Status: &discussion, Comment: &why})
	require.NoError(t, err)
	assert.Equal(t, tickets.StatusDiscussion, moved.Status)
	cs := f.comments(a.Ticket)
	require.NotEmpty(t, cs)
	assert.Equal(t, why, cs[len(cs)-1].Body)
	assert.Equal(t, a, cs[len(cs)-1].Author)

	again := "And which index?"
	_, err = f.sys.Update(f.ctx, a, a.Ticket, &tickets.TicketChange{Status: &discussion, Comment: &again})
	require.NoError(t, err, "raising another decision while in discussion")
	cs = f.comments(a.Ticket)
	assert.Equal(t, again, cs[len(cs)-1].Body)

	refused := "never posted"
	_, err = f.sys.Update(f.ctx, a, a.Ticket, &tickets.TicketChange{Status: &done, Comment: &refused})
	require.Error(t, err, "an agent can't walk out of a discussion")
	assert.Len(t, f.comments(a.Ticket), len(cs), "a refused change posts nothing")
}

// A conditional change applies only while the ticket still has the status
// its caller saw; otherwise it is refused and changes nothing, so a stale
// writer can't undo a move made since.
func testIfStatus(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	work := f.ticket("conditional")
	open, inProgress, discussion := tickets.StatusOpen, tickets.StatusInProgress, tickets.StatusDiscussion
	title := "renamed"

	moved, err := f.sys.Update(f.ctx, user, work.ID, &tickets.TicketChange{Status: &inProgress, IfStatus: &open})
	require.NoError(t, err)
	assert.Equal(t, tickets.StatusInProgress, moved.Status)

	_, err = f.sys.Update(f.ctx, user, work.ID, &tickets.TicketChange{Status: &discussion, Title: &title, IfStatus: &open})
	require.ErrorIs(t, err, tickets.ErrStatusChanged)
	got := f.get(work.ID)
	assert.Equal(t, tickets.StatusInProgress, got.Status, "a refused change changes nothing")
	assert.Equal(t, "conditional", got.Title)

	a := f.agent("cas")
	_, err = f.sys.Update(f.ctx, a, a.Ticket, &tickets.TicketChange{Status: &inProgress, IfStatus: &open})
	require.ErrorIs(t, err, tickets.ErrStatusChanged, "a retried move under a stale condition is still refused")
}

// Every pair of statuses, through the implementation: each move the table
// has is made, and each it lacks is refused and changes nothing.
func testEveryTransition(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	for _, from := range tickets.Statuses() {
		for _, to := range tickets.Statuses() {
			work := f.ticket(fmt.Sprintf("%s to %s", from, to))
			f.reach(work.ID, from)
			got, err := f.setStatus(user, work.ID, to)
			if tickets.CanTransition(from, to) {
				require.NoError(t, err, "%s to %s", from, to)
				assert.Equal(t, to, got.Status)
				continue
			}
			require.ErrorIs(t, err, tickets.ErrInvalidTransition, "%s to %s", from, to)
			assert.Equal(t, from, f.get(work.ID).Status, "a refused move changes nothing")
		}
	}
}

// Reopening a finished ticket is a person's call, even the agent's own.
func testOnlyTheUserReopens(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	for _, end := range []tickets.Status{tickets.StatusDone, tickets.StatusCancelled} {
		a := f.agent("builder-" + string(end))
		f.reach(a.Ticket, end)
		_, err := f.setStatus(a, a.Ticket, tickets.StatusOpen)
		require.ErrorIs(t, err, tickets.ErrUserOnly)
		_, err = f.setStatus(a, a.Ticket, end)
		require.NoError(t, err, "a retried %s is no move", end)
		assert.Equal(t, end, f.get(a.Ticket).Status)

		reopened, err := f.setStatus(user, a.Ticket, tickets.StatusOpen)
		require.NoError(t, err)
		assert.Equal(t, tickets.StatusOpen, reopened.Status)
	}
}

// Blockers gate the work, not the refinement: no way into in_progress is
// open while one is.
func testStartingWaitsOnBlockers(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	work, blocker := f.ticket("Work"), f.ticket("Blocker")
	f.blockedBy(work.ID, blocker.ID)

	_, err := f.setStatus(user, work.ID, tickets.StatusInProgress)
	require.ErrorIs(t, err, tickets.ErrBlocked)
	assert.Equal(t, tickets.StatusOpen, f.get(work.ID).Status)
	f.reach(work.ID, tickets.StatusDiscussion)
	_, err = f.setStatus(user, work.ID, tickets.StatusInProgress)
	require.ErrorIs(t, err, tickets.ErrBlocked, "nor by way of a discussion")
	_, err = f.setStatus(user, work.ID, tickets.StatusPreparing)
	require.NoError(t, err, "refining a blocked ticket is fine")
	f.reach(work.ID, tickets.StatusOpen)

	f.reach(blocker.ID, tickets.StatusDone)
	started, err := f.setStatus(user, work.ID, tickets.StatusInProgress)
	require.NoError(t, err, "a done blocker holds nothing up")
	assert.Equal(t, tickets.StatusInProgress, started.Status)

	// Blocked mid-work, it stays in progress; once it leaves, it comes
	// back only when the blocker is done.
	later := f.ticket("Later")
	change, err := f.sys.AddBlocker(f.ctx, user, work.ID, later.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StatusInProgress, change.Ticket.Status)
	assert.Equal(t, []string{"Later"}, titles(change.Ticket.BlockedBy))
	_, err = f.sys.Update(f.ctx, user, work.ID, &tickets.TicketChange{
		Status: ptr(tickets.StatusInProgress), Body: ptr("still going"),
	})
	require.NoError(t, err, "restating in_progress, with an edit, is no move into it")
	_, err = f.setStatus(user, work.ID, tickets.StatusDiscussion)
	require.NoError(t, err)
	_, err = f.setStatus(user, work.ID, tickets.StatusInProgress)
	require.ErrorIs(t, err, tickets.ErrBlocked)
	f.reach(later.ID, tickets.StatusDone)
	_, err = f.setStatus(user, work.ID, tickets.StatusInProgress)
	require.NoError(t, err)
}

func titles(refs []tickets.TicketRef) []string {
	out := []string{}
	for _, r := range refs {
		out = append(out, r.Title)
	}
	return out
}

// Writers who each read the ticket open and move it on from there are
// racing for the one move that finds it open: the check and the write are
// one step, so exactly one wins and the rest are told the status changed.
func testIfStatusRace(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	work := f.ticket("race")
	open := tickets.StatusOpen
	targets := []tickets.Status{tickets.StatusInProgress, tickets.StatusDiscussion, tickets.StatusPreparing, tickets.StatusCancelled}
	type result struct {
		writer int
		to     tickets.Status
		err    error
	}
	start := make(chan struct{})
	results := make(chan result, len(targets))
	var wg sync.WaitGroup
	for i, to := range targets {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := f.sys.Update(f.ctx, user, work.ID, &tickets.TicketChange{Status: &to, IfStatus: &open})
			results <- result{i, to, err}
		}()
	}
	close(start)
	wg.Wait()
	close(results)

	winner, movedTo := -1, tickets.Status("")
	for r := range results {
		if r.err == nil {
			require.Equal(t, -1, winner, "more than one writer won")
			winner, movedTo = r.writer, r.to
			continue
		}
		require.ErrorIs(t, r.err, tickets.ErrStatusChanged, "writer %d", r.writer)
	}
	require.NotEqual(t, -1, winner, "no writer won")
	assert.Equal(t, movedTo, f.get(work.ID).Status, "the ticket is where the winner moved it")
}

// A change is one write: when any part of it is refused none of it lands,
// and the comment it carried is not posted.
func testPartialRefusalIsAtomic(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	why := "never posted"
	cases := map[string]struct {
		by     func(*fixture) (ident.Principal, ident.TicketID)
		change *tickets.TicketChange
		err    error
	}{
		"a title with a move the table lacks": {
			by: func(f *fixture) (ident.Principal, ident.TicketID) { return user, f.ticket("t").ID },
			change: &tickets.TicketChange{Title: ptr("renamed"), Body: ptr("rewritten"),
				Status: ptr(tickets.StatusDone), Comment: &why},
			err: tickets.ErrInvalidTransition,
		},
		"an urgent mark with a blank title": {
			by: func(f *fixture) (ident.Principal, ident.TicketID) { return user, f.ticket("t").ID },
			change: &tickets.TicketChange{Title: ptr(" "), Urgent: &tickets.UrgentChange{Urgent: true, Reason: "burning"},
				Comment: &why},
			err: tickets.ErrInvalid,
		},
		"an agent's edit with an auto-merge grant": {
			by: func(f *fixture) (ident.Principal, ident.TicketID) {
				a := f.agent("grabby")
				return a, a.Ticket
			},
			change: &tickets.TicketChange{Title: ptr("renamed"), AutoMerge: ptr(true), Comment: &why},
			err:    tickets.ErrAutoMergeUserOnly,
		},
		"a repo list with a blank repo": {
			by: func(f *fixture) (ident.Principal, ident.TicketID) { return user, f.ticket("t").ID },
			change: &tickets.TicketChange{Repos: &[]string{"r1", " "}, Urgent: &tickets.UrgentChange{Urgent: true, Reason: "burning"},
				Comment: &why},
			err: tickets.ErrInvalid,
		},
	}
	for name, tc := range cases {
		by, id := tc.by(f)
		before := f.get(id)
		_, err := f.sys.Update(f.ctx, by, id, tc.change)
		require.ErrorIs(t, err, tc.err, name)
		assert.Equal(t, before, f.get(id), "%s: nothing of it landed", name)
	}
}

// Marking a ticket urgent for a reason leaves the reason as a comment, so
// the thread says why; once per reason, not again for a write that leaves
// it as it was, and not when the mark is cleared.
func testUrgentReasonComment(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	work := f.ticket("urgent reasons")
	update := func(change *tickets.TicketChange) []tickets.Comment {
		t.Helper()
		_, err := f.sys.Update(f.ctx, user, work.ID, change)
		require.NoError(t, err)
		return f.comments(work.ID)
	}
	mark := func(reason, title string) *tickets.TicketChange {
		return &tickets.TicketChange{Title: &title, Urgent: &tickets.UrgentChange{Urgent: true, Reason: reason}}
	}

	assert.Empty(t, update(mark("", "no reason")), "no reason, no comment")

	cs := update(mark("prod is down", "first"))
	require.Len(t, cs, 1)
	assert.Contains(t, cs[0].Body, "prod is down")
	assert.Equal(t, user, cs[0].Author)

	assert.Len(t, update(mark("prod is down", "same reason, another edit")), 1, "the same reason says nothing new")

	cs = update(mark("customer is waiting", "second"))
	require.Len(t, cs, 2, "a new reason is new news")
	assert.Contains(t, cs[1].Body, "customer is waiting")

	cleared := "cleared"
	assert.Len(t, update(&tickets.TicketChange{Title: &cleared, Urgent: &tickets.UrgentChange{}}), 2, "clearing says nothing")

	cs = update(mark("customer is waiting", "again"))
	require.Len(t, cs, 3, "marking it urgent again is news, whatever the reason was before")
	assert.Contains(t, cs[2].Body, "customer is waiting")
}
