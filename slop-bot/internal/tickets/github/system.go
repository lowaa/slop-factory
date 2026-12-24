package github

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/execx"
	"github.com/lowaa/slop-factory/slop-bot/internal/forge"
	"github.com/lowaa/slop-factory/slop-bot/internal/forge/forges"
	"github.com/lowaa/slop-factory/slop-bot/internal/githubapi"
	"github.com/lowaa/slop-factory/slop-bot/internal/gitx"
	"github.com/lowaa/slop-factory/slop-bot/internal/ticketlock"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/local"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

type Options struct {
	Config *config.Config
	// Live is the config in force, which a reload changes; nil keeps to
	// Config. Whose comments' words are shown is read from it each time.
	Live   LiveConfig
	Store  local.Options
	Runner execx.Runner
	// PendingWorkflow says whether this host still has a journal entry
	// owed for a ticket; a finished ticket with one is left alone.
	PendingWorkflow func(ctx context.Context, id ident.TicketID) (bool, error)
}

// LiveConfig is the config in force (liveconfig.Live).
type LiveConfig interface{ Current() *config.Config }

type staticConfig struct{ c *config.Config }

func (s staticConfig) Current() *config.Config { return s.c }

type System struct {
	*local.Projection
	api      api
	repos    map[string]*repo
	projects map[string]*repo
	user     tickets.UserID
	live     LiveConfig
	cfg      tickets.Config
	clock    clock.Clock
	log      *slog.Logger
	locks    ticketlock.Locks
	importMu sync.Mutex
	graphMu  sync.Mutex
	life     sync.Mutex
	cancel   context.CancelFunc
	done     chan struct{}
	healthMu sync.Mutex
	health   tickets.FeedHealth
	pending  func(ctx context.Context, id ident.TicketID) (bool, error)
	storesMu sync.Mutex
	// stores is each repository's store id, by project, once asked.
	stores map[string]ident.StoreID
}

var _ tickets.TicketingSystem = (*System)(nil)

func Open(ctx context.Context, o *Options) (*System, error) {
	s := &System{api: api{githubapi.Client{Runner: o.Runner}}, repos: map[string]*repo{}, projects: map[string]*repo{}, stores: map[string]ident.StoreID{}, live: o.Live, cfg: o.Store.Config, clock: o.Store.Clock, log: o.Store.Logger, pending: o.PendingWorkflow}
	if s.live == nil {
		s.live = staticConfig{o.Config}
	}
	if err := s.resolve(ctx, o.Config); err != nil {
		return nil, err
	}
	var me account
	if err := s.api.Call(ctx, "GET", "user", nil, &me); err != nil {
		return nil, err
	}
	if me.Login == "" || (o.Config.User != "" && !strings.EqualFold(me.Login, o.Config.User)) {
		return nil, fmt.Errorf("github: gh login %q does not match user %q", me.Login, o.Config.User)
	}
	s.user = tickets.UserID(strings.ToLower(me.Login))
	var err error
	s.Projection, err = local.OpenProjection(ctx, &o.Store)
	if err != nil {
		return nil, err
	}
	if err = s.bindSources(ctx); err != nil {
		return nil, errors.Join(err, s.Close())
	}
	return s, nil
}

func (s *System) User() tickets.UserID { return s.user }

func (s *System) resolve(ctx context.Context, c *config.Config) error {
	git, err := gitx.New(&gitx.Options{Bin: "git", Logger: s.log})
	if err != nil {
		return err
	}
	projects := &githubapi.Projects{Git: git, Forges: forges.New(s.api.client.Runner)}
	for i := range c.Repos {
		cfg := &c.Repos[i]
		if cfg.Forge == forge.None {
			continue
		}
		project, err := projects.Of(ctx, cfg)
		if err != nil {
			return fmt.Errorf("github: %w", err)
		}
		if err := s.addRepo(cfg.Name, project); err != nil {
			return err
		}
	}
	if len(s.repos) == 0 {
		return errors.New("github: configure at least one GitHub repository")
	}
	return nil
}

func (s *System) addRepo(name, project string) error {
	if err := ident.CheckTicketID(ident.TicketID(name + ":9223372036854775807")); err != nil {
		return fmt.Errorf("github: choose a shorter repo name: %w", err)
	}
	if prev := s.projects[project]; prev != nil {
		return fmt.Errorf("github: %s and %s both map to %s", prev.name, name, project)
	}
	r := &repo{name: name, project: project}
	s.projects[project], s.repos[name] = r, r
	return nil
}

func (s *System) bindSources(ctx context.Context) error {
	sources := map[string]string{}
	for name, r := range s.repos {
		sources[name] = r.project
	}
	if err := s.Projection.BindSources(ctx, string(s.user), sources); err != nil {
		return err
	}
	for _, r := range s.repos {
		since, err := s.Checkpoint(ctx, r.project)
		if err != nil {
			return err
		}
		r.since = since
	}
	return nil
}

func (s *System) route(id ident.TicketID) (*repo, int, error) {
	name, num, _ := strings.Cut(string(id), ":")
	r := s.repos[name]
	n, err := strconv.Atoi(num)
	if r == nil || err != nil || n <= 0 || strconv.Itoa(n) != num {
		return nil, 0, fmt.Errorf("%w: %q, expected repo:number", tickets.ErrNotFound, id)
	}
	return r, n, nil
}

func (s *System) target(names []string) (*repo, error) {
	if len(names) > 0 && s.repos[names[0]] != nil {
		return s.repos[names[0]], nil
	}
	if len(names) == 0 && len(s.repos) == 1 {
		for _, r := range s.repos {
			return r, nil
		}
	}
	return nil, fmt.Errorf("%w: specify the primary GitHub repository with --repo", tickets.ErrInvalid)
}

func (r *repo) id(n int) ident.TicketID { return ident.TicketID(r.name + ":" + strconv.Itoa(n)) }
