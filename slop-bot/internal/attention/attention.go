// Package attention is what needs the user: the one definition `status`
// and the web page both show, so the two can't disagree about it.
package attention

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/doctor"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Item kinds, in the order items are listed.
const (
	KindQuestion   = "question"
	KindPermission = "permission"
	KindDiscussion = "discussion"
	KindMerge      = "merge"
	KindStalled    = "stalled"
	KindUnassigned = "unassigned"
	// KindCancelledBlocker is a cancelled ticket that unfinished ones still
	// wait on, kept so on purpose or not: they can't start until it is settled.
	KindCancelledBlocker = "cancelled_blocker"
	KindDoctor           = "doctor"

	// These need no decision, so they are in lists of their own.
	KindMessage = "message"
	KindPutOff  = "put_off"
)

// Sources are what Collector reads. It only reads: in particular it
// never marks a message read.
type Sources struct {
	Asks interface {
		OpenAsks(ctx context.Context) ([]*state.Ask, error)
	}
	Notices interface {
		UnreadNotices(ctx context.Context) ([]state.Notice, error)
	}
	Agents interface {
		ListLive(ctx context.Context) ([]*state.Agent, error)
	}
	Grants interface {
		Granted(ctx context.Context, ticket ident.TicketID) (bool, error)
	}
	Tickets interface {
		List(ctx context.Context, q *tickets.Query) ([]*tickets.Ticket, error)
	}
	// Checks are the machine's failing checks; nil when none are run.
	Checks interface {
		Failures() []doctor.Failure
	}
}

// Collector reads what needs the user's attention.
type Collector struct {
	src *Sources
}

// New is a Collector over src.
func New(src *Sources) *Collector { return &Collector{src: src} }

// Collect is every item, questions first, with the unread messages and the
// tickets put off beside them. A
// source that can't be read is an error rather than a shorter list: "nothing
// needs you" must not mean "couldn't tell".
func (c *Collector) Collect(ctx context.Context) (*api.Attention, error) {
	live, err := c.src.Agents.ListLive(ctx)
	if err != nil {
		return nil, fmt.Errorf("attention: %w", err)
	}
	r := &run{out: &api.Attention{Items: []api.AttentionItem{}, Unread: []api.AttentionItem{}, PutOff: []api.AttentionItem{}}, live: live, stalled: map[ident.AgentID]int{}}
	steps := []func(context.Context, *run) error{c.asks, c.discussions, c.merges, c.stalls, c.unassigned, c.cancelledBlockers, c.checks, c.messages}
	for _, step := range steps {
		err := step(ctx, r)
		if errors.Is(err, tickets.ErrUnreachable) {
			// An item, so that the list can't be taken for the whole of it.
			r.away(err)
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("attention: %w", err)
		}
	}
	r.out.Count, r.out.UnreadCount = total(r.out.Items), total(r.out.Unread)
	return r.out, nil
}

func total(items []api.AttentionItem) (n int) {
	for i := range items {
		n += items[i].Count
	}
	return n
}

// run is one Collect's reads so far.
type run struct {
	out  *api.Attention
	live []*state.Agent
	// stalled is each stalled agent's item, by index.
	stalled map[ident.AgentID]int
}

// away adds that what is in the tickets can't be told, once.
func (r *run) away(err error) {
	const check = "tickets, server"
	for i := range r.out.Items {
		if r.out.Items[i].Check == check {
			return
		}
	}
	r.add(&api.AttentionItem{Kind: KindDoctor, Count: 1, Check: check,
		Text: "discussions, merges, and unassigned and held-up tickets can't be told: " + err.Error()})
}

func (r *run) add(it *api.AttentionItem) { r.out.Items = append(r.out.Items, *it) }

func (c *Collector) asks(ctx context.Context, r *run) error {
	asks, err := c.src.Asks.OpenAsks(ctx)
	if err != nil {
		return err
	}
	agents := make(map[ident.AgentID]*state.Agent, len(r.live))
	for _, a := range r.live {
		agents[a.ID] = a
	}
	for _, a := range asks {
		it := api.AttentionItem{Kind: KindQuestion, Count: 1, Agent: string(a.From), Ask: a.ID, Text: a.Body, Since: a.CreatedAt}
		if l, ok := agents[ident.AgentID(a.From)]; ok {
			it.Ticket = string(l.Ticket)
		}
		if a.Permission != nil {
			// The tool's name only: its input is for `asks` to show whole.
			it.Kind, it.Text = KindPermission, "permission to run "+a.Permission.Tool
		}
		r.add(&it)
	}
	return nil
}

func (c *Collector) discussions(ctx context.Context, r *run) error {
	ts, err := c.src.Tickets.List(ctx, &tickets.Query{Statuses: []tickets.Status{tickets.StatusDiscussion}})
	if err != nil {
		return err
	}
	for _, t := range ts {
		r.add(&api.AttentionItem{Kind: KindDiscussion, Count: 1, Ticket: string(t.ID), Text: t.Title, Since: t.UpdatedAt})
	}
	return nil
}

