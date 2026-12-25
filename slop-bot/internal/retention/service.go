package retention

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/artifact"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
)

type Service struct {
	Paths         *paths.Paths
	Config        *config.Config
	Clock         clock.Clock
	Media         *artifact.Store
	Changed       func()
	ActiveTickets func() []string
	mu            sync.Mutex
	previews      []confirmation
}

type confirmation struct {
	token   string
	scope   Scope
	expires time.Time
	digest  [32]byte
}

type Report struct {
	Token     string
	Automatic bool
	Groups    []*Group
	Early     bool
	batch     batch
}

func (s *Service) policy() string {
	return encoded([]string{s.Paths.Data.Path, s.Config.Ticketing.System, s.Config.Retention.Default.D().String(), s.Config.Retention.Linked().String()})
}

func (s *Service) enabled(ctx context.Context, q sqlitex.Q) (bool, error) {
	var enabled bool
	err := q.NewRaw("SELECT EXISTS(SELECT 1 FROM settings WHERE key='retention.auto' AND value=?)", s.policy()).Scan(ctx, &enabled)
	return enabled, err
}

func (s *Service) report(ctx context.Context, db *stores, scope Scope) (*Report, error) {
	if s.ActiveTickets != nil {
		db.active = s.ActiveTickets()
	}
	p, err := db.plan(ctx, s.Config, s.Clock.Now(), scope, true)
	if err != nil {
		return nil, err
	}
	enabled, err := s.enabled(ctx, db.state)
	if err != nil {
		return nil, err
	}
	r := &Report{Automatic: enabled}
	r.batch.Data = s.Paths.Data.Path
	if scope.Kind == Age {
		cutoff := p.preview.At.Add(-time.Duration(scope.Days) * 24 * time.Hour)
		if err := r.unlinked(ctx, db.state, cutoff, s.Config.Retention.Events.D(), p.preview.At); err != nil {
			return nil, err
		}
	}
	for _, list := range [][]*Group{p.preview.Tickets, p.preview.Standalone, p.preview.Uploads} {
		for _, g := range list {
			if scope.ID == "" || p.groups[scope.key()] == g || g.Eligible {
				r.Groups = append(r.Groups, g)
			}
			if g.Eligible {
				r.batch.add(g)
				r.Early = r.Early || g.Early
			}
		}
	}
	return r, nil
}

// Bind a short-lived preview to the selected records, including identities
// hidden from the browser. Unrelated activity must not invalidate it.
func (r *Report) digest() [32]byte {
	var selected []*Group
	for _, g := range r.Groups {
		if g.Eligible {
			selected = append(selected, g)
		}
	}
	return sha256.Sum256([]byte(encoded([]any{r.Automatic, selected, r.batch})))
}

