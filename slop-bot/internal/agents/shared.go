package agents

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/hosts"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// unreachableRetry is how often new work is looked for while the ticketing
// system is away.
const unreachableRetry = 15 * time.Second

// shared reports whether other hosts work from the same tickets.
func (m *Manager) shared() bool { return m.cfg().Ticketing.Shared() }

// syncShared is the part of sync that only shared tickets need. It returns
// the ticket as it then is, or none when it is another host's by now.
func (m *Manager) syncShared(ctx context.Context, a *state.Agent, t *tickets.Ticket) (*tickets.Ticket, error) {
	if !m.shared() {
		return t, nil
	}
	t, err := m.syncClaim(ctx, a, t)
	if err != nil || t == nil {
		return nil, err
	}
	return t, m.syncDiscussion(ctx, a, t)
}

// workedElsewhere reports whether another host works t; t may be nil, for one that
// couldn't be read.
func (m *Manager) workedElsewhere(t *tickets.Ticket) bool {
	return t != nil && m.shared() && hosts.Other(t, m.opts.Machine) != ""
}

// syncClaim makes sure that a live agent's ticket is this host's to work.
// Its claim can have been released on the server, by someone who took this
// host for dead: it is claimed again, unless another host has it by now, or
// it needs what this one lacks. Then the agent is stopped, since two mustn't
// work one ticket, and no ticket is returned. Its worktrees stay: only they
// have what it hadn't pushed.
func (m *Manager) syncClaim(ctx context.Context, a *state.Agent, t *tickets.Ticket) (*tickets.Ticket, error) {
	if t.ClaimedBy == m.opts.Machine {
		return t, nil
	}
	if d, ok := m.slots.departure(t.ID); ok && !d.LeftAt.IsZero() {
		return nil, nil // let go of, not lost: its move is being finished
	}
	claimed, err := m.opts.Tickets.Claim(ctx, ident.UserPrincipal(), t.ID,
		&tickets.Machine{ID: m.opts.Machine, Provides: m.cfg().Host.Labels()})
	switch {
	case err == nil:
		m.opts.Logger.Warn("agents: claimed again a live agent's ticket, whose claim was released", "ticket", t.ID, "agent", a.ID)
		return claimed, nil
	case errors.Is(err, tickets.ErrUnmetNeeds):
		// It could do no more to its ticket, and no host would start on one
		// in progress.
		m.endKeeping(ctx, a, t, "its ticket was released, and needs another host", fmt.Sprintf(
			"ticket %s's claim was released, and this host can't take it back: %v. Its agent %s here was stopped. "+
				"`slop-bot ticket set %s --status open` has a host that can work it start.", t.ID, err, a.ID, t.ID))
		return nil, nil
	case !errors.Is(err, tickets.ErrClaimed):
		return nil, err
	}
	if t, err = m.opts.Tickets.Get(ctx, t.ID); err != nil {
		return nil, err
	}
	if hosts.Other(t, m.opts.Machine) == "" {
		return nil, fmt.Errorf("ticket %s's claim moved while it was read", t.ID) // tried again
	}
	m.endTaken(ctx, a, t)
	return nil, nil
}

// endTaken stops an agent whose ticket another host has by now.
func (m *Manager) endTaken(ctx context.Context, a *state.Agent, t *tickets.Ticket) {
	host := hosts.Other(t, m.opts.Machine)
	m.endKeeping(ctx, a, t, "the ticket is worked on "+host+" now",
		fmt.Sprintf("ticket %s is worked on %s now, so its agent %s here was stopped.", t.ID, host, a.ID))
}

// endKeeping stops an agent whose ticket isn't this host's any more, telling
// the user. Its worktrees stay.
func (m *Manager) endKeeping(ctx context.Context, a *state.Agent, t *tickets.Ticket, reason, told string) {
	m.revokeMerge(ctx, t.ID)
	m.endNow(ctx, a, agentfsm.End{Forced: true, Keep: true, Reason: reason})
	m.notify.tellUserOnce(ctx, a.ID, told+" Its worktrees are kept, with anything it hadn't pushed: `slop-bot worktrees`.")
}

