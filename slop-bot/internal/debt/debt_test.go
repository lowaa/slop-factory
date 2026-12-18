package debt_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	clock "github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/debt"
	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex/sqlitextest"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// knownTickets is a debt.Tickets that knows the tickets it is given, at
// the statuses it is given.
type knownTickets struct {
	mu sync.Mutex
	m  map[ident.TicketID]tickets.Status
}

func (k *knownTickets) Status(_ context.Context, id ident.TicketID) (tickets.Status, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	st, ok := k.m[id]
	if !ok {
		return "", tickets.ErrNotFound
	}
	return st, nil
}

func (k *knownTickets) set(id ident.TicketID, st tickets.Status) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.m[id] = st
}

func newService(t *testing.T) *debt.Service {
	t.Helper()
	s, _ := newServiceWith(t)
	return s
}

func newServiceWith(t *testing.T) (*debt.Service, *knownTickets) {
	t.Helper()
	st := state.New(sqlitextest.Open(t, state.Migrations()), clock.NewFake(time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)))
	t.Cleanup(func() { _ = st.Close() })
	known := &knownTickets{m: map[ident.TicketID]tickets.Status{"8": tickets.StatusOpen}}
	return debt.New(&debt.Options{
		Store: st.Debts, Tickets: known,
		Config: &config.Config{Repos: []config.Repo{{Name: "app"}, {Name: "lib"}}},
	}), known
}

var agent = ident.AgentPrincipal("t7-abc", "7")

func TestParseWhere(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]struct {
		path string
		line int
	}{
		"":                     {},
		"a/b.go":               {"a/b.go", 0},
		"a/b.go:12":            {"a/b.go", 12},
		"a/b.go:12:5":          {"a/b.go", 12},
		" ./a//b.go:3 ":        {"a/b.go", 3},
		`a\b.go`:               {"a/b.go", 0},
		"docs/x.md:anchor":     {"docs/x.md:anchor", 0},
		"a/../b.go":            {"b.go", 0},
		"dir/":                 {"dir", 0},
		"internal/state/x.sql": {"internal/state/x.sql", 0},
	} {
		p, line, err := debt.ParseWhere(in)
		require.NoError(t, err, in)
		assert.Equal(t, want.path, p, in)
		assert.Equal(t, want.line, line, in)
	}
	for _, in := range []string{"/etc/passwd", `C:\src\a.go:2`, "../other/x.go", "a/../../x", ".", "a.go:0", "a.go:-2", ":4", "a.go:0:3"} {
		_, _, err := debt.ParseWhere(in)
		assert.ErrorIs(t, err, debt.ErrInvalid, in)
	}
}

func TestLikeIsWordOverlapAtTheSamePlace(t *testing.T) {
	t.Parallel()
	open := []state.Debt{
		{ID: 1, Body: "The config loader has no tests for missing files"},
		{ID: 2, Body: "Retry helper duplicated in two packages"},
		{ID: 3, Body: "retry helper is duplicated in the two packages!"},
	}
	like := func(body string) int64 {
		if d := debt.Like(&state.NewDebt{Body: body}, open); d != nil {
			return d.ID
		}
		return 0
	}
	assert.Equal(t, int64(2), like("retry helper duplicated in two packages"), "case and punctuation don't count")
	assert.Equal(t, int64(1), like("config loader: no tests for missing files"), "short words don't count")
	assert.Equal(t, int64(0), like("the config loader is slow"), "sharing a subject isn't repeating an item")
	assert.Equal(t, int64(2), like("Retry helper duplicated in two packages, again"), "most alike wins")
	assert.Equal(t, int64(0), like("Retry helper"), "under the threshold")
	assert.Equal(t, int64(2), like("retry helper duplicated"), "three of five distinct words meets the threshold")

	noWords := []state.Debt{{ID: 6, Body: "N+1"}}
	assert.Nil(t, debt.Like(&state.NewDebt{Body: "a b"}, noWords), "no counted words: alike only to the same text")
	assert.Equal(t, int64(6), debt.Like(&state.NewDebt{Body: "n+1"}, noWords).ID)

	tie := []state.Debt{{ID: 4, Body: "same words here"}, {ID: 5, Body: "same words here"}}
	assert.Equal(t, int64(4), debt.Like(&state.NewDebt{Body: "Same words here."}, tie).ID, "the oldest wins a tie")
}