// merges are agents waiting for the user's go-ahead: their ticket has no
// AutoMerge and no grant yet. A ticket in discussion is counted as that.
func (c *Collector) merges(ctx context.Context, r *run) error {
	var waiting []*state.Agent
	var ids []ident.TicketID
	for _, a := range r.live {
		if a.State == state.StateWaitingMerge {
			waiting, ids = append(waiting, a), append(ids, a.Ticket)
		}
	}
	if len(waiting) == 0 {
		return nil
	}
	ts, err := c.src.Tickets.List(ctx, &tickets.Query{IDs: ids})
	if err != nil {
		return err
	}
	byID := make(map[ident.TicketID]*tickets.Ticket, len(ts))
	for _, t := range ts {
		byID[t.ID] = t
	}
	for _, a := range waiting {
		t, ok := byID[a.Ticket]
		if !ok || t.AutoMerge || t.Status.Terminal() || t.Status == tickets.StatusDiscussion {
			continue
		}
		granted, err := c.src.Grants.Granted(ctx, a.Ticket)
		if err != nil {
			return err
		}
		if !granted {
			r.add(&api.AttentionItem{Kind: KindMerge, Count: 1, Agent: string(a.ID), Ticket: string(a.Ticket),
				Text: t.Title, Since: a.StateSince})
		}
	}
	return nil
}

// stalls are agents stalled: each is one item however many times it was
// told, its notices (messages) taking no count of their own.
func (c *Collector) stalls(_ context.Context, r *run) error {
	for _, a := range r.live {
		if a.State == state.StateStalled {
			r.stalled[a.ID] = len(r.out.Items)
			r.add(&api.AttentionItem{Kind: KindStalled, Count: 1, Agent: string(a.ID), Ticket: string(a.Ticket),
				Text: "stalled", Since: a.StateSince})
		}
	}
	return nil
}

// unassigned are agent-filed tickets that no one has taken: with autonomy
// off, nothing else brings them to the user. One they have put off is no
// longer a decision waiting.
func (c *Collector) unassigned(ctx context.Context, r *run) error {
	nobody := tickets.UserID("")
	ts, err := c.src.Tickets.List(ctx, &tickets.Query{Assignee: &nobody})
	if err != nil {
		return err
	}
	for _, t := range ts {
		// One in discussion is counted as that.
		if !t.AgentCreated() || t.Status.Terminal() || t.Status == tickets.StatusDiscussion {
			continue
		}
		it := api.AttentionItem{Kind: KindUnassigned, Count: 1, Ticket: string(t.ID), Text: t.Title, Since: t.CreatedAt}
		if t.PutOff {
			it.Kind, it.Reason = KindPutOff, t.PutOffReason
			r.out.PutOff = append(r.out.PutOff, it)
			continue
		}
		r.add(&it)
	}
	return nil
}

// unfinished are the statuses of tickets that a blocker holds up.
var unfinished = slices.DeleteFunc(tickets.Statuses(), tickets.Status.Terminal)

// cancelledBlockers are read from the tickets each time, so one shows however
// its blocker came to be cancelled (on GitHub, by an older slop-bot), and goes
// once it is settled or no unfinished ticket waits on it.
func (c *Collector) cancelledBlockers(ctx context.Context, r *run) error {
	ts, err := c.src.Tickets.List(ctx, &tickets.Query{Statuses: unfinished})
	if err != nil {
		return err
	}
	at := map[ident.TicketID]int{}
	for _, t := range ts {
		for _, b := range t.BlockedBy {
			if b.Status != tickets.StatusCancelled {
				continue
			}
			i, ok := at[b.ID]
			if !ok {
				i = len(r.out.Items)
				at[b.ID] = i
				r.add(&api.AttentionItem{Kind: KindCancelledBlocker, Count: 1, Ticket: string(b.ID), Text: b.Title})
			}
			r.out.Items[i].Dependents = append(r.out.Items[i].Dependents, string(t.ID))
		}
	}
	return nil
}

// checks are what would stop agents working: a harness signed out, a tool
// gone. Doctor's warnings aren't: some last for good (a CLI newer than the
// tested range), and would keep the count from ever reaching nothing.
func (c *Collector) checks(_ context.Context, r *run) error {
	if c.src.Checks == nil {
		return nil
	}
	for _, f := range c.src.Checks.Failures() {
		r.add(&api.AttentionItem{Kind: KindDoctor, Count: 1, Check: f.Group + ", " + f.Name, Text: f.Detail, Since: f.Since})
	}
	return nil
}

// messages are the user's unread messages, asks aside (they are questions).
// slop-bot's notices that repeat, the same text from the same sender, are
// one item with a count: one notice told 25 times is one thing to look at,
// and a different notice beside it isn't hidden in it. A stalled agent's
// stall notices are its stall's.
func (c *Collector) messages(ctx context.Context, r *run) error {
	ns, err := c.src.Notices.UnreadNotices(ctx)
	if err != nil {
		return err
	}
	type key struct{ from, body string }
	seen := map[key]int{}
	for i := range ns {
		n := &ns[i]
		from := string(n.From)
		if n.From == state.UserParty {
			from = ""
		}
		if n.Kind == state.KindSystem {
			if at, ok := r.stalled[ident.AgentID(from)]; ok && agents.IsStallNotice(ident.AgentID(from), n.Ticket, n.Body) {
				it := &r.out.Items[at]
				it.Messages = append(it.Messages, n.ID)
				it.Text = firstLine(n.Body)
				continue
			}
			k := key{from, n.Body}
			if at, ok := seen[k]; ok {
				it := &r.out.Unread[at]
				it.Count++
				it.Messages = append(it.Messages, n.ID)
				continue
			}
			seen[k] = len(r.out.Unread)
		}
		r.out.Unread = append(r.out.Unread, api.AttentionItem{Kind: KindMessage, Count: 1, Agent: from, Ticket: string(n.Ticket),
			Text: firstLine(n.Body), Messages: []int64{n.ID}, Since: n.CreatedAt})
	}
	return nil
}

// firstLine is the line a list shows: a reminder quotes the whole ask
// below it.
func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}
