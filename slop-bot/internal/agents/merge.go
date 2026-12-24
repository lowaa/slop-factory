package agents

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// EventMergeAuthorised is recorded when the user authorises a merge.
const EventMergeAuthorised = string(api.EventMergeAuthorised)

// MergeGoAhead is the message an authorisation for prs sends when the user
// gives no text of their own. It names them: the merge guard lets through a
// merge of those pull requests only.
func MergeGoAhead(prs []string) string {
	if len(prs) == 0 {
		return "You're authorised to merge this ticket's work now: merge it as your briefing says. " +
			"slop-bot links no pull request to this ticket on evidence yet, so the go-ahead covers none: " +
			"to merge one, have it linked (`slop-bot ready-to-merge --pr <url>`) and ask again."
	}
	return "You're authorised to merge this ticket's work now: " + strings.Join(prs, ", ") +
		". Merge it as your briefing says. The go-ahead covers only these pull requests: " +
		"name the one you merge by its URL, and ask again for any other."
}

// SaysMerge reports whether a user's tell is the bare go-ahead the design
// names, `slop-bot tell <agent> "merge"`. Only the whole message counts, so
// "don't merge yet" never authorises anything.
func SaysMerge(text string) bool {
	return strings.EqualFold(strings.TrimRight(strings.TrimSpace(text), ".!"), "merge")
}

// IsMergeGoAhead reports whether a user's tell of text to `to` is the bare
// go-ahead: just "merge", to an agent waiting on one (waiting_merge). To an
// agent with a question open, "merge" is its answer (say, to "rebase or
// merge main in?"), not an authorisation.
func (m *Manager) IsMergeGoAhead(ctx context.Context, to, text string) bool {
	if !SaysMerge(text) {
		return false
	}
	a, err := m.resolveAgent(ctx, to)
	return err == nil && m.liveState(a) == state.StateWaitingMerge
}

// liveState is agent a's state as its machine last published it, or as
// its record has it for one this daemon runs no machine for. The record
// may lag the machine (agentstore writes again what failed).
func (m *Manager) liveState(a *state.Agent) state.AgentState {
	if r, ok := m.agentOf(a.ID); ok {
		return r.status.Load().State
	}
	return a.State
}

// AuthoriseMerge records the user's go-ahead to merge the work of to (an
// agent, or a ticket with a live agent), which the merge guard then lets
// through. It is for the pull requests it returns, the ticket's verified
// links now, and is the ticket's until the ticket ends. Only the user may
// give it.
func (m *Manager) AuthoriseMerge(ctx context.Context, p ident.Principal, to string) ([]string, error) {
	if !p.IsUser() {
		return nil, ErrUserOnly
	}
	a, err := m.resolveAgent(ctx, to)
	if err != nil {
		return nil, err
	}
	t, err := m.opts.Tickets.Get(ctx, a.Ticket)
	if err != nil {
		return nil, err
	}
	if m.shouldEnd(t) {
		// Nothing would clear it before a reopen or a reassignment; the
		// guard ignores it anyway.
		return nil, m.noMerge(t)
	}
	prs, err := m.mergeablePRs(ctx, a.Ticket)
	if err != nil {
		return nil, err
	}
	if err := m.opts.State.MergeGrants.Grant(ctx, a.Ticket, state.UserParty, prs); err != nil {
		return nil, err
	}
	// Read again now the grant is written: a ticket that ended since the
	// read above has had its revoke already, which this grant would outlive
	// into a reopen. An end after this read revokes it as usual.
	t, err = m.opts.Tickets.Get(ctx, a.Ticket)
	if err != nil || m.shouldEnd(t) {
		m.revokeMerge(context.WithoutCancel(ctx), a.Ticket)
		if err != nil {
			return nil, err
		}
		return nil, m.noMerge(t)
	}
	m.notices.settle(ctx)
	m.event(ctx, EventMergeAuthorised, a.ID, a.Ticket, nil)
	return prs, nil
}