func TestAddRecordsAnAgentsItemAgainstItsTicket(t *testing.T) {
	t.Parallel()
	s := newService(t)
	ctx := context.Background()
	d, added, err := s.Add(ctx, agent, &debt.NewItem{Repo: "app", Where: "x.go:4", Kind: "test", Body: "  untested parser \n"})
	require.NoError(t, err)
	assert.True(t, added)
	assert.Equal(t, ident.TicketID("7"), d.RecordedBy)
	assert.Equal(t, "x.go", d.Path)
	assert.Equal(t, 4, d.Line)
	assert.Equal(t, "untested parser", d.Body)

	u, _, err := s.Add(ctx, ident.UserPrincipal(), &debt.NewItem{Repo: "lib", Body: "a user's item"})
	require.NoError(t, err)
	assert.Empty(t, u.RecordedBy, "the user's item is no ticket's")
}

func TestAddReturnsTheOpenItemItRepeats(t *testing.T) {
	t.Parallel()
	s := newService(t)
	ctx := context.Background()
	add := func(n debt.NewItem) (*state.Debt, bool) {
		t.Helper()
		d, added, err := s.Add(ctx, agent, &n)
		require.NoError(t, err)
		return d, added
	}
	first, _ := add(debt.NewItem{Repo: "app", Where: "x.go:4", Body: "Retry helper duplicated in two packages"})

	again, added := add(debt.NewItem{Repo: "app", Where: "x.go:90", Body: "retry helper duplicated in two packages."})
	assert.False(t, added, "the same place, the line aside, and the same words")
	assert.Equal(t, first.ID, again.ID)

	for name, n := range map[string]debt.NewItem{
		"another path": {Repo: "app", Where: "y.go", Body: first.Body},
		"no path":      {Repo: "app", Body: first.Body},
		"another repo": {Repo: "lib", Where: "x.go", Body: first.Body},
		"other words":  {Repo: "app", Where: "x.go", Body: "x.go panics on an empty file"},
	} {
		_, added := add(n)
		assert.True(t, added, name)
	}

	_, err := s.Close(ctx, first.ID, "fixed", "")
	require.NoError(t, err)
	_, added = add(debt.NewItem{Repo: "app", Where: "x.go", Body: first.Body})
	assert.True(t, added, "a closed item is no longer repeated: the debt is back")
}

func TestAddRefusesAnItemThatBreaksTheRules(t *testing.T) {
	t.Parallel()
	s := newService(t)
	for name, n := range map[string]debt.NewItem{
		"no text":         {Repo: "app", Body: " \n"},
		"too long":        {Repo: "app", Body: string(make([]byte, debt.MaxBody+1))},
		"an unknown kind": {Repo: "app", Kind: "vibes", Body: "b"},
		"an unknown repo": {Repo: "elsewhere", Body: "b"},
		"no repo":         {Body: "b"},
		"outside":         {Repo: "app", Where: "../x", Body: "b"},
	} {
		_, _, err := s.Add(context.Background(), agent, &n)
		assert.ErrorIs(t, err, debt.ErrInvalid, name)
	}
}

func TestCloseNeedsAReasonAndAKnownTicket(t *testing.T) {
	t.Parallel()
	s := newService(t)
	ctx := context.Background()
	d, _, err := s.Add(ctx, agent, &debt.NewItem{Repo: "app", Body: "b"})
	require.NoError(t, err)

	_, err = s.Close(ctx, d.ID, " ", "")
	assert.ErrorIs(t, err, debt.ErrInvalid)
	_, err = s.Close(ctx, d.ID, "fixed", "99")
	assert.ErrorIs(t, err, tickets.ErrNotFound)
	got, err := s.Get(ctx, d.ID)
	require.NoError(t, err)
	assert.True(t, got.Open(), "a refused close changes nothing")

	closed, err := s.Close(ctx, d.ID, "fixed", "8")
	require.NoError(t, err)
	assert.Equal(t, ident.TicketID("8"), closed.ClosedBy)
}

