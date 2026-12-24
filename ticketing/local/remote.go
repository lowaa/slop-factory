package local

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Projection keeps the local-only fields, graph and journal for a remote
// backend. Only this daemon writes the file. External IDs are immutable,
// including in historical events, across daemon restarts.
type Projection struct{ *System }

type Link struct {
	TicketID   int64
	ExternalID ident.TicketID
	Source     string
	RemoteKey  string
	CreatedAt  time.Time      `bun:"-"`
	UpdatedAt  time.Time      `bun:"-"`
	Closed     tickets.Status `bun:"-"`
}

type remoteIDs struct {
	mu    sync.RWMutex
	byRow map[int64]ident.TicketID
	byID  map[ident.TicketID]Link
}

func (m *remoteIDs) external(n int64) ident.TicketID {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.byRow[n]
}

func (m *remoteIDs) internal(id ident.TicketID) (int64, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if link, ok := m.byID[id]; ok {
		return link.TicketID, nil
	}
	return 0, fmt.Errorf("%w: ticket %q", tickets.ErrNotFound, id)
}

func (p *Projection) Link(id ident.TicketID) (Link, bool) {
	m := p.remote
	m.mu.RLock()
	defer m.mu.RUnlock()
	link, ok := m.byID[id]
	return link, ok
}

func OpenProjection(ctx context.Context, opts *Options) (*Projection, error) {
	s, err := Open(ctx, opts)
	if err != nil {
		return nil, err
	}
	var links []Link
	if err := s.db.Reader().NewRaw("SELECT * FROM remote_tickets").Scan(ctx, &links); err != nil {
		return nil, errors.Join(err, s.Close())
	}
	s.remote = &remoteIDs{byRow: map[int64]ident.TicketID{}, byID: map[ident.TicketID]Link{}}
	for _, l := range links {
		s.remote.byRow[l.TicketID] = l.ExternalID
		s.remote.byID[l.ExternalID] = l
	}
	return &Projection{s}, nil
}

// Import binds the external identity in the same transaction that creates
// the ticket and its events. Readers can see the row as soon as COMMIT
// returns, even before AfterCommit callbacks run.
func (p *Projection) Import(ctx context.Context, by ident.Principal, nt *tickets.NewTicket, link Link) (*tickets.Ticket, error) {
	if err := tickets.CheckNew(by, &p.cfg, nt); err != nil {
		return nil, err
	}
	m := p.remote
	locked := false
	err := p.write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		id, err := p.create(ctx, tx, by, nt)
		if err != nil {
			return err
		}
		link.TicketID = id
		if !link.CreatedAt.IsZero() {
			_, err = tx.NewRaw("UPDATE tickets SET created_at=?, updated_at=?, status=? WHERE id=?", sqlitex.Nanos.Encode(link.CreatedAt), sqlitex.Nanos.Encode(link.UpdatedAt), link.initialStatus(nt), id).Exec(ctx)
			if err != nil {
				return err
			}
		}
		if _, err = tx.NewRaw("INSERT INTO remote_tickets (ticket_id, external_id, source, remote_key) VALUES (?, ?, ?, ?)", id, link.ExternalID, link.Source, link.RemoteKey).Exec(ctx); err != nil {
			return err
		}
		m.mu.Lock()
		locked = true
		return nil
	})
	if locked {
		if err == nil {
			m.byRow[link.TicketID] = link.ExternalID
			m.byID[link.ExternalID] = link
		}
		m.mu.Unlock()
	}
	if err != nil {
		return nil, err
	}
	return p.Get(ctx, link.ExternalID)
}

// Delete is System.Delete for a projected ticket, which also forgets its
// remote name: a link left in memory would have the next sync reconcile a
// ticket that is gone, rather than import the issue afresh.
func (p *Projection) Delete(ctx context.Context, by ident.Principal, id ident.TicketID, opts *tickets.DeleteOptions) error {
	if err := p.System.Delete(ctx, by, id, opts); err != nil {
		return err
	}
	m := p.remote
	m.mu.Lock()
	defer m.mu.Unlock()
	if link, ok := m.byID[id]; ok {
		delete(m.byRow, link.TicketID)
		delete(m.byID, id)
	}
	return nil
}

func (l *Link) initialStatus(nt *tickets.NewTicket) tickets.Status {
	if l.Closed.Terminal() {
		return l.Closed
	}
	return tickets.InitialStatus(nt)
}

