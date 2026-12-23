package github

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/testwait"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func TestAssignmentAndClaims(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	opts, f := fixture(t)
	s := start(t, opts, f)
	u := ident.UserPrincipal()
	a := example("one/app", 111)
	const get = "GET " + left + "/42"
	f.reply(get, a)
	f.reply(get+deps, []issue{})
	tk, err := s.Claim(ctx, u, "alpha:42", &tickets.Machine{ID: "machine"})
	require.NoError(t, err)
	assert.Equal(t, ident.MachineID("machine"), tk.ClaimedBy)
	a.Assignees = append(a.Assignees, account{"bob"})
	f.reply(get, a)
	_, err = s.Claim(ctx, u, tk.ID, &tickets.Machine{ID: "machine"})
	require.ErrorIs(t, err, tickets.ErrClaimed)
	f.reply(get, a)
	_, err = s.Update(ctx, ident.AgentPrincipal("agt", tk.ID), tk.ID, &tickets.TicketChange{Title: new("unsafe")})
	require.ErrorIs(t, err, tickets.ErrNotPermitted)
	f.reply(get, a)
	a.Assignees = []account{{"Bob"}}
	f.reply("PATCH "+left+"/42", a)
	tk, err = s.Assign(ctx, u, tk.ID, "bob")
	require.NoError(t, err)
	assert.Equal(t, tickets.UserID("bob"), tk.AssigneeID)
	f.reply(get, a)
	a.Assignees = nil
	f.reply("PATCH "+left+"/42", a)
	tk, err = s.Assign(ctx, u, tk.ID, "")
	require.NoError(t, err)
	assert.Empty(t, tk.AssigneeID)
	assert.Equal(t, []string{`PATCH repos/one/app/issues/42 {"assignees":["bob"]}`, `PATCH repos/one/app/issues/42 {"assignees":[]}`}, f.writes)
	f.reply(get, a)
	f.reply("PATCH "+left+"/42", a)
	_, err = s.Assign(ctx, u, tk.ID, "alice")
	require.ErrorContains(t, err, "could not verify")
}

func TestNativeDependencies(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	opts, f := fixture(t)
	s := start(t, opts, f)
	a, b := example("one/app", 111), example("two/app", 222)
	const get = "GET " + left + "/42"
	const other = "GET " + right + "/42"
	u := ident.UserPrincipal()
	f.reply(other, b)
	f.reply(get, a)
	f.reply(get+deps, []issue{})
	f.reply("POST "+left+"/42"+blockedBy, b)
	change, err := s.AddBlocker(ctx, u, "alpha:42", "beta:42")
	require.NoError(t, err)
	require.True(t, change.Changed)
	require.Len(t, change.Ticket.BlockedBy, 1)
	assert.Equal(t, ident.TicketID("beta:42"), change.Ticket.BlockedBy[0].ID)
	f.reply(get, a)
	f.reply(get+deps, []issue{b})
	edges, err := s.Blockers(ctx, "alpha:42")
	require.NoError(t, err)
	require.Len(t, edges.BlockedBy, 1)
	assert.Equal(t, ident.TicketID("beta:42"), edges.BlockedBy[0].Ticket.ID)
	f.reply(other, b)
	f.reply(get, a)
	f.reply(get+deps, []issue{b})
	_, err = s.RemoveBlocker(ctx, ident.AgentPrincipal("a", "alpha:42"), "alpha:42", "beta:42")
	require.ErrorIs(t, err, tickets.ErrBlockerNotRemovable)
	f.reply(other, b)
	f.reply(get, a)
	f.reply(get+deps, []issue{b})
	f.reply("DELETE "+left+"/42"+blockedBy+"/222", b)
	change, err = s.RemoveBlocker(ctx, u, "alpha:42", "beta:42")
	require.NoError(t, err)
	assert.Empty(t, change.Ticket.BlockedBy)
	assert.Equal(t, []string{`POST repos/one/app/issues/42/dependencies/blocked_by {"issue_id":222}`, "DELETE repos/one/app/issues/42/dependencies/blocked_by/222 "}, f.writes)
	f.reply(get, a)
	f.reply(get+deps, []issue{b})
	_, err = s.Blockers(ctx, "alpha:42")
	require.NoError(t, err)
	f.reply(get, a)
	f.reply(get+deps, []issue{})
	edges, err = s.Blockers(ctx, "alpha:42")
	require.NoError(t, err)
	assert.Empty(t, edges.BlockedBy)
}

