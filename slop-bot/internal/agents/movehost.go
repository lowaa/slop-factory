package agents

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/hosts"
	"github.com/lowaa/slop-factory/slop-bot/internal/msgfmt"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/worktree"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// A host can let a ticket go to the others that share its tickets: a drained
// host any of them, one in service those the user names (departure.go).
// What the next agent needs has to leave this host first: the branches are
// pushed, and a hand-over goes on the ticket. Only then is the claim
// released, so two hosts never work one ticket, and only then does the
// paused agent end, so a move cut short before that has moved nothing.

// ErrStaysHere is a ticket that can't leave this host, and why.
var ErrStaysHere = errors.New("agents: the ticket stays on this host")

// hostHandoverHeader starts the comment a ticket leaves a host with: the
// next host's kick-off finds it by this (hostHandover).
const hostHandoverHeader = "## Handover from host "

// movedOffReason is why the agent here ended.
const movedOffReason = "its ticket was moved to another host"

// hostMoveEnd bounds waiting for the agent's end: it has no process, so its
// cleanup is all there is of it.
const hostMoveEnd = 2 * time.Minute

// HostMoveRequest is `slop-bot ticket move --off-host`.
type HostMoveRequest struct {
	Ticket ident.TicketID
	// WIP commits and pushes uncommitted work, which otherwise keeps the
	// ticket here.
	WIP bool
	// Timeout cuts its agent's turn short after that long; zero waits for
	// it to end.
	Timeout time.Duration
}

func staysHere(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrStaysHere, fmt.Sprintf(format, args...))
}

// MoveOffHost lets go of a ticket for another host to work. On a host being
// drained its agent is paused already, and the ticket has left when this
// returns. On any other the agent is paused first: the answer then says what
// that waits for (Waits), and an event says how it went.
func (m *Manager) MoveOffHost(ctx context.Context, p ident.Principal, req *HostMoveRequest) (*api.MovedOffHost, error) {
	if !p.IsUser() {
		return nil, ErrUserOnly
	}
	if !m.shared() {
		return nil, staysHere("no other host shares this one's tickets")
	}
	if req.Timeout < 0 {
		return nil, ErrDrainTimeout
	}
	if !m.slots.hostDraining() || m.Leaving(req.Ticket) {
		return m.startLeaving(ctx, req)
	}
	rec, err := m.agentToMove(ctx, req.Ticket, "only a ticket with a paused agent here moves")
	if err != nil {
		return nil, err
	}
	return m.movePaused(ctx, rec, &leaving{m: m, wip: req.WIP})
}

// movePaused is l's move, of the ticket of rec, a paused agent.
func (m *Manager) movePaused(ctx context.Context, rec *state.Agent, l *leaving) (*api.MovedOffHost, error) {
	// The ticket's start place, held to the end: an uncordon meanwhile can't
	// resume the agent, nor start another.
	_, done, err := m.claimStart(ctx, rec.Ticket, rec.Pool)
	if err != nil {
		return nil, err
	}
	defer done()
	// No sync either, which would claim the ticket again as it is let go.
	unlock, err := m.syncLocks.Lock(ctx, rec.Ticket)
	if err != nil {
		return nil, err
	}
	defer unlock()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(m.base, cancel)()
	r, ok := m.agentOf(rec.ID)
	if !ok || !r.move.TryLock() {
		return nil, fmt.Errorf("%w: agent %s is attaching or moving", ErrNotMovable, rec.ID)
	}
	defer r.move.Unlock()
	r.handled(ctx)
	st := r.status.Load()
	if st.Ending || st.Ended {
		return nil, fmt.Errorf("%w: %w: agent %s", ErrNotMovable, ErrAgentFinishing, rec.ID)
	}
	if !st.Parked || st.Resuming {
		return nil, fmt.Errorf("%w: agent %s isn't paused yet (`slop-bot drain --wait`)", ErrNotMovable, rec.ID)
	}
	// Read again: it may have changed while its start settled.
	if rec, err = m.opts.State.Agents.Get(ctx, rec.ID); err != nil {
		return nil, err
	}
	l.r, l.rec = r, rec
	return m.leaveHost(ctx, l)
}