// filer files tickets for PayDown: each call takes the next id from 20, at
// the status it is given, counting the filings.
type filer struct {
	known *knownTickets
	mu    sync.Mutex
	filed int
}

func (f *filer) file(st tickets.Status) func() (*tickets.Ticket, error) {
	return func() (*tickets.Ticket, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.filed++
		id := ident.TicketID(fmt.Sprint(19 + f.filed))
		f.known.set(id, st)
		return &tickets.Ticket{ID: id, Status: st}, nil
	}
}

func (f *filer) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.filed
}

func TestPayDownLinksTheItemsToTheTicketItFiles(t *testing.T) {
	t.Parallel()
	s, known := newServiceWith(t)
	ctx := context.Background()
	d, _, err := s.Add(ctx, agent, &debt.NewItem{Repo: "app", Body: "b"})
	require.NoError(t, err)
	f := &filer{known: known}

	_, err = s.PayDown(ctx, []int64{d.ID, d.ID}, f.file(tickets.StatusPreparing))
	assert.ErrorIs(t, err, debt.ErrInvalid, "an item named twice")
	_, err = s.PayDown(ctx, []int64{d.ID, d.ID + 1}, f.file(tickets.StatusPreparing))
	assert.ErrorIs(t, err, state.ErrNoDebt)
	assert.Zero(t, f.count(), "a refused link files nothing")

	tk, err := s.PayDown(ctx, []int64{d.ID}, f.file(tickets.StatusPreparing))
	require.NoError(t, err)
	got, err := s.Get(ctx, d.ID)
	require.NoError(t, err)
	assert.Equal(t, tk.ID, got.Paydown)
	assert.True(t, got.Open())
}

func TestPayDownFinishesLinkingAfterTheClientDisconnects(t *testing.T) {
	t.Parallel()
	s, known := newServiceWith(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	d, _, err := s.Add(ctx, agent, &debt.NewItem{Repo: "app", Body: "untested parser"})
	require.NoError(t, err)

	tk, err := s.PayDown(ctx, []int64{d.ID}, func() (*tickets.Ticket, error) {
		filed, err := (&filer{known: known}).file(tickets.StatusDone)()
		cancel()
		return filed, err
	})
	require.NoError(t, err)
	got, err := s.Get(t.Context(), d.ID)
	require.NoError(t, err)
	assert.Equal(t, tk.ID, got.ClosedBy)
}

// Two filings naming one item are one at a time: the second is refused
// before it files, not after.
func TestPayDownsOfOneItemFileOneTicket(t *testing.T) {
	t.Parallel()
	s, known := newServiceWith(t)
	ctx := context.Background()
	d, _, err := s.Add(ctx, agent, &debt.NewItem{Repo: "app", Body: "b"})
	require.NoError(t, err)
	f := &filer{known: known}

	filing, release := make(chan struct{}), make(chan struct{})
	first := make(chan error, 1)
	go func() {
		_, err := s.PayDown(ctx, []int64{d.ID}, func() (*tickets.Ticket, error) {
			close(filing)
			<-release
			return f.file(tickets.StatusPreparing)()
		})
		first <- err
	}()
	<-filing
	second := make(chan error, 1)
	go func() {
		_, err := s.PayDown(ctx, []int64{d.ID}, f.file(tickets.StatusPreparing))
		second <- err
	}()
	close(release)
	require.NoError(t, <-first)
	assert.ErrorIs(t, <-second, state.ErrDebtLinked)
	assert.Equal(t, 1, f.count())
}

// A ticket that ends before its link is written was settled with nothing
// linked: PayDown settles its items itself.
func TestPayDownSettlesTheItemsOfATicketThatAlreadyEnded(t *testing.T) {
	t.Parallel()
	s, known := newServiceWith(t)
	ctx := context.Background()
	f := &filer{known: known}
	for st, open := range map[tickets.Status]bool{tickets.StatusDone: false, tickets.StatusCancelled: true} {
		d, _, err := s.Add(ctx, agent, &debt.NewItem{Repo: "app", Where: string(st), Body: "b"})
		require.NoError(t, err)
		tk, err := s.PayDown(ctx, []int64{d.ID}, f.file(st))
		require.NoError(t, err)
		got, err := s.Get(ctx, d.ID)
		require.NoError(t, err)
		assert.Equal(t, open, got.Open(), st)
		assert.Empty(t, got.Paydown, "%s: waiting on no ended ticket", st)
		if !open {
			assert.Equal(t, tk.ID, got.ClosedBy)
		}
	}
}

// failingLink is the real store, but for a Link that fails as the database
// would: the one failure PayDown can meet once the ticket is filed.
type failingLink struct{ *state.Debts }

var errDisk = errors.New("disk I/O error")

func (failingLink) Link(context.Context, []int64, ident.TicketID) error { return errDisk }

// A failure after the filing still says which ticket was filed, so the
// caller can find it rather than file again.
func TestPayDownNamesTheFiledTicketWhenItsItemsCantBeLinked(t *testing.T) {
	t.Parallel()
	st := state.New(sqlitextest.Open(t, state.Migrations()), clock.NewFake(time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)))
	t.Cleanup(func() { _ = st.Close() })
	known := &knownTickets{m: map[ident.TicketID]tickets.Status{}}
	s := debt.New(&debt.Options{Store: failingLink{st.Debts}, Tickets: known, Config: &config.Config{Repos: []config.Repo{{Name: "app"}}}})
	ctx := context.Background()
	d, _, err := s.Add(ctx, agent, &debt.NewItem{Repo: "app", Body: "b"})
	require.NoError(t, err)
	f := &filer{known: known}

	tk, err := s.PayDown(ctx, []int64{d.ID}, f.file(tickets.StatusPreparing))
	require.ErrorIs(t, err, errDisk)
	assert.Contains(t, err.Error(), "ticket 20 is filed")
	assert.Equal(t, ident.TicketID("20"), tk.ID)

	refused := errors.New("budget used up")
	_, err = s.PayDown(ctx, []int64{d.ID}, func() (*tickets.Ticket, error) { return nil, refused })
	assert.ErrorIs(t, err, refused, "a refused filing is the caller's error, as it is")
}