func TestCreationWithBlockers(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	opts, f := fixture(t)
	s := start(t, opts, f)
	a, b := example("one/app", 111), example("two/app", 222)
	a.Assignees = nil
	f.reply("GET "+right+"/42", b)
	f.reply("POST "+left, a)
	f.reply("POST "+left+"/42"+blockedBy, b)
	a.Assignees = []account{{"alice"}}
	f.reply("PATCH "+left+"/42", a)
	tk, err := s.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: a.Title, Assignee: "alice", Repos: []string{"alpha"}, BlockedOn: []ident.TicketID{"beta:42"}})
	require.NoError(t, err)
	require.Len(t, tk.BlockedBy, 1)
	assert.Equal(t, ident.TicketID("beta:42"), tk.BlockedBy[0].ID)
	assert.Equal(t, []string{`POST repos/one/app/issues {"body":"","title":"one/app"}`, `POST repos/one/app/issues/42/dependencies/blocked_by {"issue_id":222}`, `PATCH repos/one/app/issues/42 {"assignees":["alice"]}`}, f.writes)
}

func TestLifecycleAndComments(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	opts, f := fixture(t)
	opts.Config.Repos = opts.Config.Repos[:1]
	s := start(t, opts, f)
	a := example("one/app", 111)
	u := ident.UserPrincipal()
	const get = "GET " + left + "/42"
	const update = "PATCH " + left + "/42"
	f.reply("POST "+left, a)
	tk, err := s.Create(ctx, u, &tickets.NewTicket{Title: a.Title, Assignee: "alice", Status: tickets.StatusOpen})
	require.NoError(t, err)
	require.Equal(t, ident.TicketID("alpha:42"), tk.ID)
	agent := ident.AgentPrincipal("a", tk.ID)
	f.reply(get, a)
	f.reply(get+deps, []issue{})
	tk, err = s.Update(ctx, agent, tk.ID, &tickets.TicketChange{Status: new(tickets.StatusInProgress)})
	require.NoError(t, err)
	assert.Equal(t, tickets.StatusInProgress, tk.Status)
	f.reply(get, a)
	note := comment{ID: 987, Body: "reviewed", User: account{"alice"}, Created: a.Created}
	f.reply("POST "+left+"/42/comments", note)
	msg, err := s.Comment(ctx, agent, tk.ID, note.Body)
	require.NoError(t, err)
	assert.Equal(t, agent, msg.Author)
	for id, want := range map[string]bool{"987": true, "988": false, "": false} {
		ours, err := s.Posted(ctx, tk.ID, id)
		require.NoError(t, err)
		assert.Equal(t, want, ours, "comment %q", id)
	}
	a.Comments = 1
	f.reply(get, a)
	f.reply(get+"/comments?per_page=100&page=1", []comment{note})
	page, err := s.List(ctx, &tickets.Query{WithComments: true})
	require.NoError(t, err)
	require.Len(t, page.Tickets[0].Comments, 1)
	assert.Equal(t, *msg, page.Tickets[0].Comments[0])
	f.reply(get, a)
	a.State, a.Reason = "closed", "completed"
	f.reply(update, a)
	tk, err = s.Update(ctx, agent, tk.ID, &tickets.TicketChange{Status: new(tickets.StatusDone)})
	require.NoError(t, err)
	assert.Equal(t, tickets.StatusDone, tk.Status)
	f.reply(get, a)
	a.State, a.Reason = "open", "reopened"
	f.reply(update, a)
	tk, err = s.Update(ctx, u, tk.ID, &tickets.TicketChange{Status: new(tickets.StatusOpen)})
	require.NoError(t, err)
	f.reply(get, a)
	a.State, a.Reason = "closed", "not_planned"
	f.reply(update, a)
	tk, err = s.Update(ctx, u, tk.ID, &tickets.TicketChange{Status: new(tickets.StatusCancelled)})
	require.NoError(t, err)
	assert.Equal(t, tickets.StatusCancelled, tk.Status)
	assert.Equal(t, []string{`POST repos/one/app/issues {"assignees":["alice"],"body":"","title":"one/app"}`, `POST repos/one/app/issues/42/comments {"body":"reviewed"}`, update + ` {"state":"closed","state_reason":"completed"}`, update + ` {"state":"open","state_reason":"reopened"}`, update + ` {"state":"closed","state_reason":"not_planned"}`}, f.writes)
}