// leaving is one ticket's move off this host.
type leaving struct {
	m   *Manager
	r   *agent
	rec *state.Agent
	wip bool
	// departure is the ticket's, on a host in service: what the host
	// remembers it by. nil on one being drained.
	departure *state.Departure

	ticket *tickets.Ticket
	// waiting are the messages its agent hasn't had.
	waiting []state.Message
	note    *hostNote
	pushed  []api.PushedBranch
}

func (m *Manager) leaveHost(ctx context.Context, l *leaving) (*api.MovedOffHost, error) {
	var err error
	if l.ticket, err = m.opts.Tickets.Get(ctx, l.rec.Ticket); err != nil {
		return nil, err
	}
	if l.departure != nil {
		// As it stands under the ticket's lock: the user may have asked again
		// since the move was taken up.
		d, ok := m.slots.departure(l.ticket.ID)
		if !ok {
			return nil, fmt.Errorf("%w: ticket %s isn't leaving any more", ErrNotMovable, l.ticket.ID)
		}
		*l.departure, l.wip = d, d.WIP
	}
	if l.releasedAlready() {
		// A restart cut the move short after its last step that can fail
		// for good: all is pushed, and the handover posted.
		if err := l.reopen(ctx); err != nil {
			return nil, err
		}
		l.end(context.WithoutCancel(ctx))
		return &api.MovedOffHost{Agent: string(l.rec.ID), Needs: l.ticket.Needs}, nil
	}
	if err := l.mayLeave(ctx); err != nil {
		return nil, err
	}
	if err := l.publish(ctx); err != nil {
		return nil, err
	}
	if err := l.handOver(ctx); err != nil {
		return nil, err
	}
	if err := l.letGo(ctx); err != nil {
		return nil, err
	}
	l.end(context.WithoutCancel(ctx))
	return &api.MovedOffHost{Agent: string(l.rec.ID), Pushed: l.pushed, Needs: l.ticket.Needs, Artifacts: l.note.Artifacts}, nil
}

// releasedAlready reports whether an earlier try got as far as releasing the
// claim.
func (l *leaving) releasedAlready() bool {
	return l.departure != nil && !l.departure.LeftAt.IsZero() && l.ticket.ClaimedBy != l.m.opts.Machine
}

// mayLeave refuses a ticket with something only this host has, or that no
// other could take.
func (l *leaving) mayLeave(ctx context.Context) error {
	m, t := l.m, l.ticket
	if err := hosts.Elsewhere(t, m.opts.Machine); err != nil {
		return err
	}
	switch {
	case m.shouldEnd(t) || l.rec.MovedTo.Harness != "":
		return fmt.Errorf("%w: ticket %s is ending or moving", ErrNotMovable, t.ID)
	case t.ClaimedBy != m.opts.Machine:
		return fmt.Errorf("%w: ticket %s's claim was released, and is being taken back; try again in a moment", ErrNotMovable, t.ID)
	case t.Status == tickets.StatusDiscussion:
		return staysHere("ticket %s is in discussion: resolve it first (`slop-bot discussions resolve %s`)", t.ID, t.ID)
	case m.pinned(t):
		return m.pinnedHere(t.ID)
	}
	if m.flow != nil {
		in, err := m.flow.In(ctx, t.ID)
		if err != nil {
			return err
		}
		if in {
			return staysHere("ticket %s is in the team workflow, which this host keeps", t.ID)
		}
	}
	var err error
	if l.waiting, err = m.unread(ctx, l.rec.ID); err != nil {
		return err
	}
	if slices.ContainsFunc(l.waiting, func(msg state.Message) bool { return msg.Files != nil }) {
		return staysHere("a message waiting for ticket %s's agent has files, which are on this host", t.ID)
	}
	return nil
}

