package sharing_test

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/githubapi"
	"github.com/lowaa/slop-factory/slop-bot/internal/githubapi/githubtest"
	"github.com/lowaa/slop-factory/slop-bot/internal/sharing"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/api"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/local"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

const app = "octo/app"

var user = ident.UserPrincipal()

type current struct{ cfg *config.Config }

func (c *current) Current() *config.Config { return c.cfg }

type teller struct{ told, shared []string }

func (t *teller) TellUser(_ context.Context, body string) { t.told = append(t.told, body) }
func (t *teller) NoticeShared(_ context.Context, tk *tickets.Ticket) {
	t.shared = append(t.shared, sharing.IssueURL(tk.Share.Project, tk.Share.Issue))
}

// world is one ticket store and one GitHub, for any number of machines.
type world struct {
	t      *testing.T
	clock  *clock.Fake
	github *githubtest.GitHub
	system *local.System
	cfg    *config.Config
}

// oldServer is a slop-tickets server from before there was sharing.
type oldServer struct{ sharing.Tickets }

func (oldServer) Update(context.Context, ident.Principal, ident.TicketID, *tickets.TicketChange) (*tickets.Ticket, error) {
	return nil, fmt.Errorf("share: %w", api.ErrUnsupported)
}

type machine struct {
	*sharing.Service
	w      *world
	teller *teller
	store  *state.IssueShares
	db     string
}

func newWorld(t *testing.T) *world {
	t.Helper()
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	w := &world{t: t, clock: clk, github: githubtest.New(clk.Now, app, "octo/lib")}
	w.github.SetRepo("octo/ledger", githubtest.Repo{Private: true, Issues: true})
	w.cfg = &config.Config{
		Host: config.Host{Name: "basement-nine"},
		Repos: []config.Repo{
			{Name: "app", Project: app}, {Name: "lib", Project: "octo/lib"},
			{Name: "ledger", Project: "octo/ledger"}, {Name: "diary", Forge: "none"},
			{Name: "attic", Project: "octo/attic"},
		},
	}
	var err error
	w.system, err = local.Open(t.Context(), &local.Options{Path: filepath.Join(t.TempDir(), "tickets.db"), Logger: slog.New(slog.DiscardHandler), Clock: clk})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, w.system.Close()) })
	return w
}

func (w *world) machine(id ident.MachineID) *machine { return w.machineOn(id, w.system) }

func (w *world) machineOn(id ident.MachineID, system sharing.Tickets) *machine {
	w.t.Helper()
	logger := slog.New(slog.DiscardHandler)
	db := filepath.Join(w.t.TempDir(), "state.db")
	st, err := state.Open(w.t.Context(), &state.Options{Path: db, Clock: w.clock, Logger: logger})
	require.NoError(w.t, err)
	w.t.Cleanup(func() { require.NoError(w.t, st.Close()) })
	m := &machine{w: w, teller: &teller{}, store: st.IssueShares, db: db}
	m.Service = sharing.New(&sharing.Options{
		Tickets: system, Store: st.IssueShares, Config: &current{w.cfg}, GitHub: &githubapi.Client{Runner: w.github},
		Projects: &githubapi.Projects{}, Teller: m.teller, Machine: id, Home: "/srv/people/robin", Logger: logger, Clock: w.clock,
	})
	return m
}

func (w *world) ticket(title, body string, repos ...string) ident.TicketID {
	w.t.Helper()
	if repos == nil {
		repos = []string{"app"}
	}
	t, err := w.system.Create(w.t.Context(), user, &tickets.NewTicket{Title: title, Body: body, Repos: repos, Status: tickets.StatusOpen})
	require.NoError(w.t, err)
	return t.ID
}

func (w *world) change(id ident.TicketID, ch *tickets.TicketChange) {
	w.t.Helper()
	_, err := w.system.Update(w.t.Context(), user, id, ch)
	require.NoError(w.t, err)
}

