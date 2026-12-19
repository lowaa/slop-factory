// Package debt is the tech-debt log's rules: what an item may say, when a
// new one repeats an open one, and how tickets pay items down. state.Debts
// keeps the items.
package debt

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// ErrInvalid refuses an item, or a change to one, that breaks the rules.
var ErrInvalid = errors.New("invalid debt item")

var ErrDisabled = errors.New("agent debt recording is disabled")

// Kinds are what an item may be, so audits can group items without
// spelling drift. An item may leave its kind out.
var Kinds = []string{"design", "code", "test", "docs", "security", "perf", "deps", "build"}

// MaxBody bounds an item's text: the log holds notes, not reports.
const MaxBody = 4000

// Similarity is how alike two items' words must be, by Jaccard similarity
// of their word sets, for a new item to repeat an open one.
const Similarity = 0.6

// minWord is the shortest word that counts towards Similarity: shorter ones
// ("a", "is", "of") are in every sentence and say nothing of the item.
const minWord = 3

// Store keeps the items (state.Debts).
type Store interface {
	Add(ctx context.Context, n *state.NewDebt, like state.DebtLike) (*state.Debt, bool, error)
	Get(ctx context.Context, id int64) (*state.Debt, error)
	List(ctx context.Context, q *state.DebtQuery) ([]state.Debt, error)
	PaidDownBy(ctx context.Context, ticket ident.TicketID) ([]state.Debt, error)
	TicketEnded(ctx context.Context, ticket ident.TicketID, done bool) error
	Close(ctx context.Context, id int64, reason string, ticket ident.TicketID) (*state.Debt, error)
	CheckLinkable(ctx context.Context, ids []int64) error
	Link(ctx context.Context, ids []int64, ticket ident.TicketID) error
	OpenCounts(ctx context.Context) (map[string]int, error)
}

// Tickets reads a ticket's status: an error wrapping tickets.ErrNotFound
// when there is no such ticket.
type Tickets interface {
	Status(ctx context.Context, id ident.TicketID) (tickets.Status, error)
}

// Options are a Service's inputs.
type Options struct {
	Store   Store
	Tickets Tickets
	Config  interface{ Current() *config.Config }
}

// Service applies the log's rules over its store.
type Service struct {
	o *Options
	// Keep another filing or a manual close from taking an item between
	// the linkability check and writing the new ticket's links.
	payingDown sync.Mutex
}

// New makes a Service.
func New(o *Options) *Service { return &Service{o: o} }

// NewItem is an item as the caller gives it.
type NewItem struct {
	Repo string
	// Where is a repo-relative path, optionally with :line; "" for the repo
	// as a whole.
	Where string
	Kind  string
	Body  string
}

// Add records n as by: an agent's item is its ticket's. An item that
// repeats an open one (Like) records nothing, and that one is returned
// with added false.
func (s *Service) Add(ctx context.Context, by ident.Principal, n *NewItem) (d *state.Debt, added bool, err error) {
	cfg := s.o.Config.Current()
	repo, ok := cfg.Repo(n.Repo)
	if !ok {
		return nil, false, fmt.Errorf("%w: repo %q isn't in this machine's config", ErrInvalid, n.Repo)
	}
	if !by.IsUser() && !cfg.DebtEnabled(repo) {
		return nil, false, fmt.Errorf("%w for repo %q", ErrDisabled, n.Repo)
	}
	nd, err := newDebt(n)
	if err != nil {
		return nil, false, err
	}
	if !by.IsUser() {
		nd.RecordedBy = by.Ticket
	}
	return s.o.Store.Add(ctx, nd, Like)
}

func newDebt(n *NewItem) (*state.NewDebt, error) {
	body := strings.TrimSpace(n.Body)
	switch {
	case body == "":
		return nil, fmt.Errorf("%w: say what the debt is and why it matters", ErrInvalid)
	case len(body) > MaxBody:
		return nil, fmt.Errorf("%w: the text is %d bytes, over the %d the log takes", ErrInvalid, len(body), MaxBody)
	case n.Kind != "" && !slices.Contains(Kinds, n.Kind):
		return nil, fmt.Errorf("%w: kind %q isn't one of %s", ErrInvalid, n.Kind, strings.Join(Kinds, ", "))
	}
	p, line, err := ParseWhere(n.Where)
	if err != nil {
		return nil, err
	}
	return &state.NewDebt{Repo: n.Repo, Path: p, Line: line, Kind: n.Kind, Body: body}, nil
}

