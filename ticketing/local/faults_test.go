package local_test

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/local"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// failing fails the statement that brings left to zero: it runs under a
// context that has ended, as if the caller had gone just then.
type failing struct {
	left   atomic.Int64
	failed atomic.Bool
}

func (f *failing) BeforeQuery(ctx context.Context, e *bun.QueryEvent) context.Context {
	// bun shows these too, but doesn't run them under this ctx.
	if e.Query == "BEGIN" || e.Query == "COMMIT" || e.Query == "ROLLBACK" {
		return ctx
	}
	if f.left.Add(-1) != 0 {
		return ctx
	}
	f.failed.Store(true)
	ended, cancel := context.WithCancel(ctx)
	cancel()
	return ended
}

func (*failing) AfterQuery(context.Context, *bun.QueryEvent) {}

// contents is every row of the store's tables.
func contents(t *testing.T, s *local.System) map[string][]map[string]any {
	t.Helper()
	out := map[string][]map[string]any{}
	for _, table := range []string{
		"tickets", "comments", "blockers", "events", "remote_tickets", "remote_sources", "remote_comments",
		"machine_tokens", "machine_cursors", "machine_writes", "feed_identity", "workflows", "workflow_messages",
	} {
		var rows []map[string]any
		require.NoError(t, s.DB().Reader().NewRaw("SELECT * FROM "+table).Scan(context.Background(), &rows))
		out[table] = rows
	}
	return out
}

