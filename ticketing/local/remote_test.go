package local_test

import (
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/local"
	"github.com/lowaa/slop-factory/ticketing/sqlitex/sqlitextest"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func projection(t *testing.T) *local.Projection {
	t.Helper()
	p, err := local.OpenProjection(t.Context(), &local.Options{Path: filepath.Join(t.TempDir(), "remote.db"), Clock: clock.NewFake(t0), Logger: slog.New(slog.DiscardHandler)})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, p.Close()) })
	require.NoError(t, p.BindSources(t.Context(), "alice", map[string]string{"repo": "example/repo"}))
	return p
}

func TestProjectionImportIsAtomic(t *testing.T) {
	t.Parallel()
	p := projection(t)
	ctx := t.Context()
	by := ident.UserPrincipal()
	link := local.Link{ExternalID: "repo:13", Source: "example/repo", RemoteKey: "17"}
	nt := &tickets.NewTicket{Title: "one", Repos: []string{"repo"}}
	_, err := p.Import(ctx, by, &tickets.NewTicket{}, link)
	require.ErrorIs(t, err, tickets.ErrInvalid)
	_, err = p.Import(ctx, ident.AgentPrincipal("a", "repo:404"), nt, link)
	require.ErrorIs(t, err, tickets.ErrInvalidPrincipal)
	original, err := p.Import(ctx, by, nt, link)
	require.NoError(t, err)
	link.ExternalID = "repo:22"
	_, err = p.Import(ctx, by, nt, link)
	require.ErrorContains(t, err, "UNIQUE")
	_, ok := p.Link(link.ExternalID)
	assert.False(t, ok)
	page, err := p.List(ctx, nil)
	require.NoError(t, err)
	require.Len(t, page.Tickets, 1)
	assert.Equal(t, original.ID, page.Tickets[0].ID)
	require.ErrorIs(t, p.NoteComment(ctx, by, "1", "c"), tickets.ErrNotFound)
	require.ErrorIs(t, p.NoteComment(ctx, ident.AgentPrincipal("a", "repo:404"), original.ID, "c"), tickets.ErrInvalidPrincipal)
	require.ErrorIs(t, p.Reconcile(ctx, &local.Snapshot{ID: "repo:404"}), tickets.ErrNotFound)
}

func TestProjectionImportKeepsTheWorkflowRow(t *testing.T) {
	t.Parallel()
	p := projection(t)
	ctx := t.Context()
	by := ident.UserPrincipal()
	tk, err := p.Import(ctx, by, &tickets.NewTicket{
		Title: "workflow", Status: tickets.StatusOpen,
		Workflow: &tickets.Workflow{Stage: tickets.StageLeadIntake,
			Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic, Lead: "lead"}},
	}, local.Link{ExternalID: "repo:33", Source: "example/repo", RemoteKey: "33"})
	require.NoError(t, err)
	wf, err := p.GetWorkflow(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StageLeadIntake, wf.Stage)
	assert.Equal(t, tickets.WorkflowEpic, wf.Ctx.Kind)
}

func TestFailedRemoteReconciliationRollsBack(t *testing.T) {
	t.Parallel()
	for _, table := range []string{"events", "tickets", "remote_sources"} {
		t.Run(table, func(t *testing.T) {
			t.Parallel()
			p := projection(t)
			ctx := t.Context()
			tk, err := p.Import(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "before", Assignee: "alice"}, local.Link{ExternalID: "repo:12", Source: "example/repo", RemoteKey: "42"})
			require.NoError(t, err)
			switch table {
			case "events":
				require.NoError(t, sqlitextest.Exec(t, p.DB(), `CREATE TRIGGER stop BEFORE INSERT ON events WHEN NEW.kind = 'assigned' BEGIN SELECT RAISE(ABORT,'offline'); END`))
			case "tickets":
				require.NoError(t, sqlitextest.Exec(t, p.DB(), `CREATE TRIGGER stop BEFORE UPDATE ON tickets BEGIN SELECT RAISE(ABORT,'offline'); END`))
			case "remote_sources":
				require.NoError(t, sqlitextest.Exec(t, p.DB(), "DROP TABLE remote_sources"))
				require.Error(t, p.BindSources(ctx, "alice", map[string]string{"next": "example/next"}))
				return
			}
			err = p.Reconcile(ctx, &local.Snapshot{ID: tk.ID, Title: "after", Assignee: "bob"})
			require.ErrorContains(t, err, "offline")
			got, err := p.Get(ctx, tk.ID)
			require.NoError(t, err)
			assert.Equal(t, tk, got)
		})
	}
}