// finish takes an open ticket to done, by way of being worked on.
func (w *world) finish(id ident.TicketID) {
	w.t.Helper()
	w.change(id, &tickets.TicketChange{Status: ptr(tickets.StatusInProgress)})
	w.change(id, &tickets.TicketChange{Status: ptr(tickets.StatusDone)})
}

func (w *world) link(id ident.TicketID) tickets.Share {
	w.t.Helper()
	t, err := w.system.Get(w.t.Context(), id)
	require.NoError(w.t, err)
	return t.Share
}

func (w *world) only() githubtest.Issue {
	w.t.Helper()
	all := w.github.Issues(app)
	require.Len(w.t, all, 1)
	return all[0]
}

func (m *machine) approve(id ident.TicketID, req sharing.Request) sharing.Request {
	m.w.t.Helper()
	p, err := m.Preview(m.w.t.Context(), user, id, &req)
	require.NoError(m.w.t, err)
	req.Approval = p.Approval
	return req
}

func (m *machine) share(id ident.TicketID, req sharing.Request) *sharing.Result {
	m.w.t.Helper()
	req = m.approve(id, req)
	res, err := m.Share(m.w.t.Context(), user, id, &req)
	require.NoError(m.w.t, err)
	return res
}

func (m *machine) problem(id ident.TicketID) string {
	m.w.t.Helper()
	t, err := m.w.system.Get(m.w.t.Context(), id)
	require.NoError(m.w.t, err)
	return m.Problem(m.w.t.Context(), t)
}

// sync runs the pass after next minute's tick.
func (m *machine) sync() {
	m.w.t.Helper()
	m.w.clock.Advance(sharing.SyncEvery)
	require.NoError(m.w.t, m.Sync(m.w.t.Context()))
}

func ptr[T any](v T) *T { return &v }

func status(line string) string { return "**Status:** " + line + "." }

func TestATicketIsPublishedExactlyAsShownAndKeptUpToDate(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	m := w.machine("m1")
	id := w.ticket("Crash on an empty file", "It crashes.\n\nSee @helper.")
	require.NoError(t, m.Sync(t.Context()))
	require.Zero(t, w.github.Calls(), "nothing is shared unless asked")

	p, err := m.Preview(t.Context(), user, id, &sharing.Request{})
	require.NoError(t, err)
	assert.Empty(t, w.github.Writes(), "a preview publishes nothing")
	require.Len(t, p.Notes, 1)
	assert.Contains(t, p.Notes[0], "@helper")

	res, err := m.Share(t.Context(), user, id, &sharing.Request{Approval: p.Approval})
	require.NoError(t, err)
	assert.Empty(t, res.Pending)
	assert.Equal(t, tickets.Share{Project: app, Issue: 1, Machine: "m1"}, res.Share)
	assert.Equal(t, res.Share, w.link(id))
	assert.Equal(t, []string{"https://github.com/octo/app/issues/1"}, m.teller.shared)
	got := w.only()
	assert.Equal(t, p.Title, got.Title)
	assert.Equal(t, p.Body, got.Body)
	require.Len(t, got.Comments, 1)
	assert.Equal(t, p.Comment, got.Comments[0].Body)
	assert.Contains(t, p.Comment, status("Ready to be worked on"))
	assert.NotContains(t, got.Title+got.Body+p.Comment, "slop")

	calls := w.github.Calls()
	m.sync()
	assert.Equal(t, calls, w.github.Calls(), "nothing changed, nothing asked")

	_, err = w.system.Comment(t.Context(), user, id, "between us")
	require.NoError(t, err)
	w.change(id, &tickets.TicketChange{Title: ptr("Crash on empty files"), Body: ptr("our notes")})
	w.finish(id)
	m.sync()
	got = w.only()
	assert.Equal(t, "Crash on empty files", got.Title)
	assert.Equal(t, p.Body, got.Body, "a later body wasn't approved")
	assert.Equal(t, "closed", got.State)
	assert.Equal(t, "completed", got.Reason)
	require.Len(t, got.Comments, 1, "one comment, edited")
	assert.Contains(t, got.Comments[0].Body, status("Done"))

	w.change(id, &tickets.TicketChange{Status: ptr(tickets.StatusOpen)})
	m.sync()
	assert.Equal(t, "open", w.only().State)
	w.change(id, &tickets.TicketChange{Status: ptr(tickets.StatusCancelled)})
	m.sync()
	assert.Equal(t, "not_planned", w.only().Reason)
	assert.Empty(t, m.teller.told)
}

