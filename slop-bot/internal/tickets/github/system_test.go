package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/harness/testwait"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/execx"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/local"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

type script struct {
	t         *testing.T
	mu        sync.Mutex
	responses map[string][]*execx.Result
	writes    []string
}

func (f *script) LookPath(string) (string, error) { return "gh", nil }

func (f *script) Run(_ context.Context, c *execx.Command) (*execx.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	assert.Equal(f.t, "gh", c.Path)
	assert.Equal(f.t, []string{"api", "--hostname", "github.com", "--method"}, c.Args[:4])
	key := strings.Join(c.Args[4:6], " ")
	if c.Args[4] != "GET" {
		f.writes = append(f.writes, key+" "+c.Input)
		if c.Input != "" {
			assert.Equal(f.t, []string{"--input", "-"}, c.Args[6:])
		}
	}
	queue := f.responses[key]
	if len(queue) == 0 {
		f.t.Errorf("unexpected gh request %s", key)
		return nil, errors.New("unexpected gh request")
	}
	f.responses[key] = queue[1:]
	return queue[0], nil
}

func (f *script) reply(key string, payload any) {
	f.t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	raw, err := json.Marshal(payload)
	require.NoError(f.t, err)
	res := &execx.Result{Stdout: string(raw)}
	if fail, ok := payload.(error); ok {
		res = &execx.Result{Stderr: fail.Error(), ExitCode: 1}
	}
	f.responses[key] = append(f.responses[key], res)
}

const (
	left  = "repos/one/app/issues"
	right = "repos/two/app/issues"
	list  = "?state=all&sort=created&direction=asc&per_page=100&page=1"
	deps  = "/dependencies/blocked_by?per_page=100&page=1"
	// blocking is the other direction: what waits on the issue.
	blocking = "/dependencies/blocking?per_page=100&page=1"
)

func fixture(t *testing.T) (*Options, *script) {
	t.Helper()
	f := &script{t: t, responses: map[string][]*execx.Result{}}
	o := &Options{Runner: f, Config: &config.Config{Repos: []config.Repo{{Name: "alpha", Project: "One/App"}, {Name: "beta", Project: "two/app"}, {Name: "other", Forge: "none"}}},
		Store: local.Options{Path: filepath.Join(t.TempDir(), "github.db"), Logger: slog.New(slog.DiscardHandler), Clock: clock.NewFake(time.Unix(100, 0))}}
	return o, f
}

func start(t *testing.T, o *Options, f *script) *System {
	t.Helper()
	f.reply("GET user", account{"Alice"})
	s, err := Open(t.Context(), o)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.Close()) })
	return s
}

func example(project string, id int64) issue {
	return issue{ID: id, Number: 42, Repository: "https://api.github.com/repos/" + project, Title: project, State: "open", Assignees: []account{{"ALICE"}}, Created: time.Unix(75, 0).UTC(), Updated: time.Unix(90, 0).UTC()}
}

func TestMultiRepo(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	opts, f := fixture(t)
	s := start(t, opts, f)
	a, b := example("one/app", 111), example("two/app", 222)
	f.reply("GET "+left+list, []issue{a})
	f.reply("GET "+right+list, []issue{b})
	s.poll(ctx)
	require.NoError(t, s.Health().Err)
	user := s.User()
	require.Equal(t, tickets.UserID("alice"), user)
	ts, err := tickets.ListAll(ctx, s, &tickets.Query{Limit: 1, Assignee: &user})
	require.NoError(t, err)
	require.Len(t, ts, 2)
	byID := map[ident.TicketID]*tickets.Ticket{ts[0].ID: ts[0], ts[1].ID: ts[1]}
	require.Contains(t, byID, ident.TicketID("alpha:42"))
	require.Contains(t, byID, ident.TicketID("beta:42"))
	assert.Equal(t, "one/app", byID["alpha:42"].Title)
	assert.Equal(t, []string{"beta"}, byID["beta:42"].Repos)
	require.NoError(t, s.Close())
	s = start(t, opts, f)
	f.reply("GET "+right+"/42", b)
	b.Title = "change only beta"
	f.reply("PATCH "+right+"/42", b)
	updated, err := s.Update(ctx, ident.UserPrincipal(), "beta:42", &tickets.TicketChange{Title: &b.Title})
	require.NoError(t, err)
	assert.Equal(t, b.Title, updated.Title)
	assert.Equal(t, []string{`PATCH repos/two/app/issues/42 {"title":"change only beta"}`}, f.writes)
	page, err := s.List(ctx, &tickets.Query{IDs: []ident.TicketID{"alpha:42", "42"}})
	require.NoError(t, err)
	require.Len(t, page.Tickets, 1)
	assert.Equal(t, "one/app", page.Tickets[0].Title)
	for _, bad := range []ident.TicketID{"42", "beta:042", "ignored:42", "beta:0", "beta:../../42", "alpha:+42"} {
		_, err := s.Get(ctx, bad)
		require.ErrorIs(t, err, tickets.ErrNotFound)
	}
}