// A ticket that can't be read back after its link may have ended in
// between: the error says the items may be left waiting on it.
func TestPayDownSaysWhenItCantTellWhetherTheTicketEnded(t *testing.T) {
	t.Parallel()
	s, known := newServiceWith(t)
	ctx := context.Background()
	d, _, err := s.Add(ctx, agent, &debt.NewItem{Repo: "app", Body: "b"})
	require.NoError(t, err)
	// Filed, but gone by the time it is read back.
	vanishing := func() (*tickets.Ticket, error) { return &tickets.Ticket{ID: "30"}, nil }
	assert.NotContains(t, known.m, ident.TicketID("30"))

	_, err = s.PayDown(ctx, []int64{d.ID}, vanishing)
	require.ErrorIs(t, err, tickets.ErrNotFound)
	assert.Contains(t, err.Error(), "ticket 30 is filed and linked")
}

func TestTheReadsPassThroughToTheStore(t *testing.T) {
	t.Parallel()
	s, known := newServiceWith(t)
	ctx := context.Background()
	for _, repo := range []string{"app", "app", "lib"} {
		_, _, err := s.Add(ctx, ident.UserPrincipal(), &debt.NewItem{Repo: repo, Body: "the same item"})
		require.NoError(t, err)
	}
	counts, err := s.OpenCounts(ctx)
	require.NoError(t, err)
	assert.Equal(t, map[string]int{"app": 1, "lib": 1}, counts, "the second app item repeats the first")
	ds, err := s.List(ctx, &state.DebtQuery{Repo: "lib"})
	require.NoError(t, err)
	assert.Len(t, ds, 1)
	tk, err := s.PayDown(ctx, []int64{ds[0].ID}, (&filer{known: known}).file(tickets.StatusOpen))
	require.NoError(t, err)
	paid, err := s.PaidDownBy(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, ds[0].ID, paid[0].ID)
}