func (s *Service) Preview(ctx context.Context, scope Scope) (*Report, error) {
	if !scope.valid() {
		return nil, ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var r *Report
	err := access(ctx, s.Paths, s.Config, false, func(db *stores) error {
		var err error
		r, err = s.report(ctx, db, scope)
		return err
	})
	if err != nil {
		return nil, err
	}
	r.Token = uuid.NewString()
	s.previews = append(s.previews, confirmation{r.Token, scope, s.Clock.Now().Add(10 * time.Minute), r.digest()})
	if len(s.previews) > 32 {
		s.previews = s.previews[1:]
	}
	return r, nil
}

const (
	Purge   = "purge"
	Enable  = "enable"
	Disable = "disable"
)

func (s *Service) Confirm(ctx context.Context, token, action string, early bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if action != Purge && action != Enable && action != Disable {
		return ErrInvalid
	}
	i := slices.IndexFunc(s.previews, func(c confirmation) bool { return c.token == token })
	if i < 0 {
		return ErrStale
	}
	c := s.previews[i]
	s.previews = slices.Delete(s.previews, i, i+1)
	if !s.Clock.Now().Before(c.expires) {
		return ErrStale
	}
	return s.execute(ctx, &c, action, early)
}

func (s *Service) execute(ctx context.Context, c *confirmation, action string, early bool) error {
	var b *batch
	err := access(context.WithoutCancel(ctx), s.Paths, s.Config, true, func(db *stores) error {
		r, err := s.report(ctx, db, c.scope)
		if err != nil {
			return err
		}
		if action == "sweep" && !r.Automatic {
			return nil
		}
		if action != "sweep" && c.digest != r.digest() {
			return ErrStale
		}
		if action == Enable || action == Disable {
			return s.configure(ctx, db.state, c.scope, action)
		}
		if r.Early && !early {
			return ErrEarly
		}
		if r.batch.empty() {
			return nil
		}
		b = &r.batch
		if err := b.removeState(ctx, db.state, s.Paths.TranscriptsDir(), s.Config.Ticketing.System == config.TicketingGitHub); err != nil {
			return err
		}
		return b.finish(ctx, db)
	})
	// A failed outer commit may still have retired state. Refresh views
	// even when the remaining work must be resumed from the journal.
	if b == nil {
		return err
	}
	s.Changed()
	if err != nil {
		return err
	}
	return s.collect(context.WithoutCancel(ctx), b)
}

func (s *Service) configure(ctx context.Context, q sqlitex.Q, scope Scope, action string) error {
	if scope.Kind != Expired {
		return ErrInvalid
	}
	policy := ""
	if action == Enable {
		policy = s.policy()
	}
	_, err := q.NewRaw("INSERT OR REPLACE INTO settings(key,value,updated_at) VALUES('retention.auto',?,?)", policy, s.Clock.Now().UnixMilli()).Exec(ctx)
	return err
}

func (s *Service) Sweep(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.Recover(ctx); err != nil {
		return err
	}
	var enabled bool
	err := sqlitex.ReadFile(ctx, s.Paths.StateDB(), func(ctx context.Context, q sqlitex.Q) error {
		var err error
		enabled, err = s.enabled(ctx, q)
		return err
	})
	if err != nil || !enabled {
		return err
	}
	return s.execute(ctx, &confirmation{scope: Scope{Kind: Expired}}, "sweep", false)
}

// Recover runs before any daemon writer starts, and before a new sweep.
func (s *Service) Recover(ctx context.Context) error {
	var pending string
	err := sqlitex.ReadFile(ctx, s.Paths.StateDB(), func(ctx context.Context, q sqlitex.Q) error {
		_, err := sqlitex.ScanOne(ctx, q.NewRaw("SELECT value FROM settings WHERE key='retention.pending'"), &pending)
		return err
	})
	if err != nil || pending == "" {
		return err
	}
	var b batch
	if err := json.Unmarshal([]byte(pending), &b); err != nil {
		return err
	}
	if b.Data != s.Paths.Data.Path {
		return ErrStale
	}
	cfg := *s.Config
	if len(b.Tickets) > 0 {
		cfg.Ticketing.System = config.TicketingLocal
	}
	if err := access(ctx, s.Paths, &cfg, true, func(db *stores) error { return b.finish(ctx, db) }); err != nil {
		return err
	}
	s.Changed()
	return s.collect(ctx, &b)
}

// Unlinked events have their own legacy window. The latest selected event
// determines whether this age request would remove any of them early.
func (r *Report) unlinked(ctx context.Context, q sqlitex.Q, cutoff time.Time, keep time.Duration, now time.Time) error {
	var n, at, seq int64
	err := q.NewRaw(`SELECT count(*),coalesce(max(at),0),coalesce(max(seq),0)
 FROM events WHERE ticket_id='' AND agent_id='' AND at<=?`, cutoff.UnixMilli()).Scan(ctx, &n, &at, &seq)
	if err != nil || n == 0 {
		return err
	}
	g := &Group{ID: "events", Status: "unlinked", Records: map[string]int64{"events": n}}
	g.window(sqlitex.Millis.Decode(at), keep)
	if g.Hold == "" {
		g.Eligible = true
		g.Early = !now.After(g.Deadline)
		r.Early = g.Early
		r.batch.EventEnd = seq
		r.batch.EventAt = at
	}
	r.Groups = append(r.Groups, g)
	return nil
}