func TestFiling(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	opts, f := fixture(t)
	s := start(t, opts, f)
	u := ident.UserPrincipal()
	_, err := s.Create(ctx, u, &tickets.NewTicket{Title: "ambiguous"})
	require.ErrorIs(t, err, tickets.ErrInvalid)
	_, err = s.Create(ctx, u, &tickets.NewTicket{Title: "invalid", Repos: []string{"other"}})
	require.ErrorIs(t, err, tickets.ErrInvalid)
	a := example("one/app", 111)
	a.Body = "@/private/path"
	f.reply("POST "+left, a)
	tk, err := s.Create(ctx, u, &tickets.NewTicket{Title: a.Title, Body: a.Body, Repos: []string{"alpha", "beta"}, Assignee: "alice", AutoMerge: true})
	require.NoError(t, err)
	assert.Equal(t, ident.TicketID("alpha:42"), tk.ID)
	assert.Equal(t, []string{"alpha", "beta"}, tk.Repos)
	assert.True(t, tk.AutoMerge)
	assert.Equal(t, []string{`POST repos/one/app/issues {"assignees":["alice"],"body":"@/private/path","title":"one/app"}`}, f.writes)
	agent := ident.AgentPrincipal("a", tk.ID)
	f.reply("GET "+left+"/42", a)
	follow := a
	follow.ID, follow.Number, follow.Assignees = 112, 43, nil
	f.reply("POST "+left, follow)
	child, err := s.Create(ctx, agent, &tickets.NewTicket{Title: a.Title})
	require.NoError(t, err)
	assert.Equal(t, tk.ID, child.Parent)
	assert.Equal(t, agent, child.CreatedBy)
	assert.Equal(t, tk.Repos, child.Repos)
	assert.True(t, child.AutoMerge)
	count, err := s.CountOutstandingAgentCreated(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, count)
	f.reply("GET "+left+"/42", a)
	_, err = s.Update(ctx, u, tk.ID, &tickets.TicketChange{Repos: &[]string{"beta"}})
	require.ErrorIs(t, err, tickets.ErrInvalid)
	f.reply("GET "+left+"/42", a)
	_, err = s.Update(ctx, agent, tk.ID, &tickets.TicketChange{AutoMerge: new(true)})
	require.ErrorIs(t, err, tickets.ErrAutoMergeUserOnly)
	require.Len(t, f.writes, 2)
}

func TestPollingAndRecovery(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	opts, f := fixture(t)
	s := start(t, opts, f)
	prs := make([]issue, 100)
	for j := range prs {
		prs[j].PullRequest = &struct{}{}
	}
	a := example("one/app", 111)
	f.reply("GET "+left+list, prs)
	f.reply("GET "+left+strings.TrimSuffix(list, "1")+"2", []issue{a})
	f.reply("GET "+right+list, errors.New("rate limit exceeded"))
	s.poll(ctx)
	require.ErrorContains(t, s.Health().Err, "rate limit")
	page, err := s.List(ctx, nil)
	require.NoError(t, err)
	require.Len(t, page.Tickets, 1)
	assert.Equal(t, ident.TicketID("alpha:42"), page.Tickets[0].ID)
	a.State, a.Reason = "closed", "completed"
	f.reply("GET "+left+"?state=all&sort=created&direction=asc&since=1970-01-01T00%3A01%3A29Z&per_page=100&page=1", []issue{a})
	f.reply("GET "+right+list, []issue{})
	s.poll(ctx)
	require.NoError(t, s.Health().Err)
	page, err = s.List(ctx, &tickets.Query{Statuses: []tickets.Status{tickets.StatusDone}})
	require.NoError(t, err)
	require.Len(t, page.Tickets, 1)
	assert.Equal(t, ident.TicketID("alpha:42"), page.Tickets[0].ID)
}

// stopped is a gh that is cut off mid-request, as at a shutdown.
type stopped struct {
	*script
	stop context.CancelFunc
}

func (r *stopped) Run(ctx context.Context, _ *execx.Command) (*execx.Result, error) {
	r.stop()
	return nil, ctx.Err()
}

func TestAStoppedPollLeavesHealthAlone(t *testing.T) {
	t.Parallel()
	opts, f := fixture(t)
	s := start(t, opts, f)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s.api.client.Runner = &stopped{script: f, stop: cancel}
	s.poll(ctx)
	require.ErrorIs(t, ctx.Err(), context.Canceled, "it stopped mid-poll")
	require.NoError(t, s.Health().Err)

	// Stopped before it starts, it asks GitHub nothing: the script fails the
	// test on a request it wasn't given.
	s.api.client.Runner = f
	s.poll(ctx)
	require.NoError(t, s.Health().Err)
}

