package triggers

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/state/statetest"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/memory"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

type history struct {
	head    string
	changes []Change
	from    string
}

func (h *history) Head(_ context.Context, r *config.Repo) (string, error) {
	if r.Name != "app" {
		return "", errors.New("offline")
	}
	return h.head, nil
}

func (h *history) Changes(_ context.Context, _ *config.Repo, from, _ string) ([]Change, error) {
	h.from = from
	return h.changes, nil
}

const week = 7 * 24 * time.Hour

func fixture(t *testing.T) (*Options, *history, *clock.Fake) {
	t.Helper()
	clk := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	path := filepath.Join(t.TempDir(), "state.db")
	statetest.SeedState(t, path)
	db, err := state.Open(t.Context(), &state.Options{Path: path, Clock: clk, Logger: slog.New(slog.DiscardHandler)})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	ts := memory.NewStore(&tickets.Config{}, clk.Now).Open()
	t.Cleanup(func() { require.NoError(t, ts.Stop(context.Background())) })
	h := &history{head: "base"}
	rule := config.Trigger{Name: "check", When: config.ChangeThreshold{MergedPRs: 2, ChangedLines: 10, MinGap: config.Duration(week)}, Ticket: config.TicketTemplate{Template: "audit"}}
	cfg := &config.Config{Repos: []config.Repo{{Name: "disabled"}, {Name: "app", Triggers: []config.Trigger{rule}}}}
	return &Options{Config: cfg, Clock: clk, State: db, Tickets: ts, User: "worker", History: h}, h, clk
}

func sweep(t *testing.T, s *Service) api.TriggerProgress {
	t.Helper()
	require.NoError(t, s.Sweep(t.Context()))
	p := s.Progress()
	require.Len(t, p, 1)
	return p[0]
}

func TestAuditThresholdsAndGapSurviveRestart(t *testing.T) {
	t.Parallel()
	o, h, clk := fixture(t)
	ctx := t.Context()
	paydown, err := o.Tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "debt", Repos: []string{"app"}, Background: true})
	require.NoError(t, err)
	require.NoError(t, o.State.Reviews.Put(ctx, &state.Review{Ticket: paydown.ID, URL: "review", State: "merged", Repo: "app", Number: 3}))
	require.NoError(t, o.State.Reviews.Put(ctx, &state.Review{Ticket: paydown.ID, URL: "review", State: "merged", Repo: "other", Number: 4}))
	s := New(o)
	assert.Equal(t, api.TriggerProgress{Repo: "app", Name: "check", MergedPRThreshold: 2, ChangedLineThreshold: 10}, sweep(t, s))
	h.head = "one"
	require.NoError(t, o.State.TicketBranches.Record(ctx, paydown.ID, "app", "slop-bot/t1/work", state.HowCut))
	h.changes = []Change{{PR: 3, Lines: 42}, {PR: 5, Branch: "slop-bot/t1/work", Lines: 50}, {PR: 4, Lines: 7}, {Lines: 2}}
	p := sweep(t, s)
	assert.Equal(t, "base", h.from)
	assert.Equal(t, 1, p.MergedPRs)
	assert.Equal(t, 9, p.ChangedLines)
	assert.Empty(t, p.OpenTicket)
	h.head = "two"
	h.changes = append(h.changes, Change{PR: 7})
	p = sweep(t, s)
	require.NotEmpty(t, p.OpenTicket)
	assert.Equal(t, clk.Now(), p.LastFiredAt)
	assert.Equal(t, clk.Now().Add(week), p.NextAllowedAt)
	assert.Zero(t, p.MergedPRs)
	tk, err := o.Tickets.Get(ctx, ident.TicketID(p.OpenTicket))
	require.NoError(t, err)
	assert.True(t, tk.Background)
	assert.True(t, tk.CreatedBy.IsUser())
	assert.False(t, tk.AutoMerge)
	assert.Equal(t, tickets.UserID("worker"), tk.AssigneeID)
	assert.Equal(t, []string{"app"}, tk.Repos)
	assert.Equal(t, tickets.StatusOpen, tk.Status)
	assert.Contains(t, tk.Body, "2 merged PRs, 9 changed lines")
	assert.Contains(t, tk.Body, "at most 5 paydown tickets")
	s = New(o)
	h.head = "three"
	h.changes = []Change{{Lines: 10}}
	_, err = o.Tickets.Update(ctx, ident.UserPrincipal(), tk.ID, &tickets.TicketChange{Status: new(tickets.StatusCancelled)})
	require.NoError(t, err)
	clk.Advance(week - time.Second)
	p = sweep(t, s)
	assert.Equal(t, "two", h.from)
	assert.Empty(t, p.OpenTicket)
	assert.Equal(t, 10, p.ChangedLines)
	clk.Advance(time.Second)
	p = sweep(t, s)
	require.NotEmpty(t, p.OpenTicket)
	assert.NotEqual(t, string(tk.ID), p.OpenTicket)
	next, err := o.Tickets.Get(ctx, ident.TicketID(p.OpenTicket))
	require.NoError(t, err)
	assert.Contains(t, next.Body, "previous audit was filed at")
	assert.Contains(t, next.Body, "two..three")
	h.head = "four"
	clk.Advance(week)
	assert.Equal(t, p.OpenTicket, sweep(t, s).OpenTicket, "an open audit suppresses the next one")
	assert.Equal(t, "three", h.from)
}