func TestWhatHappensOnGitHubStaysThere(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	m := w.machine("m1")
	id := w.ticket("one", "")
	m.share(id, sharing.Request{})
	before, err := w.system.Get(t.Context(), id)
	require.NoError(t, err)
	w.github.Edit(app, 1, func(i *githubtest.Issue) {
		i.State, i.Reason, i.Title = "closed", "completed", "theirs"
	})
	w.change(id, &tickets.TicketChange{Status: ptr(tickets.StatusInProgress)})
	m.sync()
	after, err := w.system.Get(t.Context(), id)
	require.NoError(t, err)
	assert.Equal(t, before.Title, after.Title)
	assert.Equal(t, tickets.StatusInProgress, after.Status)
	got := w.only()
	assert.Equal(t, "closed", got.State, "a pull request closed it: that isn't undone")
	assert.Equal(t, "theirs", got.Title)
	assert.Contains(t, got.Comments[0].Body, status("Being worked on"))

	w.github.Edit(app, 1, func(i *githubtest.Issue) { i.Comments = nil })
	w.change(id, &tickets.TicketChange{Status: ptr(tickets.StatusDone)})
	m.sync()
	require.Len(t, w.only().Comments, 1, "a deleted comment is posted again")
	assert.Contains(t, w.only().Comments[0].Body, status("Done"))
}

func TestOnlyTheUserSharesAndOnlyWhatTheyWereShown(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	m := w.machine("m1")
	id := w.ticket("one", "first")
	agent := ident.Principal{Agent: "a1", Ticket: id}
	_, err := m.Preview(t.Context(), agent, id, &sharing.Request{})
	require.ErrorIs(t, err, tickets.ErrShareUserOnly)
	_, err = m.Share(t.Context(), agent, id, &sharing.Request{})
	require.ErrorIs(t, err, tickets.ErrShareUserOnly)
	_, err = m.Unshare(t.Context(), agent, id)
	require.ErrorIs(t, err, tickets.ErrShareUserOnly)

	_, err = m.Share(t.Context(), user, id, &sharing.Request{})
	require.ErrorIs(t, err, sharing.ErrChanged, "nothing was approved")
	req := m.approve(id, sharing.Request{})
	w.change(id, &tickets.TicketChange{Body: ptr("second")})
	_, err = m.Share(t.Context(), user, id, &req)
	require.ErrorIs(t, err, sharing.ErrChanged)
	assert.Empty(t, w.github.Writes())
	assert.Zero(t, w.link(id))
}