func TestFeedAndRebinding(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	opts, f := fixture(t)
	s := start(t, opts, f)
	a := example("one/app", 123)
	f.reply("GET "+left+list, []issue{a})
	f.reply("GET "+right+list, []issue{})
	require.NoError(t, s.Start(ctx, ""))
	require.ErrorIs(t, s.Start(ctx, ""), tickets.ErrAlreadyStarted)
	ev, _ := testwait.Recv(t, "the ticket's event", s.Events())
	assert.Equal(t, ident.TicketID("alpha:42"), ev.Ticket)
	assert.Equal(t, tickets.EventCreated, ev.Kind)
	require.NoError(t, s.Stop(ctx))
	require.NoError(t, s.Close())
	opts.Config.Repos[0].Project = "replacement/app"
	f.reply("GET user", account{"Alice"})
	_, err := Open(ctx, opts)
	require.ErrorContains(t, err, "conflicts")
}

func TestBadConfig(t *testing.T) {
	t.Parallel()
	for j, project := range []string{"invalid", "one/app/extra", "two/app", "one/.."} {
		t.Run(fmt.Sprint(j), func(t *testing.T) {
			opts, _ := fixture(t)
			opts.Config.Repos[0].Project = project
			_, err := Open(t.Context(), opts)
			require.Error(t, err)
		})
	}
	opts, f := fixture(t)
	opts.Config.User = "bob"
	f.reply("GET user", account{"alice"})
	_, err := Open(t.Context(), opts)
	require.ErrorContains(t, err, "does not match")
}

func TestCheckpointAndRemoteEdit(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	opts, f := fixture(t)
	opts.Config.Repos = opts.Config.Repos[:1]
	s := start(t, opts, f)
	a := example("one/app", 111)
	f.reply("GET "+left+list, []issue{a})
	s.poll(ctx)
	require.NoError(t, s.Health().Err)
	f.reply("GET "+left+"/42", a)
	tk, err := s.Update(ctx, ident.UserPrincipal(), "alpha:42", &tickets.TicketChange{AutoMerge: new(true)})
	require.NoError(t, err)
	require.True(t, tk.AutoMerge)
	assert.True(t, a.Created.Equal(tk.CreatedAt))
	require.NoError(t, s.Close())
	s = start(t, opts, f)
	a.Body = "a new scope"
	f.reply("GET "+left+"?state=all&sort=created&direction=asc&since=1970-01-01T00%3A01%3A29Z&per_page=100&page=1", []issue{a})
	s.poll(ctx)
	require.NoError(t, s.Health().Err)
	tk, err = s.Snapshot(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, a.Body, tk.Body)
	assert.False(t, tk.AutoMerge)
}

func TestOrderedAcrossProjectsAndRemoval(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	opts, f := fixture(t)
	s := start(t, opts, f)
	a, b := example("one/app", 111), example("two/app", 222)
	newer := b
	newer.Number, newer.ID = 43, 223
	newer.Created = newer.Created.Add(time.Second)
	for _, i := range []*issue{&newer, &b, &a} {
		require.NoError(t, s.absorb(ctx, s.projects[i.project()], i))
	}
	ts, err := tickets.ListAll(ctx, s, &tickets.Query{Limit: 1})
	require.NoError(t, err)
	require.Len(t, ts, 3)
	assert.Equal(t, []ident.TicketID{"alpha:42", "beta:42", "beta:43"}, []ident.TicketID{ts[0].ID, ts[1].ID, ts[2].ID})
	require.NoError(t, s.Close())
	opts.Config.Repos = opts.Config.Repos[:1]
	f.reply("GET user", account{"Alice"})
	reopened, err := Open(ctx, opts)
	if reopened != nil {
		require.NoError(t, reopened.Close())
	}
	require.ErrorContains(t, err, "two/app")
}

// A delivery about one repo reads that repo alone: the script fails the test
// on a request it wasn't given.
func TestSyncProjectReadsOnlyThatRepo(t *testing.T) {
	t.Parallel()
	opts, f := fixture(t)
	s := start(t, opts, f)
	f.reply("GET "+right+list, []issue{example("two/app", 222)})
	s.SyncProject(t.Context(), "Two/App")
	_, err := s.Snapshot(t.Context(), "beta:42")
	require.NoError(t, err)
	s.SyncProject(t.Context(), "someone/else")

	f.reply("GET "+left+list, errors.New("rate limited"))
	s.SyncProject(t.Context(), "one/app")
	assert.NoError(t, s.Health().Err, "the timer reports health, for every repo")
}