func TestCustomTicketRetriesAndKeepsReposIndependent(t *testing.T) {
	t.Parallel()
	o, h, _ := fixture(t)
	cfg := o.Config.Current()
	file := filepath.Join(t.TempDir(), "brief")
	rule := &cfg.Repos[1].Triggers[0]
	rule.Ticket = config.TicketTemplate{Title: "release notes", BodyFile: file}
	rule.When = config.ChangeThreshold{MergedPRs: 1}
	s := New(o)
	sweep(t, s)
	h.head = "later"
	h.changes = []Change{{Lines: 200}}
	assert.Empty(t, sweep(t, s).OpenTicket)
	h.changes = []Change{{Merge: true}}
	require.ErrorContains(t, s.Sweep(t.Context()), "brief")
	require.NoError(t, os.WriteFile(file, []byte("summarise the work"), 0o600))
	cfg.Repos = append(cfg.Repos, config.Repo{Name: "offline", Triggers: []config.Trigger{*rule}})
	require.ErrorContains(t, s.Sweep(t.Context()), "offline/check")
	ps := s.Progress()
	require.Len(t, ps, 2)
	assert.True(t, ps[1].Failed)
	assert.False(t, ps[0].Failed)
	assert.Equal(t, "base", h.from)
	tk, err := o.Tickets.Get(t.Context(), ident.TicketID(ps[0].OpenTicket))
	require.NoError(t, err)
	assert.Equal(t, "release notes", tk.Title)
	assert.False(t, tk.Background)
	assert.Contains(t, tk.Body, "summarise the work")
	paydown, err := s.CheckPaydown(t.Context(), tk.ID, false)
	require.NoError(t, err)
	assert.False(t, paydown)
}

// A remote backend can commit a ticket but lose the response.
type lostResponse struct{ tickets.TicketingSystem }

func (s lostResponse) Create(ctx context.Context, by ident.Principal, nt *tickets.NewTicket) (*tickets.Ticket, error) {
	_, err := s.TicketingSystem.Create(ctx, by, nt)
	return nil, errors.Join(err, errors.New("lost response"))
}

func TestFilingSurvivesLostCursorWrite(t *testing.T) {
	t.Parallel()
	o, h, _ := fixture(t)
	s := New(o)
	sweep(t, s)
	h.head = "first"
	h.changes = []Change{{Lines: 10}}
	store := o.Tickets
	o.Tickets = lostResponse{store}
	require.ErrorContains(t, s.Sweep(t.Context()), "lost response")
	o.Tickets = store
	filed, err := tickets.ListAll(t.Context(), store, nil)
	require.NoError(t, err)
	require.Len(t, filed, 1)
	_, err = New(o).CheckPaydown(t.Context(), filed[0].ID, false)
	require.ErrorContains(t, err, "requires --debt")
	h.head = "second"
	h.changes = []Change{{Lines: 4}}
	p := sweep(t, New(o))
	assert.Equal(t, "first", h.from)
	assert.Equal(t, 4, p.ChangedLines)
	ts, err := tickets.ListAll(t.Context(), o.Tickets, nil)
	require.NoError(t, err)
	require.Len(t, ts, 1)
	assert.Equal(t, string(ts[0].ID), p.OpenTicket)
	_, err = New(o).CheckPaydown(t.Context(), ts[0].ID, false)
	require.ErrorContains(t, err, "requires --debt")
}