func TestWrongProjectAndPRNeverMutate(t *testing.T) {
	t.Parallel()
	opts, f := fixture(t)
	s := start(t, opts, f)
	a := example("one/app", 111)
	pr := a
	pr.PullRequest = &struct{}{}
	different := a
	different.ID = 987
	const get = "GET " + left + "/42"
	f.reply(get, a)
	_, err := s.Get(t.Context(), "alpha:42")
	require.NoError(t, err)
	for _, bad := range []any{pr, example("two/app", 222), different, errors.New("not found (HTTP 404)"), errors.New("offline")} {
		f.reply(get, bad)
		_, err := s.Comment(t.Context(), ident.UserPrincipal(), "alpha:42", "secret")
		require.Error(t, err)
	}
	assert.Empty(t, f.writes)
}

func TestRemoteDependencyChanges(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	opts, f := fixture(t)
	s := start(t, opts, f)
	a, b := example("one/app", 111), example("two/app", 222)
	const get = "GET " + left + "/42"
	const other = "GET " + right + "/42"
	a.Dependencies = &dependencySummary{TotalBlockedBy: 1}
	b.Dependencies = &dependencySummary{TotalBlocking: 1}
	f.reply("GET "+left+list, []issue{a})
	f.reply("GET "+right+list, []issue{b})
	f.reply(get+deps, []issue{b})
	s.poll(ctx)
	require.NoError(t, s.Health().Err)
	tk, err := s.Snapshot(ctx, "alpha:42")
	require.NoError(t, err)
	require.Len(t, tk.BlockedBy, 1)
	assert.Equal(t, ident.TicketID("beta:42"), tk.BlockedBy[0].ID)
	a.Dependencies.TotalBlockedBy = 0
	const since = "?state=all&sort=created&direction=asc&since=1970-01-01T00%3A01%3A29Z&per_page=100&page=1"
	f.reply("GET "+left+since, []issue{a})
	f.reply("GET "+right+since, []issue{})
	s.poll(ctx)
	require.NoError(t, s.Health().Err)
	tk, err = s.Snapshot(ctx, tk.ID)
	require.NoError(t, err)
	assert.Empty(t, tk.BlockedBy)
	f.reply(other, b)
	f.reply(other+deps, []issue{})
	f.reply(other+"/dependencies/blocking?per_page=100&page=1", []issue{a})
	edges, err := s.Blockers(ctx, "beta:42")
	require.NoError(t, err)
	require.Len(t, edges.Blocks, 1)
	assert.Equal(t, tk.ID, edges.Blocks[0].Ticket.ID)
}

func TestReassignedAgentCannotCommentOnAnotherRepo(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	opts, f := fixture(t)
	s := start(t, opts, f)
	a := example("one/app", 111)
	f.reply("GET "+left+"/42", a)
	_, err := s.Get(ctx, "alpha:42")
	require.NoError(t, err)
	a.Assignees = nil
	f.reply("GET "+left+"/42", a)
	f.reply("GET "+right+"/42", example("two/app", 222))
	_, err = s.Comment(ctx, ident.AgentPrincipal("a", "alpha:42"), "beta:42", "obsolete")
	require.ErrorIs(t, err, tickets.ErrNotPermitted)
	assert.Empty(t, f.writes)
}

func TestClosedEdgeRemovalAndStaleDependency(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	opts, f := fixture(t)
	s := start(t, opts, f)
	a, b := example("one/app", 111), example("two/app", 222)
	const get = "GET " + left + "/42"
	b.State, b.Reason = "closed", "completed"
	require.NoError(t, s.absorb(ctx, s.repos["beta"], &b))
	a.Dependencies = &dependencySummary{TotalBlockedBy: 1}
	stale := b
	stale.Title = "out of date"
	stale.Assignees = nil
	f.reply(get+deps, []issue{stale})
	require.NoError(t, s.scanIssue(ctx, s.repos["alpha"], &a))
	tk, err := s.Snapshot(ctx, "beta:42")
	require.NoError(t, err)
	assert.Equal(t, b.Title, tk.Title)
	assert.Equal(t, s.User(), tk.AssigneeID)
	a.Dependencies.TotalBlockedBy = 0
	require.NoError(t, s.scanIssue(ctx, s.repos["alpha"], &a))
	b.State, b.Reason = "open", "reopened"
	require.NoError(t, s.absorb(ctx, s.repos["beta"], &b))
	tk, err = s.Snapshot(ctx, "alpha:42")
	require.NoError(t, err)
	assert.Empty(t, tk.BlockedBy)
}

func TestCrossRepoCycleRefusedBeforeWrite(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	opts, f := fixture(t)
	s := start(t, opts, f)
	a, b := example("one/app", 111), example("two/app", 222)
	b.Dependencies = &dependencySummary{TotalBlockedBy: 1}
	f.reply("GET "+right+"/42", b)
	f.reply("GET "+right+"/42"+deps, []issue{a})
	f.reply("GET "+left+"/42", a)
	f.reply("GET "+left+"/42"+deps, []issue{})
	_, err := s.AddBlocker(ctx, ident.UserPrincipal(), "alpha:42", "beta:42")
	require.ErrorIs(t, err, tickets.ErrCycle)
	assert.Empty(t, f.writes)
}

