package retention

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
)

// Preview is advisory. The databases have independent snapshots,
// and a ticket can reopen even after the reads have finished.
type Preview struct {
	At             time.Time        `json:"at"`
	Tickets        []*Group         `json:"tickets"`
	Standalone     []*Group         `json:"standalone,omitempty"`
	Uploads        []*Group         `json:"uploads,omitempty"`
	UnlinkedEvents int64            `json:"unlinked_events"`
	ExpiredEvents  int64            `json:"expired_unlinked_events"`
	Unresolved     map[string]int64 `json:"unresolved"`
}

type Group struct {
	anchor   time.Time
	ticket   *ticketTarget
	chats    []chatTarget
	objects  []string
	Early    bool             `json:"early,omitempty"`
	ID       string           `json:"id"`
	Status   string           `json:"status"`
	Records  map[string]int64 `json:"records"`
	Deadline time.Time        `json:"deadline,omitzero"`
	Hold     string           `json:"hold,omitempty"`
	Eligible bool             `json:"eligible"`
}

type planner struct {
	preview     Preview
	scope       Scope
	files       map[string][]string
	chatOwners  map[int64]string
	handled     int64
	enforceFeed bool
	// shared is stores.shared.
	shared bool
	groups map[string]*Group
	// A retained owner keeps everything it needs, transitively.
	refs map[string][]string
	keep time.Duration
}

func Inspect(ctx context.Context, paths *paths.Paths, cfg *config.Config, now time.Time) (*Preview, error) {
	var preview *Preview
	err := access(ctx, paths, cfg, false, func(db *stores) error {
		p, err := db.plan(ctx, cfg, now, Scope{Kind: Expired}, false)
		if err == nil {
			preview = &p.preview
		}
		return err
	})
	return preview, err
}

func (p *planner) group(id string) *Group {
	if p.groups[id] == nil {
		p.groups[id] = &Group{ID: id, Records: map[string]int64{}, Hold: "missing ticket"}
		if p.shared {
			p.groups[id].Hold = "its ticket is on the ticket server"
		}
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
	g.anchor = anchor
	if keep == 0 {
		g.protect("indefinite")
		return
	}
	g.Deadline = anchor.Add(keep)
}

func (p *planner) evaluate(g *Group) {
	at := p.preview.At
	switch p.scope.Kind {
	case Ticket, Chat:
		if g.ID != p.scope.key() && !(g.Status == "attachment" && slices.Contains(p.refs[p.scope.key()], g.ID)) {
			g.protect("outside selection")
		}
	case Age:
		if g.anchor.After(at.Add(-time.Duration(p.scope.Days) * 24 * time.Hour)) {
			g.protect("younger than selection")
		}
	default:
		if at.Before(g.Deadline) {
			g.protect("within retention")
		}
	}
	g.Eligible = g.Hold == ""
}

// A slash cannot occur in a ticket ID. Keep chat and upload keys distinct
// from namespaced forge tickets until references have been resolved.
func (p *planner) finish() {
	for _, g := range p.resolve() {
		g.Early = g.Eligible && p.preview.At.Before(g.Deadline)
		switch {
		case strings.HasPrefix(g.ID, "conversation/"):
			g.ID = strings.Replace(g.ID, "/", ":", 1)
			p.preview.Standalone = append(p.preview.Standalone, g)
		case strings.HasPrefix(g.ID, "upload/"):
			g.ID = strings.Replace(g.ID, "/", ":", 1)
			p.preview.Uploads = append(p.preview.Uploads, g)
		default:
			p.preview.Tickets = append(p.preview.Tickets, g)
		}
	}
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
		p.evaluate(g)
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