func TestLinkedPaydownDoesNotCountEvenAfterPriorityChanges(t *testing.T) {
	t.Parallel()
	o, h, _ := fixture(t)
	ctx := t.Context()
	s := New(o)
	sweep(t, s)
	item, _, err := o.State.Debts.Add(ctx, &state.NewDebt{Repo: "app", Body: "remove duplication"}, func(*state.NewDebt, []state.Debt) *state.Debt { return nil })
	require.NoError(t, err)
	tk, err := o.Tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "refactor", Repos: []string{"app"}})
	require.NoError(t, err)
	require.NoError(t, o.State.Debts.Link(ctx, []int64{item.ID}, tk.ID))
	require.NoError(t, o.State.Reviews.Put(ctx, &state.Review{Ticket: tk.ID, URL: "review", State: "merged", Repo: "app", Number: 7}))
	h.head = "changed"
	h.changes = []Change{{PR: 7, Lines: 100}, {PR: 8, Lines: 4}}
	for _, done := range []bool{false, true} {
		if done {
			require.NoError(t, o.State.Debts.TicketEnded(ctx, tk.ID, true))
		}
		p := sweep(t, s)
		assert.Empty(t, p.OpenTicket)
		assert.Equal(t, 1, p.MergedPRs)
		assert.Equal(t, 4, p.ChangedLines)
	}
}

func TestAuditLimitSurvivesRestartAndConfigEdits(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	o, h, _ := fixture(t)
	repo := &o.Config.Current().Repos[1]
	repo.Audit.MaxPaydownTickets = new(1)
	s := New(o)
	sweep(t, s)
	h.head, h.changes = "head", []Change{{Lines: 10}}
	id := ident.TicketID(sweep(t, s).OpenTicket)
	audit, err := o.Tickets.Get(ctx, id)
	require.NoError(t, err)
	assert.Contains(t, audit.Body, "git log --first-parent base..head")
	assert.Contains(t, audit.Body, "first audit")
	paydown, err := s.CheckPaydown(ctx, id, true)
	require.NoError(t, err)
	assert.True(t, paydown)
	child, err := o.Tickets.Create(ctx, ident.AgentPrincipal("agent", id), &tickets.NewTicket{Title: "merge helpers"})
	require.NoError(t, err)
	_, err = o.Tickets.Update(ctx, ident.UserPrincipal(), child.ID, &tickets.TicketChange{Status: new(tickets.StatusCancelled)})
	require.NoError(t, err)
	repo.Triggers = nil
	repo.Audit.MaxPaydownTickets = new(7)
	s = New(o)
	_, err = s.CheckPaydown(ctx, id, true)
	require.ErrorContains(t, err, "limit of 1")
	paydown, err = s.CheckPaydown(ctx, child.ID, false)
	require.NoError(t, err)
	assert.False(t, paydown)
}

func TestReportOnlyAuditRefusesPaydowns(t *testing.T) {
	t.Parallel()
	o, h, _ := fixture(t)
	o.Config.Current().Repos[1].Audit.MaxPaydownTickets = new(0)
	s := New(o)
	sweep(t, s)
	h.head, h.changes = "head", []Change{{Lines: 10}}
	id := ident.TicketID(sweep(t, s).OpenTicket)
	audit, err := o.Tickets.Get(t.Context(), id)
	require.NoError(t, err)
	assert.Contains(t, audit.Body, "Report only")
	assert.NotContains(t, audit.Body, "ticket create")
	_, err = s.CheckPaydown(t.Context(), id, true)
	require.ErrorContains(t, err, "limit of 0")
}

func TestAuditDoesNotFileWithAnOutdatedCap(t *testing.T) {
	t.Parallel()
	o, _, _ := fixture(t)
	rule := &o.Config.Current().Repos[1].Triggers[0]
	_, err := New(o).file(t.Context(), rule, &api.TriggerProgress{Repo: "app"}, &position{AuditLimit: new(1)})
	require.ErrorContains(t, err, "trigger changed")
}

func TestAuditCheckFailsClosedWithUnreadableState(t *testing.T) {
	t.Parallel()
	o, _, _ := fixture(t)
	s := New(o)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := s.CheckPaydown(ctx, "1", true)
	require.ErrorIs(t, err, context.Canceled)
	require.NoError(t, o.State.Cursors.Set(t.Context(), s.namespace()+"app/check", "bad position"))
	_, err = s.CheckPaydown(t.Context(), "1", true)
	require.ErrorContains(t, err, "invalid character")
}