func TestPrivateTextIsRefused(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ text, found string }{
		"a private repo":        {"as in Ledger's tests", "the private repo ledger"},
		"its project":           {"see github.com/octo/ledger/pull/3", "the private repo ledger"},
		"part of a longer name": {"the ledger-ui folder", "the private repo ledger"},
		"a repo with no forge":  {"like diary", "the private repo diary"},
		"one GitHub denies":     {"like attic", "the private repo attic"},
		"this machine":          {"seen on basement-nine", "a machine's name"},
		"its home":              {"in /srv/people/robin/x", "home directory"},
		"another home":          {"in /home/sam/x", "home directory"},
		"a private address":     {"at 192.168.4.20", "a private address"},
		"a tailnet address":     {"at 100.101.2.3", "a private address"},
		"a tailnet name":        {"at box.tail1234.ts.net", "a private address"},
		"a private IPv6":        {"at http://[fd7a:115c:a1e0::1]:80", "a private address"},
		"a link-local address":  {"fe80::1ff:fe23:4567:890a%eth0", "a private address"},
		"a key":                 {"ghp_abcdefghijklmnop1234", "a key"},
		"a password in a URL":   {"https://sam:hunter2@example.com", "a password"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			m := w.machine("m1")
			_, err := m.Preview(t.Context(), user, w.ticket("one", tc.text), &sharing.Request{})
			require.ErrorIs(t, err, sharing.ErrPrivate)
			assert.Contains(t, err.Error(), tc.found)
			assert.NotContains(t, err.Error(), "hunter2")
			assert.NotContains(t, err.Error(), "mnop1234")
			_, err = m.Preview(t.Context(), user, w.ticket(tc.text, ""), &sharing.Request{})
			require.ErrorIs(t, err, sharing.ErrPrivate, "in the title")
		})
	}
	t.Run("public names", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t)
		w.github.SetRepo("octo/ledger-kit", githubtest.Repo{Issues: true})
		w.cfg.Repos = append(w.cfg.Repos, config.Repo{Name: "kit", Project: "octo/ledger-kit"})
		id := w.ticket("one", "app and octo/lib use ledger-kit ledger-kit, at 8.8.8.8, 127.0.0.1:80, [::1], 2001:db8:fd00:1:2::3 and https://example.com, knowledgers")
		_, err := w.machine("m1").Preview(t.Context(), user, id, &sharing.Request{})
		require.NoError(t, err)
	})
}

// Not knowing that a repo is public is no reason to take it for public.
func TestAnUnknownRepoStopsAPreview(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.github.Fail("GET repos/octo/ledger", "gh: Server Error (HTTP 502)")
	_, err := w.machine("m1").Preview(t.Context(), user, w.ticket("one", "ledger"), &sharing.Request{})
	require.ErrorContains(t, err, "asking whether ledger is public")
}

func TestALaterPrivateTitleIsKeptBack(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	m := w.machine("m1")
	id := w.ticket("one", "")
	m.share(id, sharing.Request{})
	w.change(id, &tickets.TicketChange{Title: ptr("copy it from ledger"), Status: ptr(tickets.StatusInProgress)})
	m.sync()
	m.sync()
	assert.Equal(t, "one", w.only().Title)
	assert.Contains(t, w.only().Comments[0].Body, status("Being worked on"), "the rest goes on")
	require.Len(t, m.teller.told, 1)
	assert.Contains(t, m.teller.told[0], "ledger")
	assert.Contains(t, m.problem(id), "keeps its old one")

	w.change(id, &tickets.TicketChange{Title: ptr("two")})
	m.sync()
	assert.Equal(t, "two", w.only().Title)
	assert.Empty(t, m.problem(id))
}

func TestAPrivateRepoNeedsSayingSo(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	m := w.machine("m1")
	id := w.ticket("one", "in ledger", "ledger")
	_, err := m.Preview(t.Context(), user, id, &sharing.Request{})
	require.ErrorIs(t, err, sharing.ErrPrivateRepo)
	m.share(id, sharing.Request{PrivateRepo: true})
	assert.Len(t, w.github.Issues("octo/ledger"), 1)
}

func TestWhatCantBeShared(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	m := w.machine("m1")
	w.github.SetRepo("octo/lib", githubtest.Repo{Issues: false})
	for name, id := range map[string]ident.TicketID{
		"no forge": w.ticket("one", "", "diary"), "issues off": w.ticket("two", "", "lib"),
		"too long": w.ticket("three", strings.Repeat("x", 65536)), "unknown": w.ticket("four", "", "elsewhere"),
	} {
		_, err := m.Preview(t.Context(), user, id, &sharing.Request{})
		require.ErrorIs(t, err, sharing.ErrNotShareable, name)
	}
	w.cfg.Ticketing.System = config.TicketingGitHub
	_, err := m.Preview(t.Context(), user, w.ticket("five", ""), &sharing.Request{})
	require.ErrorIs(t, err, sharing.ErrIsIssue)
}