// Someone assigned on the issue has taken the ticket, as Assign has it.
func TestAnIssueAssignedElsewhereIsNoLongerPutOff(t *testing.T) {
	t.Parallel()
	p := projection(t)
	ctx := t.Context()
	u := ident.UserPrincipal()
	_, err := p.Import(ctx, u, &tickets.NewTicket{Title: "t"}, local.Link{ExternalID: "repo:1", Source: "example/repo", RemoteKey: "1"})
	require.NoError(t, err)
	filed, err := p.Import(ctx, ident.AgentPrincipal("a", "repo:1"), &tickets.NewTicket{Title: "f"}, local.Link{ExternalID: "repo:2", Source: "example/repo", RemoteKey: "2"})
	require.NoError(t, err)
	_, err = p.Update(ctx, u, filed.ID, &tickets.TicketChange{PutOff: &tickets.PutOffChange{PutOff: true, Reason: "later"}})
	require.NoError(t, err)

	require.NoError(t, p.Reconcile(ctx, &local.Snapshot{ID: filed.ID, Title: "renamed"}))
	got, err := p.Get(ctx, filed.ID)
	require.NoError(t, err)
	assert.True(t, got.PutOff, "an edit there leaves it")
	require.NoError(t, p.Reconcile(ctx, &local.Snapshot{ID: filed.ID, Title: "renamed", Assignee: "alice"}))
	got, err = p.Get(ctx, filed.ID)
	require.NoError(t, err)
	assert.False(t, got.PutOff)
	assert.Empty(t, got.PutOffReason)
}

func TestRemoteMetadataIsScopedToItsIssue(t *testing.T) {
	t.Parallel()
	p := projection(t)
	ctx := t.Context()
	u := ident.UserPrincipal()
	for _, id := range []ident.TicketID{"repo:1", "repo:2"} {
		_, err := p.Import(ctx, u, &tickets.NewTicket{Title: "scope"}, local.Link{ExternalID: id, Source: "example/repo", RemoteKey: string(id)})
		require.NoError(t, err)
	}
	agent := ident.AgentPrincipal("a", "repo:1")
	require.NoError(t, p.NoteComment(ctx, agent, "repo:2", "c"))
	require.Error(t, p.NoteComment(ctx, u, "repo:2", "c"))
	authors, err := p.CommentAuthors(ctx, "repo:2")
	require.NoError(t, err)
	assert.Equal(t, agent, authors["c"])
	authors, err = p.CommentAuthors(ctx, "repo:1")
	require.NoError(t, err)
	assert.Empty(t, authors)
	_, err = p.CommentAuthors(ctx, "1")
	require.ErrorIs(t, err, tickets.ErrNotFound)
	require.ErrorIs(t, p.CheckCycle(ctx, "1", "repo:2"), tickets.ErrNotFound)
	require.ErrorIs(t, p.CheckCycle(ctx, "repo:1", "2"), tickets.ErrNotFound)
	require.NoError(t, p.CheckCycle(ctx, "repo:1", "repo:2"))
	require.NoError(t, sqlitextest.Exec(t, p.DB(), "DROP TABLE remote_comments"))
	_, err = p.CommentAuthors(ctx, "repo:2")
	require.ErrorContains(t, err, "remote_comments")
}

func TestRemoteEditRollsBackWithCommentAttribution(t *testing.T) {
	t.Parallel()
	p := projection(t)
	ctx := t.Context()
	user := ident.UserPrincipal()
	tk, err := p.Import(ctx, user, &tickets.NewTicket{Title: "before"}, local.Link{ExternalID: "repo:1", Source: "example/repo", RemoteKey: "42"})
	require.NoError(t, err)
	posted := &tickets.Comment{Ticket: tk.ID, Author: user, ID: "github:17", Body: "why?"}
	require.NoError(t, p.NoteComment(ctx, user, tk.ID, posted.ID))
	_, err = p.UpdateWithComment(ctx, &tickets.TicketChange{Title: new("after"), Comment: &posted.Body}, posted)
	require.ErrorContains(t, err, "UNIQUE")
	got, err := p.Get(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, tk, got)
}