func TestOpenAuditFromBeforeTheUpgradeRemainsReportOnly(t *testing.T) {
	t.Parallel()
	o, _, _ := fixture(t)
	ctx := t.Context()
	s := New(o)
	tk, err := o.Tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{
		Title: "Audit", Background: true, Repos: []string{"app"},
		Body: "Trigger app/check, range old..base\n2 merged PRs, 12 changed lines.\n\nReview this repository’s health. The full audit brief is pending. Report observations only and leave the code unchanged.\n\n<!-- slop-bot trigger abc -->",
	})
	require.NoError(t, err)
	require.NoError(t, o.State.Cursors.Set(ctx, s.namespace()+"app/check", `{"Base":"base","Ticket":"`+string(tk.ID)+`"}`))
	_, err = s.CheckPaydown(ctx, tk.ID, false)
	assert.ErrorContains(t, err, "requires --debt")
	_, err = s.CheckPaydown(ctx, tk.ID, true)
	assert.ErrorContains(t, err, "limit of 0")
	sweep(t, s)
	_, err = o.Tickets.Update(ctx, ident.UserPrincipal(), tk.ID, &tickets.TicketChange{Body: new("edited")})
	require.NoError(t, err)
	_, err = New(o).CheckPaydown(ctx, tk.ID, true)
	assert.ErrorContains(t, err, "limit of 0")
}

func TestAuditUsesTheRepositoryDebtOverride(t *testing.T) {
	t.Parallel()
	for _, enabled := range []bool{false, true} {
		o, h, _ := fixture(t)
		cfg := o.Config.Current()
		cfg.Debt.Enabled = new(!enabled)
		cfg.Repos[1].Debt.Enabled = new(enabled)
		s := New(o)
		sweep(t, s)
		h.head, h.changes = "head", []Change{{Lines: 10}}
		id := ident.TicketID(sweep(t, s).OpenTicket)
		audit, err := o.Tickets.Get(t.Context(), id)
		require.NoError(t, err)
		assert.Contains(t, audit.Body, "debt list --repo app")
		assert.Contains(t, audit.Body, "at most 5 paydown tickets")
		if enabled {
			assert.Contains(t, audit.Body, "debt add --repo app")
		} else {
			assert.NotContains(t, audit.Body, "debt add")
		}
	}
}

// Where hosts share tickets, the ticket a trigger files is for the host
// whose counts and debt log it is about.
func TestASharedTriggersTicketIsPinnedToItsHost(t *testing.T) {
	t.Parallel()
	unnamed := (&config.Host{}).Labels()
	for name, tc := range map[string]struct {
		host, system string
		want         []string
	}{
		"its own tickets": {"den", config.TicketingLocal, nil},
		"shared":          {"den", config.TicketingSlopTickets, []string{"host:den"}},
		"shared, no name": {"", config.TicketingSlopTickets, unnamed},
	} {
		o, h, _ := fixture(t)
		cfg := o.Config.(*config.Config)
		cfg.Host.Name, cfg.Ticketing.System = tc.host, tc.system
		s := New(o)
		sweep(t, s)
		h.head, h.changes = "next", []Change{{Lines: 10}, {Lines: 10}}
		sweep(t, s)
		filed, err := tickets.ListAll(t.Context(), o.Tickets, nil)
		require.NoError(t, err)
		require.Len(t, filed, 1, name)
		assert.ElementsMatch(t, tc.want, filed[0].Needs, name)
	}
}

// A paydown's own merged work doesn't count towards the next audit; another
// store's ticket of the same number, merging a branch of the same old-style
// name, is someone else's work, and does.
func TestOnlyATicketsOwnBranchesAreItsWork(t *testing.T) {
	t.Parallel()
	o, h, _ := fixture(t)
	ctx := t.Context()
	s := New(o)
	sweep(t, s)
	tk, err := o.Tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "debt", Repos: []string{"app"}, Background: true})
	require.NoError(t, err)
	_, err = o.State.TicketBranches.ChooseNames(ctx, tk.ID, "s0a1b2c3d4e")
	require.NoError(t, err)
	require.NoError(t, o.State.TicketBranches.Record(ctx, tk.ID, "app", "elsewhere", state.HowWorktree))
	h.head = "changed"
	h.changes = []Change{
		{PR: 1, Branch: "slop-bot/s0a1b2c3d4e/t" + string(tk.ID) + "/work", Lines: 100},
		{PR: 2, Branch: "elsewhere", Lines: 100},
		{PR: 3, Branch: "slop-bot/t" + string(tk.ID) + "/work", Lines: 4},
	}
	p := sweep(t, s)
	assert.Equal(t, 1, p.MergedPRs, "the threshold is 2")
	assert.Equal(t, 4, p.ChangedLines)
	h.head = "again"
	h.changes = []Change{{PR: 4, Branch: "slop-bot/sffffffffff/t" + string(tk.ID) + "/work", Lines: 3}}
	assert.Equal(t, 3, sweep(t, s).ChangedLines, "another store's ticket of the same number")
}