func TestALostAnswerMakesNoSecondIssue(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	m := w.machine("m1")
	id := w.ticket("one", "body")
	w.github.LoseAnswer("POST repos/octo/app/issues")
	res := m.share(id, sharing.Request{})
	assert.NotEmpty(t, res.Pending)
	assert.Equal(t, tickets.Share{Project: app, Machine: "m1"}, w.link(id), "it stays reserved")
	w.github.Heal()
	// Someone copying the mark doesn't get the ticket.
	w.github.Add(app, &githubtest.Issue{Title: "copy", Body: w.only().Body, User: githubtest.Account{Login: "mallory"}})

	w.github.LoseAnswer("POST repos/octo/app/issues/1/comments")
	m.sync()
	assert.Equal(t, 1, w.link(id).Issue)
	w.github.Heal()
	m.sync()
	m.sync()
	all := w.github.Issues(app)
	require.Len(t, all, 2)
	assert.Len(t, all[0].Comments, 1, "nor a second comment")
	assert.Empty(t, all[1].Comments)
	assert.Empty(t, m.problem(id))
	assert.Empty(t, m.teller.told)
}

func TestAnOutageIsRetriedLessAndLessOften(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	m := w.machine("m1")
	id := w.ticket("one", "")
	req := m.approve(id, sharing.Request{})
	w.github.Fail("POST ", "error connecting to api.github.com")
	res, err := m.Share(t.Context(), user, id, &req)
	require.NoError(t, err)
	assert.Contains(t, res.Pending, "error connecting")
	assert.Contains(t, m.problem(id), "error connecting")

	posts := func() int { return len(w.github.Writes()) }
	require.Equal(t, 1, posts())
	m.sync() // 1 minute on: tried, next in 2
	require.Equal(t, 2, posts())
	m.sync()
	require.Equal(t, 2, posts())
	m.sync()
	require.Equal(t, 3, posts())
	for range 300 {
		m.sync()
	}
	require.Less(t, posts(), 14)
	assert.Empty(t, m.teller.told, "an outage is nothing for the user to do anything about")

	w.github.Heal()
	w.clock.Advance(time.Hour)
	m.sync()
	assert.Equal(t, 1, w.link(id).Issue)
	assert.Empty(t, m.problem(id))
}

func TestARefusalUndoesTheShare(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	m := w.machine("m1")
	id := w.ticket("one", "")
	req := m.approve(id, sharing.Request{})
	w.github.Fail("POST ", "gh: Resource not accessible (HTTP 403)")
	_, err := m.Share(t.Context(), user, id, &req)
	require.ErrorIs(t, err, githubapi.ErrRefused)
	assert.Zero(t, w.link(id))
	w.github.Heal()
	m.share(id, sharing.Request{})
	w.only()
}

func TestALaterRefusalIsToldOnce(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	m := w.machine("m1")
	id, other := w.ticket("one", ""), w.ticket("two", "")
	m.share(id, sharing.Request{})
	m.share(other, sharing.Request{})
	w.github.Fail("PATCH repos/octo/app/issues/1", "gh: Gone (HTTP 410)")
	for _, each := range []ident.TicketID{id, other} {
		w.finish(each)
	}
	for range 5 {
		m.sync()
	}
	require.Len(t, m.teller.told, 1)
	assert.Equal(t, "closed", w.github.Issues(app)[1].State, "one ticket's trouble doesn't stop another's")
}