// Whichever of a call's statements fails, the call fails, and a write
// leaves nothing of itself behind.
func TestAnyFailedStatementFailsTheWholeCall(t *testing.T) {
	t.Parallel()
	user := ident.UserPrincipal()
	agent := ident.AgentPrincipal("builder", "1")
	const linked ident.TicketID = "alpha:9"
	dir := t.TempDir()
	quiet := slog.New(slog.DiscardHandler)
	options := func(path string, hook bun.QueryHook) *local.Options {
		return &local.Options{Path: path, Config: tickets.Config{AgentsMaySetUrgent: true}, Logger: quiet, Clock: clock.NewFake(t0), QueryHook: hook}
	}

	// 1 is worked by m1's agent. 2 waits on 3, which is in progress, and on
	// 5, a child of the epic 4.
	template := filepath.Join(dir, "local.db")
	s, err := local.Open(t.Context(), options(template, nil))
	require.NoError(t, err)
	for _, title := range []string{"worked", "waiting", "blocking", "epic", "child"} {
		_, err := s.Create(t.Context(), user, &tickets.NewTicket{Title: title, Status: tickets.StatusOpen})
		require.NoError(t, err)
	}
	for _, id := range []ident.TicketID{"1", "3"} {
		_, err = s.Update(t.Context(), user, id, &tickets.TicketChange{Status: ptr(tickets.StatusInProgress)})
		require.NoError(t, err)
	}
	_, err = s.Claim(t.Context(), user, "1", &tickets.Machine{ID: "m1"})
	require.NoError(t, err)
	for _, id := range []ident.TicketID{"3", "5"} {
		_, err = s.AddBlocker(t.Context(), user, "2", id)
		require.NoError(t, err)
	}
	_, err = s.AddToken(t.Context(), &local.Token{User: "aaron", Machine: "m1"}, "hash")
	require.NoError(t, err)
	_, err = s.ImportWorkflow(t.Context(), user, &tickets.Workflow{
		Ticket: "1", Stage: tickets.StageDevReady,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: "lead", Dev: "builder"},
	})
	require.NoError(t, err)
	for id, w := range map[ident.TicketID]*tickets.Workflow{
		"4": {Stage: tickets.StageLeadIntake, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic}},
		"5": {Stage: tickets.StageDevReady, Parent: "4", Epic: "4", Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}},
	} {
		w.Ticket = id
		_, err = s.ImportWorkflow(t.Context(), user, w)
		require.NoError(t, err)
	}
	comment := func(m *local.Machine) error { _, err := m.Comment(t.Context(), agent, "2", "again"); return err }
	require.NoError(t, comment(s.ForMachine("m1", &local.Request{ID: "sent", Digest: "d"})))
	_, err = s.ForMachine("m1", nil).Follow(t.Context(), "", "")
	require.NoError(t, err)
	require.NoError(t, s.Close())

	remote := filepath.Join(dir, "remote.db")
	p, err := local.OpenProjection(t.Context(), options(remote, nil))
	require.NoError(t, err)
	require.NoError(t, p.BindSources(t.Context(), "aaron", map[string]string{"alpha": "project"}))
	_, err = p.Import(t.Context(), user, &tickets.NewTicket{Title: "linked"}, local.Link{ExternalID: linked, Source: "project", RemoteKey: "9"})
	require.NoError(t, err)
	require.NoError(t, p.NoteComment(t.Context(), user, linked, "c1"))
	require.NoError(t, p.Close())

	type store struct {
		*local.Projection // its System alone, when the file is local.db
		m1                *local.Machine
	}
	ctx := t.Context()
	onLocal := map[string]func(s *store) error{
		"get":    func(s *store) error { _, err := s.Get(ctx, "2"); return err },
		"list":   func(s *store) error { _, err := s.List(ctx, &tickets.Query{WithComments: true}); return err },
		"recent": func(s *store) error { _, err := s.RecentlyDone(ctx, 5); return err },
		"count":  func(s *store) error { _, err := s.CountOutstandingAgentCreated(ctx); return err },
		"edges":  func(s *store) error { _, err := s.Blockers(ctx, "2"); return err },
		"ping":   func(s *store) error { return s.Ping(ctx) },
		"tokens": func(s *store) error { _, err := s.Tokens(ctx); return err },
		"live":   func(s *store) error { _, err := s.LiveToken(ctx, "hash"); return err },
		"create": func(s *store) error {
			_, err := s.m1.Create(ctx, agent, &tickets.NewTicket{Title: "new", Urgent: true, UrgentReason: "red", BlockedOn: []ident.TicketID{"3"}})
			return err
		},
		"finish a blocker": func(s *store) error {
			_, err := s.m1.Update(ctx, user, "3", &tickets.TicketChange{Status: ptr(tickets.StatusDone), Comment: ptr("done")})
			return err
		},
		"cancel, waiting on another": func(s *store) error {
			_, err := s.m1.Update(ctx, user, "3", &tickets.TicketChange{Status: ptr(tickets.StatusCancelled),
				Dependents: &tickets.DependentsDecision{Choice: tickets.DependentsReplace, ReplaceWith: "1"}})
			return err
		},
		"cancel with children": func(s *store) error {
			_, err := s.m1.ChangeWorkflow(ctx, user, "4", &tickets.WorkflowChange{Event: tickets.WorkflowCancel{
				WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}}, WithChildren: true,
				Dependents: &tickets.DependentsDecision{Choice: tickets.DependentsUnblock}}})
			return err
		},
		"mark urgent": func(s *store) error {
			_, err := s.m1.Update(ctx, agent, "1", &tickets.TicketChange{Urgent: &tickets.UrgentChange{Urgent: true, Reason: "red"}})
			return err
		},
		"only comment": func(s *store) error {
			_, err := s.m1.Update(ctx, user, "2", &tickets.TicketChange{Comment: ptr("note")})
			return err
		},
		"assign":         func(s *store) error { _, err := s.m1.Assign(ctx, user, "2", "aaron"); return err },
		"comment":        func(s *store) error { return comment(s.ForMachine("m1", &local.Request{ID: "new"})) },
		"comment again":  func(s *store) error { return comment(s.ForMachine("m1", &local.Request{ID: "sent", Digest: "d"})) },
		"add blocker":    func(s *store) error { _, err := s.m1.AddBlocker(ctx, agent, "1", "3"); return err },
		"remove blocker": func(s *store) error { _, err := s.m1.RemoveBlocker(ctx, user, "2", "3"); return err },
		"claim":          func(s *store) error { _, err := s.m1.Claim(ctx, user, "2", &tickets.Machine{ID: "m1"}); return err },
		"release":        func(s *store) error { _, err := s.m1.Release(ctx, user, "1", "m1"); return err },
		"start":          func(s *store) error { return s.Start(ctx, "00000000000000000001") },
		"follow":         func(s *store) error { _, err := s.m1.Follow(ctx, "", ""); return err },
		"next": func(s *store) error {
			f, err := s.m1.Follow(ctx, "", "")
			if err == nil {
				_, _, err = f.Next(ctx)
			}
			return err
		},
		"add token": func(s *store) error {
			_, err := s.AddToken(ctx, &local.Token{User: "aaron", Machine: "m2"}, "h2")
			return err
		},
		"revoke token": func(s *store) error { return s.RevokeToken(ctx, 1) },
		"ensure workflow": func(s *store) error {
			_, err := s.m1.EnsureWorkflow(ctx, user, &tickets.Workflow{
				Ticket: "2", Stage: tickets.StageLeadIntake,
				Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic, Lead: "lead"},
			})
			return err
		},
		"change workflow": func(s *store) error {
			_, err := s.m1.ChangeWorkflow(ctx, user, "1", &tickets.WorkflowChange{
				Event: tickets.WorkflowMarkDone{WorkflowEventBase: tickets.WorkflowEventBase{
					Who: tickets.Actor{Kind: tickets.ActorUser},
				}},
				Message: &tickets.NewWorkflowMessage{Kind: "handover", Body: "go"},
			})
			return err
		},
		"record workflow progress": func(s *store) error {
			_, err := s.m1.RecordWorkflowProgress(ctx, user, "1", "m1", &tickets.WorkflowProgress{
				DeliveredMessageID: 4, AppliedEffects: []string{"stop"},
			})
			return err
		},
	}
	onRemote := map[string]func(s *store) error{
		"import": func(s *store) error {
			_, err := s.Import(ctx, user, &tickets.NewTicket{Title: "new"},
				local.Link{ExternalID: "alpha:10", Source: "project", RemoteKey: "10", CreatedAt: t0, UpdatedAt: t0})
			return err
		},
		"reconcile": func(s *store) error { return s.Reconcile(ctx, &local.Snapshot{ID: linked, Title: "renamed"}) },
		"bind": func(s *store) error {
			return s.BindSources(ctx, "aaron", map[string]string{"alpha": "project", "beta": "other"})
		},
		"note comment": func(s *store) error { return s.NoteComment(ctx, user, linked, "c2") },
		"checkpoint":   func(s *store) error { _, err := s.Checkpoint(ctx, "project"); return err },
		"save":         func(s *store) error { return s.SaveCheckpoint(ctx, "project", t0) },
		"authors":      func(s *store) error { _, err := s.CommentAuthors(ctx, linked); return err },
		"cycle":        func(s *store) error { return s.CheckCycle(ctx, linked, "alpha:10") },
		"try": func(s *store) error {
			_, err := s.TryUpdate(ctx, user, "alpha:10", &tickets.TicketChange{Status: ptr(tickets.StatusCancelled),
				Dependents: &tickets.DependentsDecision{Choice: tickets.DependentsUnblock}})
			return err
		},
		"edit, comment": func(s *store) error {
			_, err := s.UpdateWithComment(ctx, &tickets.TicketChange{Title: ptr("x"), Comment: ptr("y")}, &tickets.Comment{ID: "c3", Ticket: linked, Author: user, Body: "y"})
			return err
		},
	}
	// CheckCycle needs two linked tickets.
	p, err = local.OpenProjection(ctx, options(remote, nil))
	require.NoError(t, err)
	delete(onRemote, "import")
	_, err = p.Import(ctx, user, &tickets.NewTicket{Title: "other"}, local.Link{ExternalID: "alpha:10", Source: "project", RemoteKey: "10"})
	require.NoError(t, err)
	_, err = p.AddBlocker(ctx, user, linked, "alpha:10")
	require.NoError(t, err)
	require.NoError(t, p.Close())
	onRemote["import"] = func(s *store) error {
		_, err := s.Import(ctx, user, &tickets.NewTicket{Title: "new"},
			local.Link{ExternalID: "alpha:11", Source: "project", RemoteKey: "11", CreatedAt: t0, UpdatedAt: t0})
		return err
	}

	sweep := func(name, from string, isRemote bool, call func(*store) error) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			file, err := os.ReadFile(from) // #nosec G304 -- made above
			require.NoError(t, err)
			for n := int64(1); ; n++ {
				path := filepath.Join(t.TempDir(), fmt.Sprint(n, ".db"))
				require.NoError(t, os.WriteFile(path, file, 0o600))
				hook := &failing{}
				st := &store{}
				if isRemote {
					st.Projection, err = local.OpenProjection(context.Background(), options(path, hook))
				} else {
					var sys *local.System
					sys, err = local.Open(context.Background(), options(path, hook))
					st.Projection = &local.Projection{System: sys}
				}
				require.NoError(t, err)
				st.m1 = st.ForMachine("m1", &local.Request{ID: "r"})
				before := contents(t, st.System)
				hook.left.Store(n)
				err = call(st)
				hook.left.Store(0)
				if !hook.failed.Load() {
					require.NoError(t, err, "with nothing failed")
					require.NoError(t, st.Close())
					require.Greater(t, n, int64(1), "the call ran no statement")
					return
				}
				// Import answers with what it reads back once it has committed, and
				// next is two calls.
				if assert.Error(t, err, "statement %d failed", n) && name != "next" && (name != "remote import" || n <= 4) {
					assert.Equal(t, before, contents(t, st.System), "statement %d failed", n)
				}
				require.NoError(t, st.Close())
			}
		})
	}
	for name, call := range onLocal {
		sweep(name, template, false, call)
	}
	for name, call := range onRemote {
		sweep("remote "+name, remote, true, call)
	}
}

// Pruning is several writes, and says so when one of them fails.
func TestPruneMachinesReportsAFailure(t *testing.T) {
	t.Parallel()
	for n := int64(1); n <= 2; n++ {
		hook := &failing{}
		s, err := local.Open(t.Context(), &local.Options{Path: filepath.Join(t.TempDir(), "x.db"), Logger: slog.New(slog.DiscardHandler), Clock: clock.NewFake(t0), QueryHook: hook})
		require.NoError(t, err)
		hook.left.Store(n)
		require.Error(t, s.PruneMachines(t.Context(), t0.Add(time.Hour)))
		require.NoError(t, s.Close())
	}
}
