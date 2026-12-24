package triggers

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/worktree"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

type Options struct {
	Config  interface{ Current() *config.Config }
	History History
	State   *state.State
	Tickets tickets.TicketingSystem
	User    tickets.UserID
	Clock   clock.Clock
}

type Service struct {
	opts     *Options
	mu       sync.Mutex
	progress []api.TriggerProgress
}

func New(opts *Options) *Service { return &Service{opts: opts} }

// Progress never waits for git or ticketing.
func (s *Service) Progress() []api.TriggerProgress {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.progress)
}

func (s *Service) Sweep(ctx context.Context) error {
	var progress []api.TriggerProgress
	var errs []error
	repos := s.opts.Config.Current().Repos
	for i := range repos {
		repo := &repos[i]
		if len(repo.Triggers) == 0 {
			continue
		}
		head, err := s.opts.History.Head(ctx, repo)
		for j := range repo.Triggers {
			rule := &repo.Triggers[j]
			p := api.TriggerProgress{Repo: repo.Name, Name: rule.Name, MergedPRThreshold: rule.When.MergedPRs, ChangedLineThreshold: rule.When.ChangedLines}
			failure := err
			if failure == nil {
				failure = s.evaluate(ctx, repo, rule, head, &p)
			}
			if failure != nil {
				p.Failed = true
				errs = append(errs, fmt.Errorf("%s/%s: %w", repo.Name, rule.Name, failure))
			}
			progress = append(progress, p)
		}
	}
	s.mu.Lock()
	s.progress = progress
	s.mu.Unlock()
	return errors.Join(errs...)
}

// A position advances only on first enablement or successful filing.
type position struct {
	Base   string
	Fired  time.Time
	Ticket ident.TicketID
	// A retry must identify our own filing even with an editable remote body.
	Pending string
	Token   string
	// Snapshot the cap with the filing so edits and restarts cannot reset it.
	AuditLimit *int
}

func (s *Service) save(ctx context.Context, key string, pos *position) error {
	raw, err := json.Marshal(pos)
	if err != nil {
		return err
	}
	return s.opts.State.Cursors.Set(ctx, key, string(raw))
}

func (s *Service) evaluate(ctx context.Context, r *config.Repo, t *config.Trigger, head string, p *api.TriggerProgress) error {
	key := s.namespace() + r.Name + "/" + t.Name
	raw, ok, err := s.opts.State.Cursors.Get(ctx, key)
	if err != nil {
		return err
	}
	if !ok {
		return s.save(ctx, key, &position{Base: head})
	}
	var pos position
	if err = json.Unmarshal([]byte(raw), &pos); err != nil {
		return err
	}
	if pos.Pending != "" {
		if err := s.recoverFiling(ctx, key, &pos, p.Repo); err != nil {
			return err
		}
	}
	if err := s.lastTicket(ctx, key, &pos, t, p); err != nil {
		return err
	}
	changes, err := s.opts.History.Changes(ctx, r, pos.Base, head)
	if err != nil || len(changes) == 0 {
		return err
	}
	if err = s.count(ctx, changes, p); err != nil {
		return err
	}
	if !due(p, s.opts.Clock.Now()) {
		return nil
	}
	// Save the intended revision before filing. The next sweep can
	// recover a successful create even when the final cursor write failed.
	pos.Pending, pos.Token = head, rand.Text()
	pos.AuditLimit = nil
	if t.Ticket.Template == "audit" {
		pos.AuditLimit = new(r.Audit.Limit())
	}
	if err := s.save(ctx, key, &pos); err != nil {
		return err
	}
	next, err := s.file(ctx, t, p, &pos)
	if err != nil {
		return err
	}
	if err = s.save(ctx, key, next); err != nil {
		return err
	}
	p.LastFiredAt = next.Fired
	p.NextAllowedAt = next.Fired.Add(t.When.MinGap.D())
	p.OpenTicket = string(next.Ticket)
	p.ChangedLines, p.MergedPRs = 0, 0
	return nil
}

func due(p *api.TriggerProgress, now time.Time) bool {
	prs := p.MergedPRThreshold > 0 && p.MergedPRs >= p.MergedPRThreshold
	lines := p.ChangedLineThreshold > 0 && p.ChangedLines >= p.ChangedLineThreshold
	return (prs || lines) && p.OpenTicket == "" && !now.Before(p.NextAllowedAt)
}

func (s *Service) count(ctx context.Context, changes []Change, p *api.TriggerProgress) error {
	bg, err := tickets.ListAll(ctx, s.opts.Tickets, &tickets.Query{Background: new(true)})
	if err != nil {
		return err
	}
	// A user can promote a paydown. Its debt link survives the priority
	// change, and moves from Paydown to ClosedBy when the ticket finishes.
	items, err := s.opts.State.Debts.List(ctx, &state.DebtQuery{Repo: p.Repo, All: true})
	if err != nil {
		return err
	}
	var ids, own []ident.TicketID
	for _, item := range items {
		id := item.Paydown
		if id == "" {
			id = item.ClosedBy
		}
		if id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
			own = append(own, id)
		}
	}
	for _, t := range bg {
		ids = append(ids, t.ID)
		if slices.Contains(t.Repos, p.Repo) {
			own = append(own, t.ID)
		}
	}
	reviews, err := s.opts.State.Reviews.ForTickets(ctx, ids)
	if err != nil {
		return err
	}
	exclude := map[int]bool{}
	for _, rs := range reviews {
		for _, r := range rs {
			if r.Repo == p.Repo && r.Number > 0 {
				exclude[r.Number] = true
			}
		}
	}
	ours, err := s.ownBranches(ctx, p.Repo, own)
	if err != nil {
		return err
	}
	addChanges(p, changes, exclude, ours)
	return nil
}

