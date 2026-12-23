package agents

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/msgfmt"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// EventAskReminded is the user reminded of an ask still open
// agents.ask_reminder_after after it was asked.
const EventAskReminded = string(api.EventAskReminded)

// sweeper is the periodic work no agent asks for: handing back attaches
// whose lease has expired, reminding the user of asks left open, and marking
// notices of what is over read. The
// lease sweep's job is to post a hand-back (what the future agent machine's
// HandBack{Why} event is); it owns no agent, and the hand-back decides what
// becomes of it.
type sweeper struct {
	leases   expiredLeases
	messages reminderStore
	agents   agentReader
	// handBack is Manager.handBack; releaseExpired goes through a closure so
	// it is read at call time.
	handBack       func(ctx context.Context, req *handBackReq) (HandBackOutcome, error)
	releaseExpired func(ctx context.Context, id ident.AgentID, holder string, at time.Time) error
	streaming      func(id ident.AgentID) bool
	// settleNotices is noticeSettler.settle: here it catches what changed
	// while this daemon was down, or without telling it.
	settleNotices func(ctx context.Context)
	event         func(ctx context.Context, typ string, agent ident.AgentID, ticket ident.TicketID, payload any)
	config        *config.Config
	clock         clock.Clock
	logger        *slog.Logger
}

// expiredLeases lists the attaches to hand back (state.Agents).
type expiredLeases interface {
	ExpiredLeases(ctx context.Context, at time.Time) ([]*state.Agent, error)
}

// reminderStore is the asks to remind the user of, and the one write that
// reminds (state.Messages).
type reminderStore interface {
	AsksToRemind(ctx context.Context, before time.Time) ([]*state.Ask, error)
	Remind(ctx context.Context, askID int64, reminder *state.NewMessage) (bool, error)
}

// agentReader reads an agent (state.Agents).
type agentReader interface {
	Get(ctx context.Context, id ident.AgentID) (*state.Agent, error)
}

func (m *Manager) newSweeper(agents *state.Agents, messages *state.Messages) *sweeper {
	return &sweeper{
		leases: agents, messages: messages, agents: agents,
		handBack: m.handBack,
		releaseExpired: func(ctx context.Context, id ident.AgentID, holder string, at time.Time) error {
			return m.handOver.releaseExpired(ctx, id, holder, at)
		},
		streaming: m.slots.streaming,
		event:     m.event, settleNotices: m.notices.settle,
		config: m.cfg(), clock: m.opts.Clock, logger: m.opts.Logger,
	}
}

// every is the sweeper's period: half the attach lease, so an
// expired lease is handed back within half a lease of expiring.
func (s *sweeper) every() time.Duration {
	return max(s.config.Agents.AttachLease.D()/2, 1)
}

// run sweeps leases and reminds of asks on tick until stop. The ticker is
// made by Start, so time a test moves after Start is seen. ctx is the base
// context, so Stop cancels a sweep in flight rather than leaving it writing
// to state.db as the daemon closes it.
func (s *sweeper) run(ctx context.Context, tick clock.Ticker, stop <-chan struct{}, swept chan<- struct{}) {
	defer close(swept)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return
		case <-tick.C():
			s.sweepLeases(ctx)
			s.remindAsks(ctx)
			s.settleNotices(ctx)
		}
	}
}

// sweepLeases hands back every attach whose lease has expired: its CLI
// stopped heartbeating, and didn't reconnect after a daemon restart.
func (s *sweeper) sweepLeases(ctx context.Context) {
	now := s.clock.Now()
	expired, err := s.leases.ExpiredLeases(ctx, now)
	if err != nil {
		s.logger.Warn("agents: listing expired attach leases", "err", err)
		return
	}
	for _, a := range expired {
		if s.streaming(a.ID) {
			continue
		}
		var lost bool
		holder := a.Lease.Holder
		_, err := s.handBack(ctx, &handBackReq{id: a.ID, holder: holder, why: "its attach lease expired",
			release: func(ctx context.Context) error {
				err := s.releaseExpired(ctx, a.ID, holder, now)
				lost = err != nil
				return err
			},
			// A heartbeat or reconnect that beat this sweep wins: looked at
			// once more as the hand-back goes, the machine's step letting the
			// lease go then.
			check: func(ctx context.Context) error {
				err := s.stillExpired(ctx, a.ID, holder, now)
				lost = err != nil
				return err
			}})
		if err != nil && !lost && !errors.Is(err, ErrStopping) {
			s.logger.Warn("agents: handing back an expired attach", "agent", a.ID, "err", err)
		}
	}
}

// errLeaseRenewed is an expired lease renewed, or taken by another, since
// the sweep listed it: the attach stands.
var errLeaseRenewed = errors.New("agents: the attach lease was renewed")

// stillExpired reports whether holder's lease on id is still expired at at.
func (s *sweeper) stillExpired(ctx context.Context, id ident.AgentID, holder string, at time.Time) error {
	a, err := s.agents.Get(ctx, id)
	if err != nil {
		return err
	}
	if a.Lease == nil || a.Lease.Holder != holder || a.Lease.ExpiresAt.After(at) {
		return errLeaseRenewed
	}
	return nil
}

// remindAsks reminds the user, once per ask, of each ask still open
// agents.ask_reminder_after after it was asked. waiting_user isn't stalled,
// so nothing else would bring an unanswered question back to them.
func (s *sweeper) remindAsks(ctx context.Context) {
	if s.config.Agents.AskReminderAfter == 0 {
		return // reminders are off
	}
	now := s.clock.Now()
	asks, err := s.messages.AsksToRemind(ctx, now.Add(-s.config.Agents.AskReminderAfter.D()))
	if err != nil {
		s.logger.Warn("agents: listing asks to remind the user of", "err", err)
		return
	}
	for _, ask := range asks {
		s.remind(ctx, ask, now)
	}
}

func (s *sweeper) remind(ctx context.Context, ask *state.Ask, now time.Time) {
	agent := ident.AgentID(ask.From)
	var ticket ident.TicketID
	if a, err := s.agents.Get(ctx, agent); err == nil {
		ticket = a.Ticket
	}
	how := fmt.Sprintf("`slop-bot tell %s ...` answers it", agent)
	if ask.Permission != nil {
		how = fmt.Sprintf("`slop-bot allow %d` or `slop-bot deny %d [reason]` answers it", ask.ID, ask.ID)
	}
	body := fmt.Sprintf(reminderHead+"%s (ticket %s) asked %s ago and is still waiting for an answer:\n%s\n"+
		"`slop-bot asks` lists the open questions; %s.",
		agent, ticket, now.Sub(ask.CreatedAt).Round(time.Minute), msgfmt.Quote(ask.Body), how)
	// The reminder and its mark are one write, so it goes once per ask.
	reminded, err := s.messages.Remind(ctx, ask.ID, &state.NewMessage{
		From: state.AgentParty(agent), To: state.UserParty, Kind: state.KindSystem, Body: body,
	})
	if err != nil {
		s.logger.Warn("agents: reminding the user of an ask", "ask", ask.ID, "err", err)
		return
	}
	if !reminded {
		return
	}
	s.event(ctx, EventAskReminded, agent, ticket, &api.AskRemindedPayload{Ask: ask.ID})
	// What `inbox --follow` wakes on.
	s.event(ctx, EventUserTold, agent, ticket, &api.UserToldPayload{Body: body})
}