// unread is what others have told agent id and it hasn't had, oldest first:
// queued for it, or left for a TUI agent to read. What slop-bot itself had
// to say was about the agent, and goes with it.
func (m *Manager) unread(ctx context.Context, id ident.AgentID) ([]state.Message, error) {
	msgs, err := m.opts.State.Messages.Pending(ctx, state.AgentParty(id))
	if err != nil {
		return nil, err
	}
	inbox, err := m.opts.State.Messages.AgentInbox(ctx, id)
	if err != nil {
		return nil, err
	}
	for i := range inbox {
		if inbox[i].Status != state.StatusQueued {
			msgs = append(msgs, inbox[i])
		}
	}
	msgs = slices.DeleteFunc(msgs, func(msg state.Message) bool {
		return msg.Kind != state.KindTell && msg.Kind != state.KindAnswer
	})
	slices.SortFunc(msgs, func(a, b state.Message) int { return cmp.Compare(a.ID, b.ID) })
	return msgs, nil
}

func (m *Manager) hostName() string {
	cfg := m.cfg()
	return cfg.Host.EffectiveName()
}

// publish pushes the ticket's branches from each of its worktrees, and
// refuses when something in any would be lost.
func (l *leaving) publish(ctx context.Context) error {
	l.note = &hostNote{Host: l.m.hostName(), From: l.rec}
	var kept []string
	for _, wt := range l.m.worktreesOf(l.rec) {
		p, err := l.m.opts.Worktrees.Publish(ctx, l.rec.Ticket, wt, l.wip)
		if err != nil {
			return fmt.Errorf("agents: pushing ticket %s's work in %s: %w", l.rec.Ticket, wt.Repo, err)
		}
		for _, b := range p.Pushed {
			l.pushed = append(l.pushed, api.PushedBranch{Repo: wt.Repo, Branch: b})
		}
		for _, why := range p.Kept {
			kept = append(kept, fmt.Sprintf("%s (%s): %s", wt.Repo, wt.Path, why.Detail))
			if !l.wip && (why.Kind == worktree.Uncommitted || why.Kind == worktree.Untracked) {
				kept[len(kept)-1] += " (--wip commits and pushes it)"
			}
		}
		w := notedWorktree{Repo: wt.Repo, Remote: p.Remote}
		if d, err := l.m.opts.Worktrees.Describe(ctx, wt); err != nil {
			l.m.opts.Logger.Warn("agents: reading a worktree's state for its handover", "path", wt.Path, "err", err)
		} else {
			w.Branch = d.Branch
		}
		l.note.Worktrees = append(l.note.Worktrees, w)
	}
	if len(kept) > 0 {
		return staysHere("only this host has some of ticket %s's work: %s", l.rec.Ticket, strings.Join(kept, "; "))
	}
	return nil
}

// handOver posts what the next agent is told, as the agent it comes from: its
// words, and those of others it quotes, mustn't read as the user's.
func (l *leaving) handOver(ctx context.Context) error {
	m, n := l.m, l.note
	var err error
	if n.Asks, err = m.opts.State.Messages.OpenAsksFrom(ctx, l.rec.ID); err != nil {
		return err
	}
	// A tool call it wanted allowed goes with it.
	n.Asks = slices.DeleteFunc(n.Asks, func(a *state.Ask) bool { return a.Permission != nil })
	for i := range l.waiting {
		msg := notedMessage{Message: l.waiting[i]}
		if msg.Answers, err = m.opts.State.Messages.AnsweredBy(ctx, msg.ID); err != nil {
			return err
		}
		n.Messages = append(n.Messages, msg)
	}
	// The rest is a help: a part that can't be read is left out, or says so.
	if n.Reviews, err = m.opts.State.Reviews.ForTicket(ctx, l.ticket.ID); err != nil {
		m.opts.Logger.Warn("agents: reading a ticket's reviews for its handover", "ticket", l.ticket.ID, "err", err)
	}
	if store := m.opts.Files.Store; store != nil {
		revs, err := store.List(ctx, ident.UserPrincipal(), string(l.ticket.ID))
		if err != nil {
			m.opts.Logger.Warn("agents: counting a ticket's artifacts for its handover", "ticket", l.ticket.ID, "err", err)
		}
		n.Artifacts = len(revs)
	}
	n.Steps, n.StepsErr = m.steps(ctx, l.rec)
	_, err = m.opts.Tickets.Comment(ctx, ident.AgentPrincipal(l.rec.ID, l.rec.Ticket), l.ticket.ID, n.text())
	if err != nil {
		return fmt.Errorf("agents: posting ticket %s's handover: %w", l.ticket.ID, err)
	}
	return nil
}