func TestTwoMachinesMakeOneIssue(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	one, two := w.machine("m1"), w.machine("m2")
	id := w.ticket("one", "")
	first, second := one.approve(id, sharing.Request{}), two.approve(id, sharing.Request{})
	_, err := one.Share(t.Context(), user, id, &first)
	require.NoError(t, err)
	_, err = two.Share(t.Context(), user, id, &second)
	require.ErrorIs(t, err, sharing.ErrShared)
	w.only()

	two.share(id, sharing.Request{Issue: 1})
	assert.Equal(t, ident.MachineID("m2"), w.link(id).Machine)
	w.finish(id)
	writes := len(w.github.Writes())
	one.sync()
	assert.Len(t, w.github.Writes(), writes, "the first leaves it to the second")
	two.sync()
	got := w.only()
	require.Len(t, got.Comments, 1, "which goes on with the first's comment")
	assert.Contains(t, got.Comments[0].Body, status("Done"))
}

func TestAnIssueThatIsThereIsUsed(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	m := w.machine("m1")
	id := w.ticket("ours", "our words about ledger")
	n := w.github.Add(app, &githubtest.Issue{Title: "theirs", Body: "their words", State: "closed", Reason: "completed"})
	pull := w.github.Add(app, &githubtest.Issue{Title: "a pull", PullRequest: &struct{}{}})
	_, err := m.Preview(t.Context(), user, id, &sharing.Request{Issue: pull})
	require.ErrorIs(t, err, sharing.ErrNotShareable)
	_, err = m.Preview(t.Context(), user, id, &sharing.Request{Issue: 99})
	require.ErrorIs(t, err, githubapi.ErrNotFound)

	p, err := m.Preview(t.Context(), user, id, &sharing.Request{Issue: n})
	require.NoError(t, err)
	assert.Equal(t, "theirs", p.IssueTitle)
	assert.Empty(t, p.Body)
	assert.Contains(t, strings.Join(p.Notes, " "), "reopened")
	m.share(id, sharing.Request{Issue: n})
	got := w.github.Issues(app)[0]
	assert.Equal(t, "theirs", got.Title)
	assert.Equal(t, "their words", got.Body)
	assert.Equal(t, "open", got.State)
	require.Len(t, got.Comments, 1)
	assert.Equal(t, []string{sharing.IssueURL(app, n)}, m.teller.shared)

	_, err = m.Preview(t.Context(), user, id, &sharing.Request{Issue: n})
	require.ErrorIs(t, err, sharing.ErrShared)
}

func TestUnsharingLeavesTheIssueAndSaysSo(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	m := w.machine("m1")
	id := w.ticket("one", "")
	m.share(id, sharing.Request{})
	was, err := w.machine("m2").Unshare(t.Context(), user, id)
	require.NoError(t, err)
	assert.Equal(t, 1, was.Issue)
	assert.Zero(t, w.link(id))
	m.sync()
	got := w.only()
	assert.Equal(t, "open", got.State)
	require.Len(t, got.Comments, 1)
	assert.Contains(t, got.Comments[0].Body, status("No longer updated here"))
	kept, err := m.store.List(t.Context())
	require.NoError(t, err)
	assert.Empty(t, kept)

	writes := len(w.github.Writes())
	w.finish(id)
	m.sync()
	assert.Len(t, w.github.Writes(), writes)

	m.share(id, sharing.Request{Issue: 1})
	require.Len(t, w.only().Comments, 1, "sharing it again goes on with the comment")
	assert.Contains(t, w.only().Comments[0].Body, status("Done"))
}

func TestSharingAgainBeforeTheNextPassClosesOffTheOldIssue(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	m := w.machine("m1")
	id := w.ticket("one", "")
	m.share(id, sharing.Request{})
	_, err := m.Unshare(t.Context(), user, id)
	require.NoError(t, err)
	assert.Equal(t, 2, m.share(id, sharing.Request{}).Share.Issue)
	all := w.github.Issues(app)
	require.Len(t, all, 2)
	assert.Contains(t, all[0].Comments[0].Body, status("No longer updated here"))
	assert.Contains(t, all[1].Comments[0].Body, status("Ready to be worked on"))
}