// Snapshot contains only fields the remote system is allowed to supply.
// In particular, no text on an issue can grant permission to merge.
type Snapshot struct {
	ID          ident.TicketID
	Title, Body string
	Assignee    tickets.UserID
	Closed      tickets.Status
}

func (snap *Snapshot) apply(cur *tickets.Ticket) *tickets.Ticket {
	next := *cur
	next.Title, next.Body, next.AssigneeID = snap.Title, snap.Body, snap.Assignee
	if cur.Title != snap.Title || cur.Body != snap.Body || (cur.AssigneeID != "" && cur.AssigneeID != snap.Assignee) || (cur.Status.Terminal() && !snap.Closed.Terminal()) {
		next.AutoMerge = false
	}
	if snap.Closed.Terminal() {
		next.Status = snap.Closed
	} else if cur.Status.Terminal() || cur.AssigneeID != snap.Assignee {
		next.Status = tickets.StatusPreparing
	}
	tickets.DropPutOff(&next)
	return &next
}

func (p *Projection) Reconcile(ctx context.Context, snap *Snapshot) error {
	n, err := p.parseID(snap.ID)
	if err != nil {
		return err
	}
	return p.write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		cur, err := p.loadTicket(ctx, tx, n, false)
		if err != nil {
			return err
		}
		next := snap.apply(cur)
		if tickets.SameEditable(cur, next) && cur.AssigneeID == next.AssigneeID {
			return nil
		}
		return p.writeChange(ctx, tx, &actor{by: ident.UserPrincipal()}, n, cur, next)
	})
}

// BindSources pins the meaning of existing IDs. A config edit must never
// give an unrelated issue the old one's agent, worktrees or merge grant.
func (p *Projection) BindSources(ctx context.Context, user string, sources map[string]string) error {
	return p.write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		for name, source := range sources {
			_, err := tx.NewRaw("INSERT INTO remote_sources(name, source, account) VALUES (?, ?, ?) ON CONFLICT DO NOTHING", name, source, user).Exec(ctx)
			if err != nil {
				return err
			}
			var match bool
			if err := tx.NewRaw("SELECT EXISTS(SELECT 1 FROM remote_sources WHERE name=? AND source=? AND account=?)", name, source, user).Scan(ctx, &match); err != nil {
				return err
			}
			if !match {
				return fmt.Errorf("remote ticket source %q (%s) conflicts with an existing project, name or account", name, source)
			}
		}
		var used []struct{ Name, Source string }
		if err := tx.NewRaw("SELECT name, source FROM remote_sources WHERE source IN (SELECT source FROM remote_tickets)").Scan(ctx, &used); err != nil {
			return err
		}
		for _, r := range used {
			if sources[r.Name] != r.Source {
				return fmt.Errorf("restore repository %q (%s) to access its existing tickets", r.Name, r.Source)
			}
		}
		return nil
	})
}

// UpdateWithComment records attribution with the edit, so a combined
// status change and comment has exactly one event on the local feed.
func (p *Projection) UpdateWithComment(ctx context.Context, ch *tickets.TicketChange, posted *tickets.Comment) (*tickets.Ticket, error) {
	t, err := p.applyUpdate(ctx, posted.Author, posted.Ticket, &edit{change: ch, posted: posted})
	if err != nil {
		return nil, err
	}
	t.Comments = append(t.Comments, *posted)
	return t, nil
}

func recordComment(ctx context.Context, tx *sqlitex.Tx, a *actor, n int64, key string) error {
	_, err := tx.NewRaw("INSERT INTO remote_comments (ticket_id, remote_key, author_agent, author_ticket) VALUES (?, ?, ?, ?)", n, key, a.agent, a.ticket).Exec(ctx)
	return err
}

func (p *Projection) NoteComment(ctx context.Context, by ident.Principal, id ident.TicketID, key string) error {
	n, err := p.parseID(id)
	if err != nil {
		return err
	}
	return p.write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		a, err := p.actorFor(ctx, tx, by)
		if err != nil {
			return err
		}
		err = recordComment(ctx, tx, a, n, key)
		if err != nil {
			return err
		}
		return p.event(ctx, tx, a, tickets.EventCommented, n)
	})
}

// Checkpoint returns the last successful scan of one source. A failed scan must replay all its pages,
// even if the next attempt is in a new daemon.
func (p *Projection) Checkpoint(ctx context.Context, source string) (time.Time, error) {
	var seconds int64
	err := p.db.Reader().NewRaw("SELECT since_seconds FROM remote_sources WHERE source=?", source).Scan(ctx, &seconds)
	if seconds == 0 || err != nil {
		return time.Time{}, err
	}
	return time.Unix(seconds, 0), nil
}