// letGo releases the claim, which the other hosts hear of on the feed, then
// has a ticket in progress wait to be started again: no scheduler starts one
// that is. If the second fails the agent is still live here, and its sync
// takes the ticket back.
func (l *leaving) letGo(ctx context.Context) error {
	m, t := l.m, l.ticket
	if d := l.departure; d != nil {
		// Recorded first: a host that comes back between the two mustn't
		// take the ticket for one whose claim it lost.
		d.LeftAt = m.opts.Clock.Now()
		if err := m.opts.State.Settings.SetDeparture(ctx, t.ID, d); err != nil {
			return err
		}
	}
	if _, err := m.opts.Tickets.Release(ctx, ident.UserPrincipal(), t.ID, m.opts.Machine); err != nil {
		return fmt.Errorf("agents: releasing ticket %s: %w", t.ID, err)
	}
	return l.reopen(ctx)
}

func (l *leaving) reopen(ctx context.Context) error {
	m, t := l.m, l.ticket
	if t.Status != tickets.StatusInProgress || hosts.Other(t, m.opts.Machine) != "" {
		return nil
	}
	open := tickets.StatusOpen
	if _, err := m.opts.Tickets.Update(ctx, ident.UserPrincipal(), t.ID, &tickets.TicketChange{Status: &open, IfStatus: &t.Status}); err != nil {
		return fmt.Errorf("agents: reopening ticket %s for another host: %w", t.ID, err)
	}
	return nil
}

// end ends the agent, its worktrees removed: what they had is pushed. A
// message that came since the handover was written can't be on it, so the
// user is told.
func (l *leaving) end(ctx context.Context) {
	m := l.m
	ctx, cancel := withTimeout(ctx, m.opts.Clock, hostMoveEnd)
	defer cancel()
	m.revokeMerge(ctx, l.rec.Ticket)
	l.r.post(agentfsm.End{When: l.r.now(), Reason: movedOffReason, Forced: true})
	l.r.awaitEnd(ctx)
	m.notify.event(ctx, string(api.EventMovedOffHost), l.rec.ID, l.rec.Ticket, l.moved())
	now, err := m.unread(ctx, l.rec.ID)
	if err != nil {
		m.opts.Logger.Warn("agents: reading what came for a moved agent", "agent", l.rec.ID, "err", err)
	}
	for _, msg := range now {
		if slices.ContainsFunc(l.waiting, func(w state.Message) bool { return w.ID == msg.ID }) {
			continue
		}
		m.notify.tellUser(ctx, l.rec.ID, fmt.Sprintf("ticket %s left this host as a message from %s came for its agent, which won't have it:\n%s",
			l.rec.Ticket, msg.From, msgfmt.Quote(msg.Body)))
	}
}

func (l *leaving) moved() *api.MovedOffHostPayload {
	p := &api.MovedOffHostPayload{Pushed: l.pushed, Needs: l.ticket.Needs}
	if l.note != nil {
		p.Artifacts = l.note.Artifacts
	}
	return p
}