// Issues closed in the same second come in List's order, not in the one
// they happened to be imported in.
func TestRecentlyDoneOrdersARemotesTiesAsListDoes(t *testing.T) {
	t.Parallel()
	p := projection(t)
	for _, tk := range []struct {
		key     string
		created int
	}{{"3", 1}, {"2", 1}, {"1", 2}, {"4", 0}} {
		link := local.Link{ExternalID: ident.TicketID("repo:" + tk.key), Source: "example/repo", RemoteKey: tk.key,
			CreatedAt: t0.Add(time.Duration(tk.created) * time.Hour), UpdatedAt: t0.Add(24 * time.Hour), Closed: tickets.StatusDone}
		_, err := p.Import(t.Context(), ident.UserPrincipal(), &tickets.NewTicket{Title: "x"}, link)
		require.NoError(t, err)
	}
	got, err := p.RecentlyDone(t.Context(), 3)
	require.NoError(t, err)
	page, err := p.List(t.Context(), &tickets.Query{Limit: 3})
	require.NoError(t, err)
	assert.Equal(t, page.Tickets, got)
	assert.Equal(t, ident.TicketID("repo:4"), got[0].ID)
	assert.Equal(t, ident.TicketID("repo:2"), got[1].ID)
}

func importedWith(t *testing.T, p *local.Projection, nt *tickets.NewTicket) *tickets.Ticket {
	t.Helper()
	tk, err := p.Import(t.Context(), ident.UserPrincipal(), nt, local.Link{ExternalID: "repo:1", Source: "example/repo", RemoteKey: "1"})
	require.NoError(t, err)
	return tk
}

// Each operand of the revocation decides alone: a remote edit must not leave
// a merge grant standing that the user gave to different content.
func TestRemoteEditRevokesAutoMergeOnlyWhenTheContentOrOwnerChanged(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		assignee  tickets.UserID
		snap      local.Snapshot
		autoMerge bool
	}{
		{name: "nothing changed", assignee: "alice", snap: local.Snapshot{Title: "t", Body: "b", Assignee: "alice"}, autoMerge: true},
		{name: "title only", assignee: "alice", snap: local.Snapshot{Title: "t2", Body: "b", Assignee: "alice"}},
		{name: "body only", assignee: "alice", snap: local.Snapshot{Title: "t", Body: "b2", Assignee: "alice"}},
		{name: "reassigned", assignee: "alice", snap: local.Snapshot{Title: "t", Body: "b", Assignee: "bob"}},
		{name: "unassigned", assignee: "alice", snap: local.Snapshot{Title: "t", Body: "b"}},
		{name: "assigned from nobody", snap: local.Snapshot{Title: "t", Body: "b", Assignee: "bob"}, autoMerge: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := projection(t)
			tk := importedWith(t, p, &tickets.NewTicket{Title: "t", Body: "b", Assignee: tc.assignee, AutoMerge: true})
			require.True(t, tk.AutoMerge)
			tc.snap.ID = tk.ID
			require.NoError(t, p.Reconcile(t.Context(), &tc.snap))
			got, err := p.Get(t.Context(), tk.ID)
			require.NoError(t, err)
			assert.Equal(t, tc.autoMerge, got.AutoMerge)
		})
	}
}

func TestRemoteReopenRevokesAutoMergeButStayingClosedDoesNot(t *testing.T) {
	t.Parallel()
	p := projection(t)
	ctx := t.Context()
	tk := importedWith(t, p, &tickets.NewTicket{Title: "t", Body: "b", AutoMerge: true})
	same := local.Snapshot{ID: tk.ID, Title: "t", Body: "b", Closed: tickets.StatusDone}
	require.NoError(t, p.Reconcile(ctx, &same))
	got, err := p.Get(ctx, tk.ID)
	require.NoError(t, err)
	require.Equal(t, tickets.StatusDone, got.Status)
	assert.True(t, got.AutoMerge)

	require.NoError(t, p.Reconcile(ctx, &same))
	got, err = p.Get(ctx, tk.ID)
	require.NoError(t, err)
	assert.True(t, got.AutoMerge)

	reopened := local.Snapshot{ID: tk.ID, Title: "t", Body: "b"}
	require.NoError(t, p.Reconcile(ctx, &reopened))
	got, err = p.Get(ctx, tk.ID)
	require.NoError(t, err)
	assert.False(t, got.AutoMerge)
	assert.Equal(t, tickets.StatusPreparing, got.Status)
}