// syncDiscussion tells an agent how its ticket's discussion was resolved,
// on whichever host the user did it.
func (m *Manager) syncDiscussion(ctx context.Context, a *state.Agent, t *tickets.Ticket) error {
	if in := t.Status == tickets.StatusDiscussion; in || !a.Discussing {
		if in && !a.Discussing {
			return m.opts.State.Agents.SetDiscussing(ctx, a.ID, true)
		}
		return nil
	}
	text := "Your ticket is no longer in discussion: check its comments, then carry on."
	if said, ok := discussionResolution(t.Comments); ok {
		text = resolvedNote + said
	}
	if _, err := m.tell(ctx, &tellReq{from: ident.UserPrincipal(), to: string(a.ID), text: text}); err != nil {
		return err
	}
	return m.opts.State.Agents.SetDiscussing(ctx, a.ID, false)
}

const (
	resolutionHeader = "**Discussion resolved:** "
	resolvedNote     = "Your discussion is resolved: "
)

// discussionResolution is the user's last resolution among a ticket's
// comments (oldest first).
func discussionResolution(comments []tickets.Comment) (string, bool) {
	for i := len(comments) - 1; i >= 0; i-- {
		if said, ok := strings.CutPrefix(comments[i].Body, resolutionHeader); ok && comments[i].Author.IsUser() {
			return said, true
		}
	}
	return "", false
}

// Elsewhere is hosts.ErrElsewhere when another host works the ticket: why
// there is no agent for it here.
func (m *Manager) Elsewhere(ctx context.Context, ticket ident.TicketID) error {
	if !m.shared() {
		return nil
	}
	t, err := m.opts.Tickets.Get(ctx, ticket)
	switch {
	case errors.Is(err, tickets.ErrNotFound):
		return nil
	case err != nil:
		return err
	}
	return hosts.Elsewhere(t, m.opts.Machine)
}

// startDiscussion moves an agent's ticket into discussion. Where hosts share
// tickets the agent is marked first, under the ticket's lock, so no sync
// takes the ticket for one whose discussion is over already, and none finds
// it over with the agent not marked.
func (m *Manager) startDiscussion(ctx context.Context, by ident.Principal, ticket ident.TicketID, comment string) error {
	st := tickets.StatusDiscussion
	change := &tickets.TicketChange{Status: &st, Comment: &comment}
	if !m.shared() {
		_, err := m.opts.Tickets.Update(ctx, by, ticket, change)
		return err
	}
	unlock, err := m.syncLocks.Lock(ctx, ticket)
	if err != nil {
		return err
	}
	defer unlock()
	if err := m.opts.State.Agents.SetDiscussing(ctx, by.Agent, true); err != nil {
		return err
	}
	_, err = m.opts.Tickets.Update(ctx, by, ticket, change)
	if err != nil && !errors.Is(err, tickets.ErrOutcomeUnknown) {
		if err := m.opts.State.Agents.SetDiscussing(context.WithoutCancel(ctx), by.Agent, false); err != nil {
			m.opts.Logger.Warn("agents: unmarking a discussion that didn't open", "agent", by.Agent, "err", err)
		}
	}
	return err
}

// whenReachable waits, with a growing backoff, for the ticketing system to
// be worth asking again, and reports false when ctx ended first.
func (a *agent) whenReachable(ctx context.Context, wait *time.Duration) bool {
	*wait = min(a.outbox.step(*wait), unreachableRetry)
	select {
	case <-a.deps.clock.After(*wait):
		return true
	case <-ctx.Done():
		return false
	}
}

// commentsApart reports whether a ticket's comment is better posted on its
// own than with a status change: GitHub makes them two calls, and one failing
// would leave the issue closed and the agent told that it isn't.
func (m *Manager) commentsApart() bool { return m.opts.RequireAssignment }
