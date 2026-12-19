package retention

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex"
)

// Preview is advisory. The databases have independent snapshots,
// and a ticket can reopen even after the reads have finished.
type Preview struct {
	At             time.Time        `json:"at"`
	Tickets        []*Group         `json:"tickets"`
	Standalone     []*Group         `json:"standalone,omitempty"`
	UnlinkedEvents int64            `json:"unlinked_events"`
	ExpiredEvents  int64            `json:"expired_unlinked_events"`
	Unresolved     map[string]int64 `json:"unresolved"`
}

type Group struct {
	ID       string           `json:"id"`
	Status   string           `json:"status"`
	Records  map[string]int64 `json:"records"`
	Deadline time.Time        `json:"deadline,omitzero"`
	Hold     string           `json:"hold,omitempty"`
	Eligible bool             `json:"eligible"`
}

type planner struct {
	preview Preview
	groups  map[string]*Group
	// A retained owner keeps everything it needs, transitively.
	refs map[string][]string
	keep time.Duration
}

func Inspect(ctx context.Context, paths *paths.Paths, cfg *config.Config, now time.Time) (*Preview, error) {
	p := &planner{
		preview: Preview{At: now.UTC(), Unresolved: map[string]int64{}},
		groups:  map[string]*Group{}, refs: map[string][]string{}, keep: cfg.Retention.Linked(),
	}
	path := paths.TicketsDB()
	if cfg.Ticketing.System == config.TicketingGitHub {
		path = paths.GitHubDB()
	}
	if err := sqlitex.ReadFile(ctx, path, p.tickets); err != nil {
		return nil, fmt.Errorf("retention: reading tickets: %w", err)
	}
	err := sqlitex.ReadFile(ctx, paths.StateDB(), func(ctx context.Context, q sqlitex.Q) error {
		return p.state(ctx, q, cfg.Retention.Events.D())
	})
	if err != nil {
		return nil, fmt.Errorf("retention: reading state: %w", err)
	}
	if err := p.conversations(ctx, paths.ConversationsDB(), cfg.Retention.Default.D()); err != nil {
		return nil, fmt.Errorf("retention: reading conversations: %w", err)
	}
	p.preview.Tickets = p.resolve()
	return &p.preview, nil
}

func (p *planner) group(id string) *Group {
	if p.groups[id] == nil {
		p.groups[id] = &Group{ID: id, Records: map[string]int64{}, Hold: "missing ticket"}
	}
	return p.groups[id]
}

func (g *Group) protect(reason string) {
	if g.Hold == "" {
		g.Hold = reason
	}
}

// For a standalone conversation the anchor is its last activity. Pins
// and live leases are holds, independent of the age of the group.
func (g *Group) window(anchor time.Time, keep time.Duration) {
	if keep == 0 {
		g.protect("indefinite")
		return
	}
	g.Deadline = anchor.Add(keep)
}

func (g *Group) evaluate(at time.Time) {
	if at.Before(g.Deadline) {
		g.protect("within retention")
	}
	g.Eligible = g.Hold == ""
}

func (p *planner) reference(owner, required string) {
	if owner == required {
		return
	}
	p.group(owner) // Unknown owners must retain their references.
	p.refs[owner] = append(p.refs[owner], required)
}

// Propagate only from retained roots. Cycles of otherwise expired
// records (including agents messaging one another) don't pin themselves.
func (p *planner) resolve() []*Group {
	groups := make([]*Group, 0, len(p.groups))
	var queue []*Group
	for _, id := range slices.Sorted(maps.Keys(p.groups)) {
		g := p.groups[id]
		groups = append(groups, g)
		g.evaluate(p.preview.At)
		if !g.Eligible {
			queue = append(queue, g)
		}
	}
	for len(queue) > 0 {
		owner := queue[0]
		queue = queue[1:]
		for _, id := range p.refs[owner.ID] {
			if g := p.groups[id]; g != nil && g.Eligible {
				g.Eligible = false
				g.Hold = "referenced by " + owner.ID
				queue = append(queue, g)
			}
		}
	}
	return groups
}