// A reassignment sends the ticket back to preparing; the same assignee leaves
// its status alone.
func TestRemoteReassignmentRestartsPreparingOnly(t *testing.T) {
	t.Parallel()
	p := projection(t)
	ctx := t.Context()
	tk := importedWith(t, p, &tickets.NewTicket{Title: "t", Assignee: "alice", Status: tickets.StatusOpen})
	require.Equal(t, tickets.StatusOpen, tk.Status)

	require.NoError(t, p.Reconcile(ctx, &local.Snapshot{ID: tk.ID, Title: "t", Assignee: "alice"}))
	got, err := p.Get(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StatusOpen, got.Status)
	assert.Equal(t, tk.Version, got.Version)

	require.NoError(t, p.Reconcile(ctx, &local.Snapshot{ID: tk.ID, Title: "t", Assignee: "bob"}))
	got, err = p.Get(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StatusPreparing, got.Status)
	assert.Equal(t, tickets.UserID("bob"), got.AssigneeID)
}

// An assignee change alone is a write even when every other editable field,
// status included, already matches; an identical snapshot is not.
func TestRemoteAssigneeOnlyChangeIsStoredAndNoChangeIsNot(t *testing.T) {
	t.Parallel()
	p := projection(t)
	ctx := t.Context()
	tk := importedWith(t, p, &tickets.NewTicket{Title: "t", Assignee: "alice"})
	require.Equal(t, tickets.StatusPreparing, tk.Status)

	require.NoError(t, p.Reconcile(ctx, &local.Snapshot{ID: tk.ID, Title: "t", Assignee: "alice"}))
	got, err := p.Get(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, tk.Version, got.Version)

	require.NoError(t, p.Reconcile(ctx, &local.Snapshot{ID: tk.ID, Title: "t", Assignee: "bob"}))
	got, err = p.Get(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.UserID("bob"), got.AssigneeID)
	assert.NotEqual(t, tk.Version, got.Version)
}

func TestBindSourcesRefusesAConflictingBinding(t *testing.T) {
	t.Parallel()
	p := projection(t)
	ctx := t.Context()
	require.NoError(t, p.BindSources(ctx, "alice", map[string]string{"repo": "example/repo"}))
	require.ErrorContains(t, p.BindSources(ctx, "alice", map[string]string{"repo": "example/other"}), "conflicts")
	require.ErrorContains(t, p.BindSources(ctx, "bob", map[string]string{"repo": "example/repo"}), "conflicts")
}

func TestBindSourcesKeepsTheRepositoryOfExistingTickets(t *testing.T) {
	t.Parallel()
	p := projection(t)
	ctx := t.Context()
	importedWith(t, p, &tickets.NewTicket{Title: "t"})
	err := p.BindSources(ctx, "alice", map[string]string{"other": "example/other"})
	require.ErrorContains(t, err, "restore repository")
	require.ErrorContains(t, p.BindSources(ctx, "alice", map[string]string{"repo": "example/moved"}), "conflicts")
	require.NoError(t, p.BindSources(ctx, "alice", map[string]string{"repo": "example/repo", "other": "example/other"}))
}

func TestCheckpointsOutliveTheProcess(t *testing.T) {
	t.Parallel()
	p := projection(t)
	ctx := t.Context()
	got, err := p.Checkpoint(ctx, "example/repo")
	require.NoError(t, err)
	assert.True(t, got.IsZero(), "never scanned")
	require.NoError(t, p.SaveCheckpoint(ctx, "example/repo", t0))
	got, err = p.Checkpoint(ctx, "example/repo")
	require.NoError(t, err)
	assert.True(t, t0.Equal(got))
}

func TestCheckCycle(t *testing.T) {
	t.Parallel()
	p := projection(t)
	ctx := t.Context()
	var ids []ident.TicketID
	for _, key := range []string{"1", "2"} {
		tk, err := p.Import(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: key, Repos: []string{"repo"}},
			local.Link{ExternalID: ident.TicketID("repo:" + key), Source: "example/repo", RemoteKey: key})
		require.NoError(t, err)
		ids = append(ids, tk.ID)
	}
	_, err := p.AddBlocker(ctx, ident.UserPrincipal(), ids[0], ids[1])
	require.NoError(t, err)
	require.NoError(t, p.CheckCycle(ctx, ids[0], ids[1]))
	require.ErrorIs(t, p.CheckCycle(ctx, ids[1], ids[0]), tickets.ErrCycle)
	require.ErrorIs(t, p.CheckCycle(ctx, ids[0], ids[0]), tickets.ErrCycle)
	require.ErrorIs(t, p.CheckCycle(ctx, "repo:404", ids[0]), tickets.ErrNotFound)
	require.ErrorIs(t, p.CheckCycle(ctx, ids[0], "repo:404"), tickets.ErrNotFound)
}