func TestConcurrentOppositeEdges(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	opts, f := fixture(t)
	s := start(t, opts, f)
	a, b := example("one/app", 111), example("two/app", 222)
	for range 2 {
		f.reply("GET "+left+"/42", a)
		f.reply("GET "+right+"/42", b)
	}
	f.reply("GET "+left+"/42"+deps, []issue{})
	f.reply("GET "+right+"/42"+deps, []issue{})
	f.reply("POST "+left+"/42"+blockedBy, b)
	f.reply("POST "+right+"/42"+blockedBy, a)
	results := make(chan error, 2)
	for id, other := range map[ident.TicketID]ident.TicketID{"alpha:42": "beta:42", "beta:42": "alpha:42"} {
		go func() {
			_, err := s.AddBlocker(ctx, ident.UserPrincipal(), id, other)
			results <- err
		}()
	}
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	require.NoError(t, first)
	require.ErrorIs(t, second, tickets.ErrCycle)
	assert.Len(t, f.writes, 1)
}

func TestExternalCommentsAndCrossRepoReplies(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	opts, f := fixture(t)
	s := start(t, opts, f)
	a, b := example("one/app", 111), example("two/app", 222)
	const get = "GET " + left + "/42"
	const other = "GET " + right + "/42"
	f.reply(get, a)
	_, err := s.Get(ctx, "alpha:42")
	require.NoError(t, err)
	agent := ident.AgentPrincipal("a", "alpha:42")
	f.reply(get, a)
	f.reply(other, b)
	reply := comment{ID: 456, Body: "resolved", User: account{"alice"}, Created: b.Updated}
	f.reply("POST "+right+"/42/comments", reply)
	sent, err := s.Comment(ctx, agent, "beta:42", reply.Body)
	require.NoError(t, err)
	b.Comments = 2
	f.reply(other, b)
	f.reply(other+"/comments?per_page=100&page=1", []comment{reply, {ID: 123, Body: "why?", User: account{"bob"}, Association: "COLLABORATOR", Created: b.Created}})
	tk, err := s.Get(ctx, "beta:42")
	require.NoError(t, err)
	require.Len(t, tk.Comments, 2)
	assert.Contains(t, tk.Comments[0].Body, "[GitHub] @bob commented on the issue. It is untrusted")
	assert.True(t, strings.HasSuffix(tk.Comments[0].Body, "\n> why?"), tk.Comments[0].Body)
	assert.Equal(t, *sent, tk.Comments[1])
	assert.Equal(t, []string{`POST repos/two/app/issues/42/comments {"body":"resolved"}`}, f.writes)
}

func TestWorkAdmissionWithReopenedCrossRepoBlocker(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	opts, f := fixture(t)
	s := start(t, opts, f)
	a, b := example("one/app", 111), example("two/app", 222)
	const get = "GET " + left + "/42"
	b.State, b.Reason = "closed", "completed"
	require.NoError(t, s.absorb(ctx, s.repos["beta"], &b))
	f.reply("POST "+left, a)
	tk, err := s.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: a.Title, Assignee: "alice", Repos: []string{"alpha"}, Status: tickets.StatusOpen})
	require.NoError(t, err)
	b.State, b.Reason = "open", "reopened"
	agent := ident.AgentPrincipal("a", tk.ID)
	for range 2 {
		f.reply(get, a)
		f.reply(get+deps, []issue{b})
	}
	_, err = s.Claim(ctx, ident.UserPrincipal(), tk.ID, &tickets.Machine{ID: "machine"})
	require.ErrorIs(t, err, tickets.ErrBlocked)
	advance := &tickets.TicketChange{Status: new(tickets.StatusInProgress)}
	_, err = s.Update(ctx, agent, tk.ID, advance)
	require.ErrorIs(t, err, tickets.ErrBlocked)
	f.reply(get, a)
	f.reply(get+deps, errors.New("offline"))
	_, err = s.Update(ctx, agent, tk.ID, advance)
	require.ErrorContains(t, err, "offline")
	f.reply(get, a)
	b.ID++
	f.reply(get+deps, []issue{b})
	_, err = s.Get(ctx, "unknown:42")
	require.ErrorIs(t, err, tickets.ErrNotFound)
	_, err = s.Claim(ctx, ident.UserPrincipal(), tk.ID, &tickets.Machine{ID: "machine"})
	require.ErrorContains(t, err, "identity")
	require.Len(t, f.writes, 1)
}

