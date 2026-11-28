package backends

import (
	"context"
	"fmt"
	"sync"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// namespaced is a TicketingSystem whose ids are another's, qualified by a
// namespace: slop-bot sees, stores and keys on "<ns>:<id>", and the system
// behind it sees its own ids. An id of any other namespace names no ticket
// here, so state left by another system can't reach this one.
type namespaced struct {
	inner tickets.TicketingSystem
	ns    ident.Namespace

	// The feed is the inner one's, its events' ids qualified on the way.
	events  chan tickets.TicketEvent
	mu      sync.Mutex
	started bool
	stopped bool
	quit    chan struct{}
	done    chan struct{}
}

var _ tickets.TicketingSystem = (*namespaced)(nil)

func newNamespaced(inner tickets.TicketingSystem, ns ident.Namespace) *namespaced {
	return &namespaced{
		inner: inner, ns: ns,
		// Unbuffered, as the inner feed is: what the consumer has taken is
		// what the forwarder has.
		events: make(chan tickets.TicketEvent),
		quit:   make(chan struct{}), done: make(chan struct{}),
	}
}

func (n *namespaced) Start(ctx context.Context, after tickets.Cursor) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.stopped {
		return tickets.ErrStopped
	}
	if n.started {
		return tickets.ErrAlreadyStarted
	}
	// Cursors are opaque: they pass through as the inner system issued them.
	if err := n.inner.Start(ctx, after); err != nil {
		return err
	}
	n.started = true
	go n.forward()
	return nil
}

func (n *namespaced) forward() {
	defer close(n.done)
	defer close(n.events)
	for ev := range n.inner.Events() {
		ev.Ticket = n.ns.Qualify(ev.Ticket)
		ev.By = n.principal(ev.By)
		select {
		case n.events <- ev:
		case <-n.quit:
			return
		}
	}
}

func (n *namespaced) Stop(ctx context.Context) error {
	n.mu.Lock()
	if !n.stopped {
		n.stopped = true
		close(n.quit)
		if !n.started {
			close(n.events)
			close(n.done)
		}
	}
	n.mu.Unlock()
	if err := n.inner.Stop(ctx); err != nil {
		return err
	}
	select {
	case <-n.done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("backends: waiting for the feed to stop: %w", ctx.Err())
	}
}

func (n *namespaced) Events() <-chan tickets.TicketEvent { return n.events }

func (n *namespaced) Health() tickets.FeedHealth { return n.inner.Health() }

func (n *namespaced) Get(ctx context.Context, id ident.TicketID) (*tickets.Ticket, error) {
	native, err := n.native(id)
	if err != nil {
		return nil, err
	}
	return n.ticket(n.inner.Get(ctx, native))
}

func (n *namespaced) List(ctx context.Context, q *tickets.Query) (*tickets.TicketPage, error) {
	if q != nil && len(q.IDs) > 0 {
		native := *q
		native.IDs = nil
		for _, id := range q.IDs {
			if nid, ok := n.ns.Native(id); ok {
				native.IDs = append(native.IDs, nid)
			}
		}
		// Ids all of other namespaces name nothing here; passed on empty,
		// they would be no filter at all.
		if len(native.IDs) == 0 {
			return &tickets.TicketPage{Tickets: []*tickets.Ticket{}}, nil
		}
		q = &native
	}
	page, err := n.inner.List(ctx, q)
	if err != nil {
		return nil, err
	}
	for _, t := range page.Tickets {
		n.qualify(t)
		if err := ident.CheckTicketID(t.ID); err != nil {
			return nil, n.unusable(err)
		}
	}
	return page, nil
}

func (n *namespaced) CountOutstandingAgentCreated(ctx context.Context) (int, error) {
	return n.inner.CountOutstandingAgentCreated(ctx)
}

func (n *namespaced) Blockers(ctx context.Context, id ident.TicketID) (*tickets.BlockerSet, error) {
	native, err := n.native(id)
	if err != nil {
		return nil, err
	}
	set, err := n.inner.Blockers(ctx, native)
	if err != nil {
		return nil, err
	}
	for _, edges := range [][]tickets.BlockerEdge{set.BlockedBy, set.Blocks} {
		for i := range edges {
			edges[i].Ticket.ID = n.ns.Qualify(edges[i].Ticket.ID)
			edges[i].AddedBy = n.principal(edges[i].AddedBy)
		}
	}
	return set, nil
}

func (n *namespaced) Create(ctx context.Context, by ident.Principal, nt *tickets.NewTicket) (*tickets.Ticket, error) {
	nb, err := n.nativePrincipal(by)
	if err != nil {
		return nil, err
	}
	native := *nt
	native.BlockedOn = make([]ident.TicketID, len(nt.BlockedOn))
	for i, b := range nt.BlockedOn {
		if native.BlockedOn[i], err = n.native(b); err != nil {
			return nil, err
		}
	}
	return n.ticket(n.inner.Create(ctx, nb, &native))
}

func (n *namespaced) Update(ctx context.Context, by ident.Principal, id ident.TicketID, change *tickets.TicketChange) (*tickets.Ticket, error) {
	nb, native, err := n.call(by, id)
	if err != nil {
		return nil, err
	}
	return n.ticket(n.inner.Update(ctx, nb, native, change))
}