// ownBranches tells the branches of tickets in repo: those recorded as
// theirs, and those under a ticket's store-named prefix. A name of the kind
// from before store ids proves nothing on its own: another store's ticket
// of the same number has it too.
func (s *Service) ownBranches(ctx context.Context, repo string, ids []ident.TicketID) (func(string) bool, error) {
	recorded, err := s.opts.State.TicketBranches.ForTickets(ctx, ids)
	if err != nil {
		return nil, err
	}
	exact := map[string]bool{}
	for _, b := range recorded {
		if b.Repo == repo {
			exact[b.Branch] = true
		}
	}
	var prefixes []string
	for _, id := range ids {
		names, ok, err := s.opts.State.TicketBranches.Names(ctx, id)
		if err != nil {
			return nil, err
		}
		if ok && names.Store != "" {
			prefixes = append(prefixes, worktree.TicketBranches(names.Store, id))
		}
	}
	return func(branch string) bool {
		return branch != "" && (exact[branch] || slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(branch, p) }))
	}, nil
}

func addChanges(p *api.TriggerProgress, changes []Change, exclude map[int]bool, ours func(string) bool) {
	for _, c := range changes {
		if exclude[c.PR] || ours(c.Branch) {
			continue
		}
		if c.PR > 0 || c.Merge {
			p.MergedPRs++
		}
		p.ChangedLines += c.Lines
	}
}

func (s *Service) lastTicket(ctx context.Context, key string, pos *position, t *config.Trigger, p *api.TriggerProgress) error {
	if pos.Ticket == "" {
		return nil
	}
	last, err := s.opts.Tickets.Get(ctx, pos.Ticket)
	if err != nil {
		return err
	}
	p.LastFiredAt = pos.Fired
	p.NextAllowedAt = pos.Fired.Add(t.When.MinGap.D())
	if !last.Status.Terminal() {
		p.OpenTicket = string(last.ID)
		if limit := pos.limitFor(last); pos.AuditLimit == nil && limit != nil && pos.Pending == "" {
			pos.AuditLimit = limit
			return s.save(ctx, key, pos)
		}
	}
	return nil
}

func (pos *position) marker() string { return "<!-- slop-bot trigger " + pos.Token + " -->" }

// The ticketing backend and the cursor store commit independently. Only
// the locally saved revision may become the next git baseline.
func (s *Service) recoverFiling(ctx context.Context, key string, pos *position, repo string) error {
	existing, err := tickets.ListAll(ctx, s.opts.Tickets, &tickets.Query{AgentCreated: new(false)})
	if err != nil {
		return err
	}
	for _, tk := range existing {
		if strings.Contains(tk.Body, pos.marker()) && slices.Contains(tk.Repos, repo) {
			*pos = position{Base: pos.Pending, Fired: tk.CreatedAt, Ticket: tk.ID, AuditLimit: pos.limitFor(tk)}
			return s.save(ctx, key, pos)
		}
	}
	return nil
}

func (s *Service) file(ctx context.Context, t *config.Trigger, p *api.TriggerProgress, pos *position) (*position, error) {
	// A config reload may have disabled or changed the trigger during
	// the git fetch. Never publish a brief for a retired rule.
	cfg := s.opts.Config.Current()
	current, ok := cfg.Repo(p.Repo)
	if !ok || !slices.Contains(current.Triggers, *t) || (pos.AuditLimit != nil && *pos.AuditLimit != current.Audit.Limit()) {
		return nil, errors.New("trigger changed during sweep")
	}
	data := &config.AuditData{Repo: p.Repo, Base: pos.Base, Head: pos.Pending, LastAudit: pos.Fired}
	if pos.AuditLimit != nil {
		counts, err := s.opts.State.Debts.OpenCounts(ctx)
		if err != nil {
			return nil, err
		}
		data.DebtEnabled = cfg.DebtEnabled(current)
		data.OpenDebt, data.MaxPaydownTickets = counts[p.Repo], *pos.AuditLimit
	}
	body, err := t.Ticket.Body(data)
	if err != nil {
		return nil, err
	}
	title := t.Ticket.Title
	if title == "" {
		title = p.Repo + ": repository health audit"
	}
	brief := fmt.Sprintf("Trigger %s/%s, range %s..%s\n%d merged PRs, %d changed lines.\n\n%s\n\n%s", p.Repo, p.Name, pos.Base, pos.Pending, p.MergedPRs, p.ChangedLines, body, pos.marker())
	nt := &tickets.NewTicket{Title: title, Body: brief,
		Status: tickets.StatusOpen, Assignee: s.opts.User, Repos: []string{p.Repo}, Background: t.Ticket.Background || t.Ticket.Template == "audit"}
	if name := cfg.Host.EffectiveName(); cfg.Ticketing.Shared() && name != "" {
		// Its counts, debt log and allowance are this host's.
		nt.Needs = []string{tickets.HostLabel(name)}
	}
	tk, err := s.opts.Tickets.Create(ctx, ident.UserPrincipal(), nt)
	if err != nil {
		return nil, err
	}
	return &position{Base: pos.Pending, Fired: tk.CreatedAt, Ticket: tk.ID, AuditLimit: pos.AuditLimit}, nil
}
