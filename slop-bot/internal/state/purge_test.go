package state_test

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/state/statetest"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
)

// ticketRows gives a ticket and its agent a row in every table that names
// either. {t} is the ticket, {a} its agent, {h} the agent's
// token hash, and {n} a number of its own.
// The parents come first.
var ticketRows = []struct{ table, insert string }{
	{"agents", `(id, ticket_id, harness, driver, pool, state, state_since, token_hash, created_at)
		VALUES ('{a}', '{t}', 'fake', 'rpc', 'normal', 'starting', 0, '{h}', 0)`},
	{"agent_runs", `(agent_id) VALUES ('{a}')`},
	{"agent_state_changes", `(agent_id, to_state, at) VALUES ('{a}', 'starting', 0)`},
	{"agent_worktrees", `(agent_id, repo, path, branch) VALUES ('{a}', 'app', '/w/{t}', 'b')`},
	{"review_watches", `(agent_id, url) VALUES ('{a}', 'https://x/{t}')`},
	{"messages", `(id, sender, recipient, kind, body, created_at) VALUES ({n}, 'user', '{a}', 'tell', 'text', 0)`},
	{"message_receipts", `(request_id, agent_id, ask_id, body_hash, message_id) VALUES ('m{t}', '{a}', 0, 'h', {n})`},
	{"decision_receipts", `(request_id, digest, created_at, ticket_id, agent_id, outcome) VALUES ('d{t}', 'd', 0, '{t}', '{a}', 'confirmed')`},
	{"events", `(at, type, agent_id, ticket_id) VALUES (0, 'done', '{a}', '{t}')`},
	{"transcripts", `(path, agent_id, ticket_id, created_at, retain_until) VALUES ('/x/{a}', '{a}', '{t}', 0, 0)`},
	{"queue", `(ticket_id, pool, lane, position, enqueued_at) VALUES ('{t}', 'normal', 0, {n}, 0)`},
	{"merge_grants", `(ticket_id, granted_by, granted_at) VALUES ('{t}', 'user', 0)`},
	{"reviews", `(ticket_id, repo, url, number, state, branch, checked_at) VALUES ('{t}', 'app', 'u', 1, 'merged', 'b', 0)`},
	{"dropped_reviews", `(ticket_id, repo, url, number, branch, why, dropped_at) VALUES ('{t}', 'app', 'u', 1, 'b', 'why', 0)`},
	{"review_bases", `(ticket_id, agent_id, heads) VALUES ('{t}', '{a}', '{}')`},
	{"ticket_branches", `(ticket_id, repo, branch, how) VALUES ('{t}', 'app', 'b', 'cut')`},
	{"ticket_branch_names", `(ticket_id, store_id) VALUES ('{t}', '')`},
	{"start_timeouts", `(ticket_id, tries, retry_at, ticket_version) VALUES ('{t}', 1, 0, '1')`},
	{"workflow_tickets", `(ticket_id, kind, role, stage, created_at, updated_at) VALUES ('{t}', 'task', '', 'done', 0, 0)`},
	{"workflow_sessions", `(agent_id, ticket_id, role, created_at) VALUES ('{a}', '{t}', 'dev', 0)`},
	{"workflow_journal", `(request_id, ticket_id, principal, change, state, created_at, updated_at) VALUES ('w{t}', '{t}', '{}', '{}', 'pending', 0, 0)`},
	{"issue_shares", `(ticket_id, project, issue, tried, title, body, withheld, problem, told_assignees, created_at)
		VALUES ('{t}', 'o/app', {n}, 1, 'private', 'private', 'private', 'private', 'private', 0)`},
}

// outlivesPurge is the one table that keeps a purged ticket's row for a
// while, and why. A new table belongs in state.PurgeTickets, not here.
var outlivesPurge = map[string]string{
	"issue_shares": "the sharing pass closes off the issue on GitHub first, then deletes the row; its text goes at once",
}

type purgeFixture struct {
	t    *testing.T
	path string
}

func newPurgeFixture(t *testing.T) *purgeFixture {
	t.Helper()
	f := &purgeFixture{t: t, path: filepath.Join(t.TempDir(), "state.db")}
	statetest.SeedState(t, f.path)
	return f
}

func (f *purgeFixture) write(fn func(ctx context.Context, q sqlitex.Q) error) error {
	return sqlitex.WriteFile(f.t.Context(), f.path, fn)
}

func (f *purgeFixture) exec(query string) error {
	return f.write(func(ctx context.Context, q sqlitex.Q) error {
		_, err := q.NewRaw(query).Exec(ctx)
		return err
	})
}