// mergeablePRs are the pull requests a go-ahead for ticket is for: its
// review links shown to be its own. One linked before there was evidence
// may be another slop-bot's ticket's.
func (m *Manager) mergeablePRs(ctx context.Context, ticket ident.TicketID) ([]string, error) {
	links, err := m.opts.State.Reviews.ForTicket(ctx, ticket)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, l := range links {
		if l.Verified && l.URL != "" {
			out = append(out, l.URL)
		}
	}
	return out, nil
}

// revokeMerge clears a ticket's go-ahead when it ends, so a reopened ticket
// needs a new one.
func (m *Manager) revokeMerge(ctx context.Context, ticket ident.TicketID) {
	if err := m.opts.State.MergeGrants.Revoke(ctx, ticket); err != nil {
		m.opts.Logger.Warn("agents: clearing a merge authorisation", "ticket", ticket, "err", err)
	}
}

// endedTicket lets go of what this machine holds for t, a ticket that has
// ended, by whoever and whether or not an agent is running for it (a
// ticket marked done by hand, or cancelled while its agent is dead, ends no
// agent): its merge go-ahead, so a reopen needs a new one, and its claim,
// so the user's other machines may take it up if it is reopened. It fails
// when it couldn't, for sync to try again.
func (m *Manager) endedTicket(ctx context.Context, t *tickets.Ticket) error {
	if err := m.opts.State.MergeGrants.Revoke(ctx, t.ID); err != nil {
		return err
	}
	// Only an ended ticket settles its debt; one merely stopped keeps it.
	if t.Status.Terminal() {
		if err := m.opts.State.Debts.TicketEnded(ctx, t.ID, t.Status == tickets.StatusDone); err != nil {
			return err
		}
	}
	if t.ClaimedBy != m.opts.Machine {
		return nil
	}
	_, err := m.opts.Tickets.Release(ctx, ident.UserPrincipal(), t.ID, m.opts.Machine)
	return err
}

// ErrTicketEnded refuses a merge go-ahead for a ticket that is done or
// cancelled.
var ErrTicketEnded = errors.New("agents: the ticket has ended")

// noMerge is why t, which shouldEnd, takes no merge go-ahead.
func (m *Manager) noMerge(t *tickets.Ticket) error {
	if !t.Status.Terminal() {
		return fmt.Errorf("%w: ticket %s is assigned to %s", ErrNotAssigned, t.ID, assigneeText(t.AssigneeID))
	}
	return fmt.Errorf("%w: ticket %s is %s", ErrTicketEnded, t.ID, t.Status)
}

// assigneeText names an assignee in a sentence.
func assigneeText(u tickets.UserID) string {
	if u == "" {
		return "no one"
	}
	return string(u)
}

// ApproveWaitingMerge only accepts the wait the user actually saw.
// The live machine can be ahead of its database record. Check both.
func (m *Manager) ApproveWaitingMerge(ctx context.Context, p ident.Principal, a *state.MergeApproval, version string) error {
	if !p.Valid() || !p.IsUser() {
		return ErrUserOnly
	}
	t, err := m.opts.Tickets.Get(ctx, a.Ticket)
	if err != nil {
		return err
	}
	valid := func(t *tickets.Ticket) bool {
		return !m.shouldEnd(t) && t.Status != tickets.StatusDiscussion && !t.AutoMerge && t.Version == version
	}
	if !valid(t) {
		return state.ErrConflict
	}
	runner, live := m.agentOf(a.Agent)
	// Refresh remote tickets before taking the SQLite writer. Check the
	// local projection again before publishing any of the three writes.
	check := func(ctx context.Context) error {
		current, err := m.syncTicket(ctx, a.Ticket)
		if err != nil {
			return err
		}
		if !valid(current) {
			return state.ErrConflict
		}
		if live && runner.status.Load().State != state.StateWaitingMerge {
			return state.ErrConflict
		}
		return nil
	}
	if a.PRs, err = m.mergeablePRs(ctx, a.Ticket); err != nil {
		return err
	}
	if err = m.opts.State.Messages.ApproveMerge(ctx, a, MergeGoAhead(a.PRs), check); err != nil {
		return err
	}
	m.notices.settle(ctx)
	m.event(ctx, EventMergeAuthorised, a.Agent, a.Ticket, nil)
	m.notifyMessage(ctx, a.Agent, a.Ticket, state.UserParty, false)
	return nil
}