func (n *namespaced) Assign(ctx context.Context, by ident.Principal, id ident.TicketID, assignee tickets.UserID) (*tickets.Ticket, error) {
	nb, native, err := n.call(by, id)
	if err != nil {
		return nil, err
	}
	return n.ticket(n.inner.Assign(ctx, nb, native, assignee))
}

func (n *namespaced) Comment(ctx context.Context, by ident.Principal, id ident.TicketID, body string) (*tickets.Comment, error) {
	nb, native, err := n.call(by, id)
	if err != nil {
		return nil, err
	}
	c, err := n.inner.Comment(ctx, nb, native, body)
	if err != nil {
		return nil, err
	}
	n.comment(c)
	return c, nil
}

func (n *namespaced) AddBlocker(ctx context.Context, by ident.Principal, ticket, blocker ident.TicketID) (*tickets.BlockerChange, error) {
	return n.editBlockers(ctx, by, ticket, blocker, n.inner.AddBlocker)
}

func (n *namespaced) RemoveBlocker(ctx context.Context, by ident.Principal, ticket, blocker ident.TicketID) (*tickets.BlockerChange, error) {
	return n.editBlockers(ctx, by, ticket, blocker, n.inner.RemoveBlocker)
}

type blockerEdit func(ctx context.Context, by ident.Principal, ticket, blocker ident.TicketID) (*tickets.BlockerChange, error)

func (n *namespaced) editBlockers(ctx context.Context, by ident.Principal, ticket, blocker ident.TicketID, edit blockerEdit) (*tickets.BlockerChange, error) {
	nb, nt, err := n.call(by, ticket)
	if err != nil {
		return nil, err
	}
	bl, err := n.native(blocker)
	if err != nil {
		return nil, err
	}
	change, err := edit(ctx, nb, nt, bl)
	if err != nil {
		return nil, err
	}
	n.qualify(change.Ticket)
	return change, nil
}

func (n *namespaced) Claim(ctx context.Context, by ident.Principal, id ident.TicketID, machine ident.MachineID) (*tickets.Ticket, error) {
	nb, native, err := n.call(by, id)
	if err != nil {
		return nil, err
	}
	return n.ticket(n.inner.Claim(ctx, nb, native, machine))
}

func (n *namespaced) Release(ctx context.Context, by ident.Principal, id ident.TicketID, machine ident.MachineID) (*tickets.Ticket, error) {
	nb, native, err := n.call(by, id)
	if err != nil {
		return nil, err
	}
	return n.ticket(n.inner.Release(ctx, nb, native, machine))
}

// call is a mutating call's principal and ticket as the inner system
// knows them.
func (n *namespaced) call(by ident.Principal, id ident.TicketID) (ident.Principal, ident.TicketID, error) {
	nb, err := n.nativePrincipal(by)
	if err != nil {
		return ident.Principal{}, "", err
	}
	native, err := n.native(id)
	return nb, native, err
}

// native is id as the inner system issued it; an id of another namespace
// names no ticket here.
func (n *namespaced) native(id ident.TicketID) (ident.TicketID, error) {
	native, ok := n.ns.Native(id)
	if !ok {
		return "", fmt.Errorf("%w: ticket %q isn't one of %s's", tickets.ErrNotFound, id, n.ns)
	}
	return native, nil
}

// nativePrincipal is by as the inner system knows it: an agent of a ticket
// of another namespace is an agent of no ticket there.
func (n *namespaced) nativePrincipal(by ident.Principal) (ident.Principal, error) {
	if by.Kind != ident.Agent {
		return by, nil
	}
	native, ok := n.ns.Native(by.Ticket)
	if !ok {
		return ident.Principal{}, fmt.Errorf("%w: %s's ticket isn't one of %s's", tickets.ErrInvalidPrincipal, by, n.ns)
	}
	by.Ticket = native
	return by, nil
}

// principal is p with its ticket qualified.
func (n *namespaced) principal(p ident.Principal) ident.Principal {
	if p.Kind == ident.Agent {
		p.Ticket = n.ns.Qualify(p.Ticket)
	}
	return p
}

func (n *namespaced) ticket(t *tickets.Ticket, err error) (*tickets.Ticket, error) {
	if err != nil {
		return nil, err
	}
	n.qualify(t)
	if err := ident.CheckTicketID(t.ID); err != nil {
		return nil, n.unusable(err)
	}
	return t, nil
}

// unusable is a ticket whose id, qualified, is past what slop-bot can name
// a worktree or branch after: refused when read, loudly, rather than
// failing later at a worktree with an agent half started.
func (n *namespaced) unusable(err error) error {
	return fmt.Errorf("backends: %s issued a ticket id slop-bot can't use: %w", n.ns, err)
}

// qualify rewrites, in place, every ticket id t carries.
func (n *namespaced) qualify(t *tickets.Ticket) {
	t.ID = n.ns.Qualify(t.ID)
	if t.Parent != "" {
		t.Parent = n.ns.Qualify(t.Parent)
	}
	t.CreatedBy = n.principal(t.CreatedBy)
	for i := range t.BlockedBy {
		t.BlockedBy[i].ID = n.ns.Qualify(t.BlockedBy[i].ID)
	}
	for i := range t.Comments {
		n.comment(&t.Comments[i])
	}
}

func (n *namespaced) comment(c *tickets.Comment) {
	c.Ticket = n.ns.Qualify(c.Ticket)
	c.Author = n.principal(c.Author)
}