func insertRow(table, insert string, ticket int) string {
	return "INSERT INTO " + table + " " + strings.NewReplacer(
		"{t}", fmt.Sprint(ticket), "{a}", fmt.Sprintf("agent-%d", ticket), "{n}", fmt.Sprint(ticket),
		"{h}", fmt.Sprintf("%064d", ticket)).Replace(insert)
}

func (f *purgeFixture) populate(ticket int) {
	f.t.Helper()
	for _, r := range ticketRows {
		require.NoError(f.t, f.exec(insertRow(r.table, r.insert, ticket)), r.table)
	}
}

func (f *purgeFixture) purge(p *state.TicketPurge) []state.TranscriptFile {
	f.t.Helper()
	var files []state.TranscriptFile
	require.NoError(f.t, f.write(func(ctx context.Context, q sqlitex.Q) error {
		var err error
		files, err = state.PurgeTickets(ctx, q, p)
		return err
	}))
	return files
}

// rows counts the rows that name ticket, or its agent, in every table of the
// schema with a column for either.
func (f *purgeFixture) rows(ticket int) map[string]int {
	f.t.Helper()
	out := map[string]int{}
	require.NoError(f.t, sqlitex.ReadFile(f.t.Context(), f.path, func(ctx context.Context, q sqlitex.Q) error {
		var cols []struct{ Name, Col string }
		if err := q.NewRaw(`SELECT m.name, c.name AS col FROM sqlite_master m JOIN pragma_table_info(m.name) c
			WHERE m.type = 'table' AND c.name IN ('ticket_id', 'agent_id')`).Scan(ctx, &cols); err != nil {
			return err
		}
		for _, c := range cols {
			value := fmt.Sprint(ticket)
			if c.Col == "agent_id" {
				value = "agent-" + value
			}
			var n int
			if err := q.NewRaw("SELECT count(*) FROM "+c.Name+" WHERE "+c.Col+" = ?", value).Scan(ctx, &n); err != nil {
				return err
			}
			out[c.Name] = max(out[c.Name], n)
		}
		return nil
	}))
	return out
}

// The tables are read from the schema, so one that is added with a ticket_id
// or an agent_id fails here until ticketRows has a row for it and the purge
// deletes that.
func TestAPurgeLeavesNoTableWithTheTicketsRows(t *testing.T) {
	t.Parallel()
	f := newPurgeFixture(t)
	f.populate(1)
	f.populate(2)
	// Rows that name another ticket's agent, as an epic's lead who worked a
	// task has, go with either.
	require.NoError(t, f.exec("INSERT INTO workflow_sessions (agent_id, ticket_id, role, created_at) VALUES ('agent-1', '3', 'dev', 0)"))
	require.NoError(t, f.exec("INSERT INTO review_bases (ticket_id, agent_id, heads) VALUES ('3', 'agent-1', '{}')"))
	before := f.rows(2)
	for table, n := range f.rows(1) {
		require.Positive(t, n, "%s names a ticket or an agent: give it a row in ticketRows, and have state.PurgeTickets delete it", table)
	}

	files := f.purge(&state.TicketPurge{Tickets: []ident.TicketID{"1"}})
	assert.Equal(t, []state.TranscriptFile{{Path: "/x/agent-1", AgentID: "agent-1"}}, files)
	for table, n := range f.rows(1) {
		if outlivesPurge[table] == "" {
			assert.Zero(t, n, "%s still has the purged ticket's rows: have state.PurgeTickets delete them", table)
		}
	}
	assert.Equal(t, before, f.rows(2), "another ticket's rows stay")

	for _, r := range ticketRows {
		if outlivesPurge[r.table] == "" {
			// A table that cascades has no trigger, but its parent is gone.
			assert.Regexp(t, "owner expired|FOREIGN KEY", f.exec(insertRow(r.table, r.insert, 1)), "a late write brings a row back into %s", r.table)
		}
	}
	require.NoError(t, f.exec("INSERT INTO events (at, type) VALUES (0, 'other')"))

	var requests []string
	require.NoError(t, sqlitex.ReadFile(t.Context(), f.path, func(ctx context.Context, q sqlitex.Q) error {
		return q.NewRaw("SELECT id FROM retired_requests ORDER BY id").Scan(ctx, &requests)
	}))
	assert.Equal(t, []string{"d1", "m1"}, requests, "a request sent again mustn't be done again")
}

