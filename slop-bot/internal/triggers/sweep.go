package triggers

import (
	"context"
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
}

func (s *Service) save(ctx context.Context, key string, pos *position) error {
	raw, err := json.Marshal(pos)
	if err != nil {
		return err
	}
	return s.opts.State.Cursors.Set(ctx, key, string(raw))
}

func (s *Service) evaluate(ctx context.Context, r *config.Repo, t *config.Trigger, head string, p *api.TriggerProgress) error {
	key := "trigger/" + s.opts.Config.Current().Ticketing.System + "/" + r.Name + "/" + t.Name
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
	if pos.Ticket != "" {
		last, err := s.opts.Tickets.Get(ctx, pos.Ticket)
		if err != nil {
			return err
		}
		p.LastFiredAt = pos.Fired
		p.NextAllowedAt = pos.Fired.Add(t.When.MinGap.D())
		if !last.Status.Terminal() {
			p.OpenTicket = string(last.ID)
		}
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
	next, err := s.file(ctx, t, p, pos.Base, head)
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
	var ids []ident.TicketID
	branches := map[string]bool{}
	for _, t := range bg {
		ids = append(ids, t.ID)
		if slices.Contains(t.Repos, p.Repo) {
			branches[worktree.TicketBranches(t.ID)] = true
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
	for _, c := range changes {
		prefix, _, _ := strings.Cut(c.Branch, "/")
		ticket, _, _ := strings.Cut(strings.TrimPrefix(c.Branch, prefix+"/"), "/")
		if exclude[c.PR] || branches[prefix+"/"+ticket+"/"] {
			continue
		}
		if c.PR > 0 || c.Merge {
			p.MergedPRs++
		}
		p.ChangedLines += c.Lines
	}
	return nil
}

func (s *Service) file(ctx context.Context, t *config.Trigger, p *api.TriggerProgress, base, head string) (*position, error) {
	// Ticket creation and the cursor write are in separate stores. Recover
	// a successful create after a crash, even if HEAD has moved since then.
	marker := fmt.Sprintf("Trigger %s/%s, range %s..", p.Repo, p.Name, base)
	existing, err := tickets.ListAll(ctx, s.opts.Tickets, &tickets.Query{AgentCreated: new(false)})
	if err != nil {
		return nil, err
	}
	for _, tk := range existing {
		if rest, ok := strings.CutPrefix(tk.Body, marker); ok && slices.Contains(tk.Repos, p.Repo) {
			sha, _, _ := strings.Cut(rest, "\n")
			return &position{Base: sha, Fired: tk.CreatedAt, Ticket: tk.ID}, nil
		}
	}
	body, err := t.Ticket.Body()
	if err != nil {
		return nil, err
	}
	title := t.Ticket.Title
	if title == "" {
		title = p.Repo + ": repository health audit"
	}
	nt := &tickets.NewTicket{Title: title, Body: fmt.Sprintf("%s%s\n%d merged PRs, %d changed lines.\n\n%s", marker, head, p.MergedPRs, p.ChangedLines, body),
		Status: tickets.StatusOpen, Assignee: s.opts.User, Repos: []string{p.Repo}, Background: t.Ticket.Background || t.Ticket.Template == "audit"}
	tk, err := s.opts.Tickets.Create(ctx, ident.UserPrincipal(), nt)
	if err != nil {
		return nil, err
	}
	return &position{Base: head, Fired: tk.CreatedAt, Ticket: tk.ID}, nil
}