func (p *Projection) SaveCheckpoint(ctx context.Context, source string, since time.Time) error {
	return p.write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		_, err := tx.NewRaw("UPDATE remote_sources SET since_seconds=? WHERE source=?", since.Unix(), source).Exec(ctx)
		return err
	})
}

func (p *Projection) CommentAuthors(ctx context.Context, id ident.TicketID) (map[string]ident.Principal, error) {
	n, err := p.parseID(id)
	if err != nil {
		return nil, err
	}
	var rows []struct {
		RemoteKey    string
		AuthorAgent  *string
		AuthorTicket *int64
	}
	if err := p.db.Reader().NewRaw("SELECT remote_key, author_agent, author_ticket FROM remote_comments WHERE ticket_id=?", n).Scan(ctx, &rows); err != nil {
		return nil, err
	}
	authors := make(map[string]ident.Principal, len(rows))
	for _, row := range rows {
		authors[row.RemoteKey] = p.principalOf(row.AuthorAgent, row.AuthorTicket)
	}
	return authors, nil
}

// CheckCycle runs the same reachability query as addBlocker before a
// remote mutation. The adapter serializes graph edits around both calls.
func (p *Projection) CheckCycle(ctx context.Context, id, other ident.TicketID) error {
	t, err := p.parseID(id)
	if err != nil {
		return err
	}
	b, err := p.parseID(other)
	if err != nil {
		return err
	}
	reaches, err := waitsOnTransitively(ctx, p.db.Reader(), b, t)
	if reaches || id == other {
		return tickets.ErrCycle
	}
	return err
}

// Edge is a ticket waiting on another.
type Edge struct{ Ticket, Blocker ident.TicketID }

// EdgeMoves is what a write would do to the graph.
type EdgeMoves struct{ Lifted, Added []Edge }

// errTried rolls a tried write back.
var errTried = errors.New("local: only tried")

// TryUpdate judges an Update as making it would, and says which edges it
// would move, for the adapter to move them on the remote first. It leaves
// nothing behind, and a write its request id says was made moves none.
func (p *Projection) TryUpdate(ctx context.Context, by ident.Principal, id ident.TicketID, change *tickets.TicketChange) (*EdgeMoves, error) {
	return p.try(ctx, id, func(ctx context.Context, tx *sqlitex.Tx, n int64) error {
		return p.updateOnce(ctx, tx, by, n, &edit{change: change})
	})
}

// TryChangeWorkflow is TryUpdate for ChangeWorkflow.
func (p *Projection) TryChangeWorkflow(ctx context.Context, by ident.Principal, id ident.TicketID, change *tickets.WorkflowChange) (*EdgeMoves, error) {
	return p.try(ctx, id, func(ctx context.Context, tx *sqlitex.Tx, n int64) error {
		_, err := p.changeWorkflowOnce(ctx, tx, by, id, n, change)
		return err
	})
}

func (p *Projection) try(ctx context.Context, id ident.TicketID, do func(ctx context.Context, tx *sqlitex.Tx, n int64) error) (*EdgeMoves, error) {
	n, err := p.parseID(id)
	if err != nil {
		return nil, err
	}
	moves := &EdgeMoves{}
	err = p.write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		before, err := p.graph(ctx, tx)
		if err != nil {
			return err
		}
		if err := do(ctx, tx, n); err != nil {
			return err
		}
		after, err := p.graph(ctx, tx)
		if err != nil {
			return err
		}
		moves.Lifted, moves.Added = without(before, after), without(after, before)
		return errTried
	})
	if !errors.Is(err, errTried) {
		return nil, err
	}
	return moves, nil
}

func (p *Projection) graph(ctx context.Context, tx *sqlitex.Tx) ([]Edge, error) {
	var rows []blockerRow
	if err := tx.NewSelect().Model(&rows).Order("ticket_id", "blocker_id").Scan(ctx); err != nil {
		return nil, fmt.Errorf("local: reading blockers: %w", err)
	}
	return sqlitex.MapRows(rows, func(r *blockerRow) Edge { return Edge{p.ticketID(r.TicketID), p.ticketID(r.BlockerID)} }), nil
}

func without(edges, those []Edge) []Edge {
	have := make(map[Edge]bool, len(those))
	for _, e := range those {
		have[e] = true
	}
	return slices.DeleteFunc(slices.Clone(edges), func(e Edge) bool { return have[e] })
}