func TestAnOldTicketServerPublishesNothing(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	m := w.machineOn("m1", oldServer{w.system})
	id := w.ticket("one", "")
	req := m.approve(id, sharing.Request{})
	_, err := m.Share(t.Context(), user, id, &req)
	require.ErrorIs(t, err, sharing.ErrServerOld)
	assert.Empty(t, w.github.Writes())
}

func TestAShareCutShortSaysSoAndCanBeDoneAgain(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	m := w.machine("m1")
	id := w.ticket("one", "")
	w.change(id, &tickets.TicketChange{Share: &tickets.Share{Project: app, Machine: "m1"}})
	assert.Contains(t, m.problem(id), "share it again")
	assert.Empty(t, w.machine("m2").problem(id), "it isn't the other's to mend")
	m.share(id, sharing.Request{})
	w.only()
	assert.Empty(t, m.problem(id))
}

// Tickets of the store used before aren't found on GitHub's: that isn't
// their being deleted.
func TestSwitchingToGitHubTicketsEndsNoShare(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	m := w.machine("m1")
	id := w.ticket("one", "")
	m.share(id, sharing.Request{})
	require.NoError(t, w.system.Delete(t.Context(), user, id, &tickets.DeleteOptions{}))
	w.cfg.Ticketing.System = config.TicketingGitHub
	writes := len(w.github.Writes())
	m.sync()
	assert.Len(t, w.github.Writes(), writes)

	w.cfg.Ticketing.System = ""
	m.sync()
	assert.Contains(t, w.only().Comments[0].Body, status("No longer updated here"), "a deleted ticket's is told")
}

// purge does to ticket id what retention does to state.db.
func (m *machine) purge(id ident.TicketID) {
	m.w.t.Helper()
	require.NoError(m.w.t, sqlitex.WriteFile(m.w.t.Context(), m.db, func(ctx context.Context, q sqlitex.Q) error {
		_, err := state.PurgeTickets(ctx, q, &state.TicketPurge{Tickets: []ident.TicketID{id}})
		return err
	}))
}

func (w *world) delete(id ident.TicketID) {
	w.t.Helper()
	require.NoError(w.t, w.system.Delete(w.t.Context(), user, id, &tickets.DeleteOptions{}))
}

// state.db is purged before the tickets are, so a pass can come between, or
// a crash can.
func TestAPurgedShareIsClosedOffThoughItsTicketIsStillThere(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	m := w.machine("m1")
	id := w.ticket("one", "text")
	w.github.LoseAnswer("POST repos/octo/app/issues")
	req := m.approve(id, sharing.Request{})
	_, err := m.Share(t.Context(), user, id, &req)
	require.NoError(t, err)
	w.github.Heal()
	made := w.only()
	m.purge(id)
	w.change(id, &tickets.TicketChange{Title: ptr("Later title")})

	w.clock.Advance(time.Hour)
	m.sync()
	got := w.only()
	assert.Equal(t, made.Title, got.Title)
	assert.Equal(t, made.State, got.State)
	require.Len(t, got.Comments, 1)
	assert.Contains(t, got.Comments[0].Body, status("No longer updated here"))
	left, err := m.store.Find(t.Context(), id)
	require.NoError(t, err)
	assert.Nil(t, left)
}

func TestAPurgedTicketsIssueIsClosedOffAndForgotten(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	m := w.machine("m1")
	id := w.ticket("one", "text")
	m.share(id, sharing.Request{})
	w.finish(id)
	m.sync()
	m.purge(id)
	w.delete(id)
	title := w.only().Title

	w.github.Fail("PATCH", "gh: Server Error (HTTP 502)")
	m.sync()
	left, err := m.store.Find(t.Context(), id)
	require.NoError(t, err)
	require.NotNil(t, left, "kept until GitHub answers")
	assert.Empty(t, left.Title+left.Body)

	w.github.Heal()
	w.clock.Advance(time.Hour)
	m.sync()
	assert.Equal(t, title, w.only().Title)
	assert.Contains(t, w.only().Comments[0].Body, status("No longer updated here"))
	left, err = m.store.Find(t.Context(), id)
	require.NoError(t, err)
	assert.Nil(t, left)
}