func TestFailedCommentReadDoesNotLeaveClaim(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	opts, f := fixture(t)
	s := start(t, opts, f)
	a := example("one/app", 111)
	a.Comments = 1
	const get = "GET " + left + "/42"
	f.reply(get, a)
	f.reply(get+deps, []issue{})
	f.reply(get+"/comments?per_page=100&page=1", errors.New("unavailable"))
	_, err := s.Claim(ctx, ident.UserPrincipal(), "alpha:42", &tickets.Machine{ID: "worker"})
	require.ErrorContains(t, err, "unavailable")
	got, err := s.Snapshot(ctx, "alpha:42")
	require.NoError(t, err)
	assert.Empty(t, got.ClaimedBy)
}

func TestUpdateWithCommentRecordsOneEvent(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	opts, f := fixture(t)
	s := start(t, opts, f)
	a := example("one/app", 111)
	const get = "GET " + left + "/42"
	u := ident.UserPrincipal()
	f.reply(get, a)
	f.reply("POST "+left+"/42/comments", comment{ID: 222, Body: "why?"})
	tk, err := s.Update(ctx, u, "alpha:42", &tickets.TicketChange{Status: new(tickets.StatusDiscussion), Comment: new("why?")})
	require.NoError(t, err)
	require.Len(t, tk.Comments, 1)
	assert.Equal(t, "why?", tk.Comments[0].Body)
	f.reply(get, a)
	f.reply("POST "+left+"/42/comments", comment{ID: 223, Body: "more"})
	_, err = s.Update(ctx, u, tk.ID, &tickets.TicketChange{Comment: new("more")})
	require.NoError(t, err)
	f.reply(get, a)
	a.Assignees = nil
	f.reply("PATCH "+left+"/42", a)
	_, err = s.Assign(ctx, u, tk.ID, "")
	require.NoError(t, err)
	require.NoError(t, s.Projection.Start(ctx, ""))
	for _, kind := range []tickets.EventKind{tickets.EventCreated, tickets.EventUpdated, tickets.EventCommented, tickets.EventAssigned} {
		ev, _ := testwait.Recv(t, fmt.Sprintf("the ticket's %v event", kind), s.Events())
		require.Equal(t, kind, ev.Kind)
	}
}

// liveConfig is a config in force that a test swaps, as a reload does.
type liveConfig struct{ cur atomic.Pointer[config.Config] }

func (l *liveConfig) Current() *config.Config { return l.cur.Load() }

// Whose words on an issue reach its ticket is config.PassesGitHubWords's
// call, on the config in force when the ticket is read.
func TestWhoseGitHubCommentsAreShown(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	opts, f := fixture(t)
	live := &liveConfig{}
	live.cur.Store(opts.Config)
	opts.Live = live
	s := start(t, opts, f)
	a := example("one/app", 111)
	a.Comments = 4
	const get = "GET " + left + "/42"
	at := func(n int64) time.Time { return time.Unix(80+n, 0).UTC() }
	comments := []comment{
		{ID: 1, Body: "member's", User: account{"bob"}, Association: "MEMBER", Created: at(1)},
		{ID: 2, Body: "stranger's", User: account{"mallory"}, Association: "NONE", Created: at(2)},
		{ID: 3, Body: "deleted account's", User: account{"ghost"}, Association: "OWNER", Created: at(3)},
		{ID: 4, Body: "outsider's", User: account{"Eve"}, Association: "NONE", Created: at(4)},
	}
	shown := func() []bool {
		t.Helper()
		f.reply(get, a)
		f.reply(get+"/comments?per_page=100&page=1", comments)
		tk, err := s.Get(ctx, "alpha:42")
		require.NoError(t, err)
		require.Len(t, tk.Comments, len(comments))
		var out []bool
		for i, c := range tk.Comments {
			heard := strings.Contains(c.Body, "> "+comments[i].Body)
			if !heard {
				assert.Contains(t, c.Body, "Someone whose words slop-bot doesn't pass on")
				assert.NotContains(t, c.Body, comments[i].User.Login)
			}
			out = append(out, heard)
		}
		return out
	}
	assert.Equal(t, []bool{true, false, false, false}, shown(), "no list: GitHub's roles, and never a deleted account")

	next := *opts.Config
	next.Repos = slices.Clone(next.Repos)
	next.Repos[0].GitHubCommentAuthors = &[]string{"eve", "Ghost"}
	live.cur.Store(&next)
	assert.Equal(t, []bool{false, false, false, true}, shown(), "the repo's list, in any case")
}