func (f *purgeFixture) open() *state.State {
	f.t.Helper()
	st, err := state.Open(f.t.Context(), &state.Options{Path: f.path, Clock: newFakeClock(), Logger: discardLogger()})
	require.NoError(f.t, err)
	f.t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestAPurgedTicketsShareKeepsOnlyWhatClosesOffItsIssue(t *testing.T) {
	t.Parallel()
	private := func(ticket ident.TicketID, issue int, tried bool) *state.IssueShare {
		return &state.IssueShare{
			Ticket: ticket, Project: "o/app", Issue: issue, Mark: "mark", Tried: tried, Title: "private", Body: "private",
			IssueState: "completed", CommentID: 9, Note: "Done", Withheld: "private", Problem: "private", ToldAssignees: "private", CreatedAt: t0,
		}
	}
	blank := func(s *state.IssueShare) *state.IssueShare {
		s.Title, s.Body, s.Withheld, s.Problem, s.ToldAssignees = "", "", "", "", ""
		return s
	}
	for name, c := range map[string]struct {
		share  *state.IssueShare
		noSync bool
		want   *state.IssueShare
	}{
		"published":              {share: private("1", 3, true), want: blank(private("1", 3, true))},
		"answer to making lost":  {share: private("1", 0, true), want: blank(private("1", 0, true))},
		"never tried":            {share: private("1", 0, false)},
		"an issue it was given":  {share: private("1", 3, false), want: blank(private("1", 3, false))},
		"published, but no sync": {share: private("1", 3, true), noSync: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newPurgeFixture(t)
			st := f.open()
			ctx := t.Context()
			other := private("2", 0, false)
			require.NoError(t, st.IssueShares.Put(ctx, c.share))
			require.NoError(t, st.IssueShares.Put(ctx, other))
			f.purge(&state.TicketPurge{Tickets: []ident.TicketID{"1"}, NoShareSync: c.noSync})
			got, err := st.IssueShares.Find(ctx, "1")
			require.NoError(t, err)
			if got != nil {
				got.CreatedAt = got.CreatedAt.UTC()
			}
			assert.Equal(t, c.want, got)

			// A pass that read the share before the purge stores it after.
			require.NoError(t, st.IssueShares.Put(ctx, private("1", 3, true)))
			got, err = st.IssueShares.Find(ctx, "1")
			require.NoError(t, err)
			require.NotNil(t, got)
			assert.Empty(t, got.Title+got.Body+got.Withheld+got.Problem+got.ToldAssignees)
			assert.Equal(t, 3, got.Issue)

			require.NoError(t, st.IssueShares.DeletePurged(ctx))
			left, err := st.IssueShares.List(ctx)
			require.NoError(t, err)
			require.Len(t, left, 1)
			assert.Equal(t, other.Title, left[0].Title, "another ticket's stays as it was")
		})
	}
}

func TestTicketRecordsCountWhatAPurgeDeletes(t *testing.T) {
	t.Parallel()
	f := newPurgeFixture(t)
	f.populate(1)
	count := func() map[string]int64 {
		out := map[string]int64{}
		require.NoError(t, sqlitex.ReadFile(t.Context(), f.path, func(ctx context.Context, q sqlitex.Q) error {
			rows, err := state.TicketRecords(ctx, q)
			for _, r := range rows {
				assert.Equal(t, ident.TicketID("1"), r.TicketID)
				out[r.Kind] += r.N
			}
			return err
		}))
		return out
	}
	got := count()
	want := map[string]int64{}
	for _, kind := range []string{
		"agents", "history", "worktrees", "live", "decisions", "queued", "merge_grants", "reviews", "dropped_reviews", "review_bases",
		"branches", "branch_names", "start_timeouts", "old_workflow", "workflow_sessions", state.RecordPendingWorkflow, "issue_shares",
	} {
		want[kind] = 1
	}
	assert.Equal(t, want, got)
	f.purge(&state.TicketPurge{Tickets: []ident.TicketID{"1"}})
	assert.Empty(t, count(), "a share left to be closed off isn't the ticket's any more")
}

// On another ticket store, the shares a purge left are still nobody's.
func TestAPurgedTicketsShareIsForgottenFromAnotherStore(t *testing.T) {
	t.Parallel()
	f := newPurgeFixture(t)
	f.populate(1)
	f.purge(&state.TicketPurge{Tickets: []ident.TicketID{"1"}})
	st := f.open()
	require.NoError(t, st.UseTicketStore(t.Context(), state.GitHubTickets))
	require.NoError(t, sqlitex.ReadFile(t.Context(), f.path, func(ctx context.Context, q sqlitex.Q) error {
		rows, err := state.TicketRecords(ctx, q)
		assert.Empty(t, rows, "it isn't a ticket's")
		return err
	}))
	require.NoError(t, st.IssueShares.DeletePurged(t.Context()))
	left, err := st.IssueShares.List(t.Context())
	require.NoError(t, err)
	assert.Empty(t, left)
}