func TestSwitchingToGitHubTicketsForgetsAPurgedShare(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	m := w.machine("m1")
	purged, kept := w.ticket("one", ""), w.ticket("two", "")
	m.share(purged, sharing.Request{})
	m.share(kept, sharing.Request{})
	m.purge(purged)
	w.delete(purged)
	w.cfg.Ticketing.System = config.TicketingGitHub
	calls := w.github.Calls()
	m.sync()
	assert.Equal(t, calls, w.github.Calls())
	left, err := m.store.List(t.Context())
	require.NoError(t, err)
	require.Len(t, left, 1)
	assert.Equal(t, kept, left[0].Ticket)
}

// Someone else assigned on the shared issue may have taken the work: the
// user is told, once for each new login, and the ticket is left as it is.
// gh's own account is no one else; nor is anyone on a finished ticket.
func TestSomeoneAssignedOnTheSharedIssueIsToldOfOnce(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	m := w.machine("m1")
	id := w.ticket("one", "")
	_, err := w.system.Assign(t.Context(), user, id, "robin")
	require.NoError(t, err)
	m.share(id, sharing.Request{})
	writes := len(w.github.Writes())
	assign := func(logins ...string) {
		w.github.Edit(app, 1, func(i *githubtest.Issue) {
			i.Assignees = nil
			for _, l := range logins {
				i.Assignees = append(i.Assignees, githubtest.Account{Login: l})
			}
		})
	}
	look := func() {
		t.Helper()
		w.clock.Advance(sharing.AssigneesEvery)
		require.NoError(t, m.Sync(t.Context()))
	}

	assign(githubtest.User)
	look()
	assert.Empty(t, m.teller.told, "gh's own account")

	assign(githubtest.User, "ann")
	w.clock.Advance(sharing.SyncEvery)
	require.NoError(t, m.Sync(t.Context()))
	assert.Empty(t, m.teller.told, "not read again before its time")
	look()
	require.Len(t, m.teller.told, 1)
	assert.Contains(t, m.teller.told[0], "ticket "+string(id)+"'s shared issue (https://github.com/octo/app/issues/1) is assigned to ann on GitHub")
	assert.Contains(t, m.teller.told[0], "`slop-bot ticket assign "+string(id)+" \"\"`")
	look()
	assert.Len(t, m.teller.told, 1, "told once")

	assign("ann", "bob")
	look()
	require.Len(t, m.teller.told, 2)
	assert.Contains(t, m.teller.told[1], "is assigned to bob on GitHub", "only the new one")

	assign()
	look()
	assign("ann")
	look()
	require.Len(t, m.teller.told, 3, "unassigned and assigned again is news again")

	tk, err := w.system.Get(t.Context(), id)
	require.NoError(t, err)
	assert.Equal(t, tickets.UserID("robin"), tk.AssigneeID, "slop-bot unassigns nothing itself")
	assert.Equal(t, writes, len(w.github.Writes()), "and writes nothing to GitHub for it")

	w.github.Fail("GET repos/octo/app/issues/1", "gh: Server Error (HTTP 502)")
	look()
	calls := w.github.Calls()
	w.clock.Advance(sharing.SyncEvery)
	_ = m.Sync(t.Context())
	assert.Equal(t, calls, w.github.Calls(), "a failed read waits its turn too")
	w.github.Heal()

	w.finish(id)
	m.sync()
	assign("cat")
	look()
	assert.Len(t, m.teller.told, 3, "a finished ticket's issue isn't watched")
}
