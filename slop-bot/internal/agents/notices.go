package agents

import (
	"context"
	"log/slog"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/msgfmt"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// ticketNotice is a notice to the user of a decision a ticket waits on. The
// settler knows one by its words, so they are written once.
type ticketNotice string

const (
	decisionNotice ticketNotice = " needs a decision"
	mergeNotice    ticketNotice = " is ready to merge"
)

func (n ticketNotice) head(ticket ident.TicketID) string {
	return "ticket " + string(ticket) + string(n)
}

// of is the ticket body is this notice of. It is read from the words, as
// the sender's record may be pruned before its notice is read.
func (n ticketNotice) of(body string) (ident.TicketID, bool) {
	rest, ok := strings.CutPrefix(body, "ticket ")
	if !ok {
		return "", false
	}
	id, _, ok := strings.Cut(rest, string(n))
	return ident.TicketID(id), ok && id != "" && !strings.Contains(id, " ")
}

const reminderHead = "Reminder: agent "

// IsAskReminder reports whether a system notice's body is the reminder of an
// ask, which quotes the ask whole below its first line.
func IsAskReminder(body string) bool { return strings.HasPrefix(body, reminderHead) }

// reminderAsk is how a reminder quotes its ask, whole: another ask's text may
// be part of it.
func reminderAsk(ask string) string {
	return "is still waiting for an answer:\n" + msgfmt.Quote(ask) + "\n`slop-bot asks`"
}

// noticeSettler marks the user's notices of what no longer waits on them
// read. It judges each by how things stand rather than by what ended them,
// so one settled from another host, or by an agent's end, counts too.
type noticeSettler struct {
	messages noticeStore
	agents   liveAgents
	grants   mergeGrants
	tickets  tickets.Lister
	state    func(a *state.Agent) state.AgentState
	logger   *slog.Logger
}

// noticeStore is the user's messages (state.Messages).
type noticeStore interface {
	UnreadNotices(ctx context.Context) ([]state.Notice, error)
	OpenAsks(ctx context.Context) ([]*state.Ask, error)
	ReadClosedAsks(ctx context.Context) error
	MarkRead(ctx context.Context, to state.Party, ids []int64) (int64, error)
}

type liveAgents interface {
	ListLive(ctx context.Context) ([]*state.Agent, error)
}

type mergeGrants interface {
	Granted(ctx context.Context, ticket ident.TicketID) (bool, error)
}

func (m *Manager) newNoticeSettler(agents liveAgents, messages noticeStore, grants mergeGrants) *noticeSettler {
	return &noticeSettler{messages: messages, agents: agents, grants: grants, tickets: m.opts.Tickets,
		state: m.liveState, logger: m.opts.Logger}
}

// settle marks what is settled read. What it can't tell stays unread, for
// the next sweep.
func (s *noticeSettler) settle(ctx context.Context) {
	if err := s.messages.ReadClosedAsks(ctx); err != nil {
		s.warn(ctx, err)
	}
	unread, err := s.messages.UnreadNotices(ctx)
	if err != nil {
		s.warn(ctx, err)
		return
	}
	n := sortNotices(unread)
	var over []int64
	if len(n.reminders) > 0 {
		found, err := s.answered(ctx, n.reminders)
		if err != nil {
			s.warn(ctx, err)
		}
		over = append(over, found...)
	}
	if len(n.tickets) > 0 {
		found, err := s.decided(ctx, n)
		if err != nil {
			s.warn(ctx, err)
		}
		over = append(over, found...)
	}
	if _, err := s.messages.MarkRead(ctx, state.UserParty, over); err != nil {
		s.warn(ctx, err)
	}
}

// sortedNotices are the unread notices that can be settled, by what settles
// them. tickets are those of the decisions and merges.
type sortedNotices struct {
	reminders, decisions, merges []*state.Notice
	tickets                      []ident.TicketID
}

func sortNotices(unread []state.Notice) *sortedNotices {
	out := &sortedNotices{}
	for i := range unread {
		n := &unread[i]
		if n.Kind != state.KindSystem {
			continue
		}
		if IsAskReminder(n.Body) {
			out.reminders = append(out.reminders, n)
		} else if id, ok := decisionNotice.of(n.Body); ok {
			n.Ticket = id
			out.decisions, out.tickets = append(out.decisions, n), append(out.tickets, id)
		} else if id, ok := mergeNotice.of(n.Body); ok {
			n.Ticket = id
			out.merges, out.tickets = append(out.merges, n), append(out.tickets, id)
		}
	}
	return out
}

func (s *noticeSettler) warn(ctx context.Context, err error) {
	if ctx.Err() == nil {
		// Debug: a ticket server that is away fails every sweep, and status
		// says so already.
		s.logger.Debug("agents: settling the user's notices", "err", err)
	}
}

// answered are the reminders whose ask is no longer open.
func (s *noticeSettler) answered(ctx context.Context, reminders []*state.Notice) ([]int64, error) {
	open, err := s.messages.OpenAsks(ctx)
	if err != nil {
		return nil, err
	}
	var over []int64
	for _, n := range reminders {
		stands := false
		for _, a := range open {
			stands = stands || a.From == n.From && strings.Contains(n.Body, reminderAsk(a.Body))
		}
		if !stands {
			over = append(over, n.ID)
		}
	}
	return over, nil
}

// decided are the notices whose ticket has left its discussion or whose merge
// is over.
func (s *noticeSettler) decided(ctx context.Context, sorted *sortedNotices) ([]int64, error) {
	ts, err := tickets.ListAll(ctx, s.tickets, &tickets.Query{IDs: sorted.tickets})
	if err != nil {
		return nil, err
	}
	byID := make(map[ident.TicketID]*tickets.Ticket, len(ts))
	for _, t := range ts {
		byID[t.ID] = t
	}
	var over []int64
	for _, n := range sorted.decisions {
		if t := byID[n.Ticket]; t == nil || t.Status != tickets.StatusDiscussion {
			over = append(over, n.ID)
		}
	}
	if len(sorted.merges) == 0 {
		return over, nil
	}
	list, err := s.agents.ListLive(ctx)
	if err != nil {
		return over, err
	}
	live := make(map[state.Party]*state.Agent, len(list))
	for _, a := range list {
		live[state.AgentParty(a.ID)] = a
	}
	for _, n := range sorted.merges {
		done, err := s.mergeOver(ctx, n, byID[n.Ticket], live[n.From])
		if err != nil {
			return over, err
		}
		if done {
			over = append(over, n.ID)
		}
	}
	return over, nil
}

// mergeOver reports whether the merge n is of no longer waits on the user.
// An agent merely busy again (its own background task woke it) may still be
// waiting, and would say so in the same words: only one that was sent
// something, and took it up, has moved on.
func (s *noticeSettler) mergeOver(ctx context.Context, n *state.Notice, t *tickets.Ticket, a *state.Agent) (bool, error) {
	if t == nil || a == nil || t.AutoMerge || t.Status.Terminal() {
		return true, nil
	}
	if n.Answered && s.state(a) != state.StateWaitingMerge {
		return true, nil
	}
	return s.grants.Granted(ctx, n.Ticket)
}