// ParseWhere splits "path[:line[:column]]" into a clean repo-relative path
// and its line (0 for none); a column, as compilers print one, is dropped.
// A path outside the repo is refused.
func ParseWhere(where string) (p string, line int, err error) {
	where = strings.TrimSpace(where)
	if where == "" {
		return "", 0, nil
	}
	p = where
	if rest, n, ok := cutNumber(p); ok {
		p, line = rest, n
		if rest, n, ok := cutNumber(p); ok {
			p, line = rest, n
		}
	}
	if line < 0 || (line == 0 && p != where) {
		return "", 0, fmt.Errorf("%w: %q has no line number a file has", ErrInvalid, where)
	}
	p = path.Clean(strings.ReplaceAll(p, `\`, "/"))
	if p == "." || path.IsAbs(p) || drivePath(p) || p == ".." || strings.HasPrefix(p, "../") {
		return "", 0, fmt.Errorf("%w: %q isn't a path inside the repo", ErrInvalid, where)
	}
	return p, line, nil
}

// Compiler output can include a Windows drive even on a Unix host.
func drivePath(p string) bool {
	return len(p) >= 3 && p[1:3] == ":/" && unicode.IsLetter(rune(p[0]))
}

// cutNumber cuts a trailing ":<integer>" off s.
func cutNumber(s string) (rest string, n int, ok bool) {
	i := strings.LastIndexByte(s, ':')
	if i < 0 {
		return s, 0, false
	}
	n, err := strconv.Atoi(s[i+1:])
	return s[:i], n, err == nil
}

// Like is the dedupe rule: n repeats the open item at its repo and path
// (the line aside, since lines drift) whose words are most like its own,
// if they are at least Similarity alike; the oldest wins a tie.
func Like(n *state.NewDebt, open []state.Debt) *state.Debt {
	words := wordSet(n.Body)
	var best *state.Debt
	bestScore := 0.0
	for i := range open {
		score := alike(n.Body, words, open[i].Body)
		if score >= Similarity && score > bestScore {
			best, bestScore = &open[i], score
		}
	}
	return best
}

// wordSet is text's distinct lowercase words of minWord or more letters
// and digits.
func wordSet(text string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if len([]rune(w)) >= minWord {
			out[w] = true
		}
	}
	return out
}

// alike is how alike two items' texts are, from 0 to 1. A text with no
// word that counts ("N+1") is alike only to the same text: word sets that
// are both empty would otherwise match any two such items.
func alike(body string, words map[string]bool, other string) float64 {
	otherWords := wordSet(other)
	if len(words) == 0 || len(otherWords) == 0 {
		if strings.EqualFold(body, strings.TrimSpace(other)) {
			return 1
		}
		return 0
	}
	return jaccard(words, otherWords)
}

func jaccard(a, b map[string]bool) float64 {
	both := 0
	for w := range a {
		if b[w] {
			both++
		}
	}
	return float64(both) / float64(len(a)+len(b)-both)
}

// Get is item id.
func (s *Service) Get(ctx context.Context, id int64) (*state.Debt, error) {
	return s.o.Store.Get(ctx, id)
}

// List is the items q selects, oldest first.
func (s *Service) List(ctx context.Context, q *state.DebtQuery) ([]state.Debt, error) {
	return s.o.Store.List(ctx, q)
}

// PaidDownBy is the items ticket pays down, or has paid down.
func (s *Service) PaidDownBy(ctx context.Context, ticket ident.TicketID) ([]state.Debt, error) {
	return s.o.Store.PaidDownBy(ctx, ticket)
}

// OpenCounts is the open items per repo.
func (s *Service) OpenCounts(ctx context.Context) (map[string]int, error) {
	return s.o.Store.OpenCounts(ctx)
}

// Close closes open item id: fixed by ticket, which must exist, or, with
// none, judged not worth fixing. reason says which, and why.
func (s *Service) Close(ctx context.Context, id int64, reason string, ticket ident.TicketID) (*state.Debt, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return nil, fmt.Errorf("%w: say why it is closed", ErrInvalid)
	}
	if ticket != "" {
		if _, err := s.o.Tickets.Status(ctx, ticket); err != nil {
			return nil, err
		}
	}
	s.payingDown.Lock()
	defer s.payingDown.Unlock()
	return s.o.Store.Close(ctx, id, reason, ticket)
}

// PayDown files a ticket to pay ids down, with file, and links them to it:
// they close when it is done. They are checked first, so an id that can't
// be paid down refuses the filing rather than leave a ticket linked to
// nothing. A ticket that ended before its link was written (the scheduler
// settled it with nothing linked) has its items settled here.
//
// A link that fails once the ticket is filed (the database failing)
// returns the ticket with the error.
func (s *Service) PayDown(ctx context.Context, ids []int64, file func() (*tickets.Ticket, error)) (*tickets.Ticket, error) {
	if err := checkIDs(ids); err != nil {
		return nil, err
	}
	s.payingDown.Lock()
	defer s.payingDown.Unlock()
	if err := s.o.Store.CheckLinkable(ctx, ids); err != nil {
		return nil, err
	}
	t, err := file()
	if err != nil {
		return nil, err
	}
	// Filing has committed. A client disconnect mustn't strand the ticket
	// without its links. Bound the remaining store calls independently.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := s.o.Store.Link(ctx, ids, t.ID); err != nil {
		return t, fmt.Errorf("ticket %s is filed, but not linked to its debt items: %w", t.ID, err)
	}
	st, err := s.o.Tickets.Status(ctx, t.ID)
	if err == nil && st.Terminal() {
		err = s.o.Store.TicketEnded(ctx, t.ID, st == tickets.StatusDone)
	}
	if err != nil {
		return t, fmt.Errorf("ticket %s is filed and linked to its debt items, but they may wait on it after it ended: %w", t.ID, err)
	}
	return t, nil
}

func checkIDs(ids []int64) error {
	seen := map[int64]bool{}
	for _, id := range ids {
		if seen[id] {
			return fmt.Errorf("%w: item %d is named twice", ErrInvalid, id)
		}
		seen[id] = true
	}
	return nil
}