func TestOpenProjectionReportsAnUnusableDatabase(t *testing.T) {
	t.Parallel()
	_, err := local.OpenProjection(t.Context(), &local.Options{Path: t.TempDir(), Clock: clock.NewFake(t0), Logger: slog.New(slog.DiscardHandler)})
	require.Error(t, err)
}

// Deleting slop-bot's copy forgets the remote name too: the next sync of
// the issue imports it afresh, under the same id, rather than reconcile a
// ticket that is gone.
func TestDeletingAProjectedTicketLetsTheIssueBeImportedAgain(t *testing.T) {
	t.Parallel()
	p := projection(t)
	tk := importedWith(t, p, &tickets.NewTicket{Title: "from the issue"})
	require.NoError(t, p.Delete(t.Context(), ident.UserPrincipal(), tk.ID, nil))
	_, ok := p.Link(tk.ID)
	assert.False(t, ok)
	_, err := p.Get(t.Context(), tk.ID)
	require.ErrorIs(t, err, tickets.ErrNotFound)

	again := importedWith(t, p, &tickets.NewTicket{Title: "from the issue"})
	assert.Equal(t, tk.ID, again.ID)
	assert.Empty(t, again.Comments, "a fresh history")

	// A refused delete keeps the link.
	require.ErrorIs(t, p.Delete(t.Context(), ident.AgentPrincipal("a-1", again.ID), again.ID, nil), tickets.ErrUserOnly)
	_, ok = p.Link(again.ID)
	assert.True(t, ok)
}

func TestOpenProjectionReportsUnreadableLinks(t *testing.T) {
	t.Parallel()
	opts := &local.Options{Path: filepath.Join(t.TempDir(), "remote.db"), Clock: clock.NewFake(t0), Logger: slog.New(slog.DiscardHandler)}
	p, err := local.OpenProjection(t.Context(), opts)
	require.NoError(t, err)
	require.NoError(t, sqlitextest.Exec(t, p.DB(), `ALTER TABLE remote_tickets RENAME TO gone`))
	require.NoError(t, p.Close())
	_, err = local.OpenProjection(t.Context(), opts)
	require.ErrorContains(t, err, "remote_tickets")
}

// A write tried first says what it would do to the graph, and does none of it.
func TestTryingACancellationLeavesNothing(t *testing.T) {
	t.Parallel()
	ctx, user := t.Context(), ident.UserPrincipal()
	replace := &tickets.DependentsDecision{Choice: tickets.DependentsReplace, ReplaceWith: "repo:3"}
	event := tickets.WorkflowCancel{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}}, Dependents: replace}
	for name, try := range map[string]func(p *local.Projection, id ident.TicketID) (*local.EdgeMoves, error){
		"workflow off": func(p *local.Projection, id ident.TicketID) (*local.EdgeMoves, error) {
			return p.TryUpdate(ctx, user, id, &tickets.TicketChange{Status: ptr(tickets.StatusCancelled), Dependents: replace})
		},
		"workflow on": func(p *local.Projection, id ident.TicketID) (*local.EdgeMoves, error) {
			return p.TryChangeWorkflow(ctx, user, id, &tickets.WorkflowChange{Event: event})
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := projection(t)
			for _, n := range []string{"1", "2", "3"} {
				_, err := p.Import(ctx, user, &tickets.NewTicket{Title: n}, local.Link{ExternalID: ident.TicketID("repo:" + n), Source: "example/repo", RemoteKey: n})
				require.NoError(t, err)
			}
			if name == "workflow on" {
				_, err := p.ImportWorkflow(ctx, user, &tickets.Workflow{Ticket: "repo:1", Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}})
				require.NoError(t, err)
			}
			_, err := p.AddBlocker(ctx, user, "repo:2", "repo:1")
			require.NoError(t, err)
			before := contents(t, p.System)

			moves, err := try(p, "repo:1")
			require.NoError(t, err)
			assert.Equal(t, &local.EdgeMoves{
				Lifted: []local.Edge{{Ticket: "repo:2", Blocker: "repo:1"}}, Added: []local.Edge{{Ticket: "repo:2", Blocker: "repo:3"}},
			}, moves)
			assert.Equal(t, before, contents(t, p.System))

			_, err = try(p, "elsewhere:1")
			require.ErrorIs(t, err, tickets.ErrNotFound)
		})
	}
}
