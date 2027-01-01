package agents

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/lowaa/go-statechart/chartactor"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/forge"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/teamflow"
	"github.com/lowaa/slop-factory/slop-bot/internal/worktree"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// own returns the calling agent: verbs act on the caller's own ticket only.
func (m *Manager) own(p ident.Principal) (*agent, error) {
	if p.IsUser() || !p.Valid() {
		return nil, fmt.Errorf("%w: run it as the agent, from its session", ErrNotYourTicket)
	}
	r, ok := m.runner(p.Agent)
	if !ok {
		return nil, fmt.Errorf("%w: agent %s isn't running", ErrNoLiveAgent, p.Agent)
	}
	return r, nil
}

// Ask is `slop-bot ask`. It returns at once: the agent carries on with what
// doesn't depend on the answer, and is waiting_user once its turn ends.
func (m *Manager) Ask(ctx context.Context, p ident.Principal, question string, options []string, recommend string) (*state.Ask, error) {
	return m.verbs.ask(ctx, p, question, options, recommend)
}

// discussionHeader opens the comment Discuss leaves; DiscussionDecision
// finds it again by this text.
const discussionHeader = "**Discussion: a risky decision needs review.**"

// DiscussionDecision is the newest request for review among a ticket's
// comments (oldest first), or "" when there is none.
func DiscussionDecision(comments []tickets.Comment) string {
	for i := len(comments) - 1; i >= 0; i-- {
		if strings.HasPrefix(comments[i].Body, discussionHeader) {
			return comments[i].Body
		}
	}
	return ""
}

// Discuss is `slop-bot discuss`: a risky decision for human review. The
// ticket goes into discussion, the decision goes on it, and the agent waits.
func (m *Manager) Discuss(ctx context.Context, p ident.Principal, decision string, options []string, recommend string) error {
	return m.verbs.discuss(ctx, p, decision, options, recommend)
}

// ResolveDiscussion is `slop-bot discussions resolve`, the user's answer.
// The ticket goes back to being refined or worked, and the agent is told.
func (m *Manager) ResolveDiscussion(ctx context.Context, p ident.Principal, ticket ident.TicketID, resolution string) error {
	return m.verbs.resolveDiscussion(ctx, p, ticket, resolution, "")
}

// ReadyToMerge is `slop-bot ready-to-merge`, for a ticket without AutoMerge.
func (m *Manager) ReadyToMerge(ctx context.Context, p ident.Principal, pr string) error {
	return m.verbs.readyToMerge(ctx, p, pr)
}

// reviewLinks are what the ready-to-merge note links: the review checked
// against the ticket, else its stored open reviews that are shown to be its
// own, else the URL as the agent gave it (it couldn't be checked now). A
// link stored before there was evidence may be another slop-bot's ticket's.
func reviewLinks(checked *state.Review, stored []state.Review, given string) []string {
	if checked != nil {
		return []string{checked.URL}
	}
	var out []string
	for _, r := range stored {
		if r.Verified && r.State == string(forge.StateOpen) {
			out = append(out, r.URL)
		}
	}
	if len(out) == 0 && given != "" {
		out = []string{given}
	}
	return out
}

func linksSuffix(links []string) string {
	if len(links) == 0 {
		return ""
	}
	return " (" + strings.Join(links, ", ") + ")"
}

// ErrCantFinish is `done` refused: the ticket can't reach done from where it
// is, so the agent hears why at once rather than being ended with the
// ticket left behind.
var ErrCantFinish = errors.New("agents: the ticket can't be marked done")

// Done is `slop-bot done`: the agent judges the ticket's goal met. It
// finishes when the current turn ends. It is refused now for a ticket that
// couldn't get there: one in discussion (the user resolves that first), or
// one whose work hasn't started and is blocked.
func (m *Manager) Done(ctx context.Context, p ident.Principal, summary string) error {
	return m.verbs.done(ctx, p, summary)
}

// canFinish says whether t can get to done. Work under way can finish while
// blocked, except in the team workflow, which holds a blocked ticket back.
func canFinish(t *tickets.Ticket, inWorkflow bool) error {
	switch t.Status {
	case tickets.StatusInProgress:
		if inWorkflow && len(t.BlockedBy) > 0 {
			return fmt.Errorf("%w: %s is blocked by %s; unblock it before finishing", ErrCantFinish, t.ID, refs(t.BlockedBy))
		}
		return nil
	case tickets.StatusPreparing, tickets.StatusOpen:
		if len(t.BlockedBy) > 0 {
			return fmt.Errorf("%w: %s is blocked by %s, and its work can't start until they are done", ErrCantFinish, t.ID, refs(t.BlockedBy))
		}
		return nil
	case tickets.StatusDiscussion:
		return fmt.Errorf("%w: %s is in discussion, which only the user resolves", ErrCantFinish, t.ID)
	}
	return fmt.Errorf("%w: %s is %s", ErrCantFinish, t.ID, t.Status)
}

// SetNote is `slop-bot status set`, the agent's progress note.
func (m *Manager) SetNote(ctx context.Context, p ident.Principal, note string) error {
	return m.verbs.setNote(ctx, p, note)
}

// agentVerbs is what the agent verbs (`slop-bot ask`, `done` and the rest)
// do for the calling agent. Each verb's effect on how the agent's turn
// settles is one declaration it posts (declare), which is the future agent
// machine's Declare{Decl, Summary} event. Their other writes are the
// verb's own record (the ask, the ticket's comment and status, the
// progress note), none of which is the agent's state.
type agentVerbs struct {
	tickets      verbTickets
	messages     askStore
	agents       verbAgents
	own          func(p ident.Principal) (*agent, error)
	declare      func(ctx context.Context, r *agent, d agentfsm.Declared, summary string) error
	tellUserOnce func(ctx context.Context, from ident.AgentID, body string)
	event        func(ctx context.Context, typ string, agent ident.AgentID, ticket ident.TicketID, payload any)
	tell         func(ctx context.Context, req *tellReq) (*state.Message, error)
	reviews      Reviews
	// startDiscussion, shared and syncNow are the Manager's.
	startDiscussion func(ctx context.Context, by ident.Principal, ticket ident.TicketID, comment string) error
	shared          func() bool
	syncNow         func(ctx context.Context, ticket ident.TicketID)
	// workflow says which tickets are in the team workflow.
	workflow *teamflow.Membership
}

// Reviews finds and keeps tickets' reviews on their forges
// (reviews.Service). None of its calls fails a verb: a repo whose forge
// can't be asked has no review.
type Reviews interface {
	// Check is url's review when it is the ticket's, stored;
	// reviews.ErrMismatch when it isn't; nil, nil when it can't be told.
	Check(ctx context.Context, ticket ident.TicketID, url string) (*state.Review, error)
	// PullRequest is url's review with its body and closing issues, when it
	// is the ticket's; reviews.ErrMismatch when it isn't; nil, nil when it
	// can't be told.
	PullRequest(ctx context.Context, ticket ident.TicketID, url string) (*forge.Review, error)
	// Refresh looks the ticket's reviews up now, and returns them stored.
	Refresh(ctx context.Context, ticket ident.TicketID) []state.Review
	// RefreshSoon looks them up in the background, at most so often.
	RefreshSoon(ticket ident.TicketID)
}

// noReviews is Reviews for a manager given none: no ticket has a review.
type noReviews struct{}

func (noReviews) Check(context.Context, ident.TicketID, string) (*state.Review, error) {
	return nil, nil
}
func (noReviews) PullRequest(context.Context, ident.TicketID, string) (*forge.Review, error) {
	return nil, nil
}
func (noReviews) Refresh(context.Context, ident.TicketID) []state.Review { return nil }
func (noReviews) RefreshSoon(ident.TicketID)                             {}

// verbTickets is the ticketing system's calls the verbs make
// (tickets.TicketingSystem).
type verbTickets interface {
	Get(ctx context.Context, id ident.TicketID) (*tickets.Ticket, error)
	Update(ctx context.Context, by ident.Principal, id ident.TicketID, change *tickets.TicketChange) (*tickets.Ticket, error)
	Comment(ctx context.Context, by ident.Principal, id ident.TicketID, body string) (*tickets.Comment, error)
}

// askStore queues an agent's question (state.Messages).
type askStore interface {
	Ask(ctx context.Context, n *state.NewAsk) (*state.Ask, error)
}

// verbAgents is the agent state the verbs touch (state.Agents).
type verbAgents interface {
	WatchReviews(ctx context.Context, id ident.AgentID, urls []string) error
	SetProgressNote(ctx context.Context, id ident.AgentID, note string) error
	LiveForTicket(ctx context.Context, ticket ident.TicketID) (*state.Agent, error)
}

func (m *Manager) newAgentVerbs(agents *state.Agents, messages *state.Messages) *agentVerbs {
	return &agentVerbs{
		tickets: m.opts.Tickets, messages: messages, agents: agents,
		own: m.own, declare: m.declare, tellUserOnce: m.notify.tellUserOnce, event: m.notify.event, tell: m.tell,
		reviews: m.opts.Reviews, startDiscussion: m.startDiscussion, shared: m.shared, syncNow: m.syncNow,
		workflow: m.flow,
	}
}

func (v *agentVerbs) ask(ctx context.Context, p ident.Principal, question string, options []string, recommend string) (*state.Ask, error) {
	r, err := v.own(p)
	if err != nil {
		return nil, err
	}
	ask, err := v.messages.Ask(ctx, &state.NewAsk{From: r.id, Question: question, Options: options, Recommendation: recommend})
	if errors.Is(err, state.ErrEnded) {
		// It ended after own found it: nothing will answer.
		return nil, fmt.Errorf("%w: agent %s has ended", ErrNoLiveAgent, r.id)
	}
	if err != nil {
		return nil, err
	}
	_ = v.declare(ctx, r, agentfsm.DeclAsk, "") // the ask is stored: its settle reads it
	v.event(ctx, EventAsked, r.id, r.ticket, &api.AskedPayload{Question: question})
	return ask, nil
}

func (v *agentVerbs) discuss(ctx context.Context, p ident.Principal, decision string, options []string, recommend string) error {
	r, err := v.own(p)
	if err != nil {
		return err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n\n%s\n", discussionHeader, decision)
	for i, o := range options {
		fmt.Fprintf(&b, "\n%d. %s", i+1, o)
	}
	if recommend != "" {
		fmt.Fprintf(&b, "\n\nRecommendation: %s", recommend)
	}
	// One write: a discussion without its decision would wait on a person
	// who can't see what to decide.
	if err := v.startDiscussion(ctx, p, r.ticket, b.String()); err != nil {
		return err
	}
	// The ticket's discussion is what its settle reads: what was declared
	// before it no longer stands.
	_ = v.declare(ctx, r, agentfsm.DeclNone, "")
	v.tellUserOnce(ctx, r.id, fmt.Sprintf("%s: `slop-bot discussions`", decisionNotice.head(r.ticket)))
	return nil
}

func (m *Manager) ResolveCurrentDiscussion(ctx context.Context, p ident.Principal, ticket ident.TicketID, version, resolution string) error {
	if version == "" || !p.Valid() {
		return state.ErrConflict
	}
	return m.verbs.resolveDiscussion(ctx, p, ticket, resolution, version)
}

func (v *agentVerbs) resolveDiscussion(ctx context.Context, p ident.Principal, ticket ident.TicketID, resolution, version string) error {
	if !p.IsUser() {
		return ErrUserOnly
	}
	t, err := v.tickets.Get(ctx, ticket)
	if err != nil {
		return err
	}
	var expected *string
	if version != "" {
		expected = &version
	}
	if t.Status != tickets.StatusDiscussion {
		return fmt.Errorf("%w: ticket %s is %s", ErrNotInDiscussion, ticket, t.Status)
	}
	// Conditional on the discussion read above, with its comment in the same
	// write: a ticket that left the discussion meanwhile (cancelled, say)
	// mustn't be reopened by a resolution for it.
	back, inDiscussion, comment := tickets.StatusOpen, tickets.StatusDiscussion, resolutionHeader+resolution
	if _, err := v.tickets.Update(ctx, p, ticket, &tickets.TicketChange{Status: &back, IfStatus: &inDiscussion, IfVersion: expected, Comment: &comment}); err != nil {
		return err
	}
	if v.shared() {
		// Its agent may be another host's: each host tells its own.
		v.syncNow(ctx, ticket)
		return nil
	}
	a, err := v.agents.LiveForTicket(ctx, ticket)
	if err != nil {
		return nil // no agent: the ticket is open, and the scheduler will start one
	}
	// The user's word, but on the discussion only: it mustn't close an
	// unrelated question the agent is waiting on.
	_, err = v.tell(ctx, &tellReq{from: p, to: string(a.ID), text: resolvedNote + resolution})
	return err
}

func (v *agentVerbs) readyToMerge(ctx context.Context, p ident.Principal, pr string) error {
	r, err := v.own(p)
	if err != nil {
		return err
	}
	t, err := v.tickets.Get(ctx, r.ticket)
	if err != nil {
		return err
	}
	if t.AutoMerge {
		return ErrHasAutoMerge
	}
	// Found first, so the review the agent names is the one kept, not
	// another of the ticket's branches.
	stored := v.reviews.Refresh(ctx, r.ticket)
	var checked *state.Review
	if pr != "" {
		if checked, err = v.reviews.Check(ctx, r.ticket, pr); err != nil {
			return err
		}
	}
	links := reviewLinks(checked, stored, pr)
	note := "Ready to merge."
	if len(links) > 0 {
		note += " " + strings.Join(links, " ")
	}
	if _, err := v.tickets.Comment(ctx, p, r.ticket, note); err != nil {
		return err
	}
	// A URL that couldn't be checked is safe to watch: each poll checks it
	// again, and says nothing until it is shown to be the ticket's.
	watch := links
	// A declaration made again after a notice must not start an endless
	// loop for a review the agent already knows is closed.
	if checked != nil && checked.State != string(forge.StateOpen) {
		watch = nil
	}
	if err := v.agents.WatchReviews(ctx, r.id, watch); err != nil {
		return err
	}
	if err := v.declare(ctx, r, agentfsm.DeclMerge, ""); err != nil {
		return err
	}
	v.tellUserOnce(ctx, r.id, fmt.Sprintf("%s%s: `slop-bot tell %s merge` when it should", mergeNotice.head(r.ticket), linksSuffix(links), r.id))
	return nil
}

func (v *agentVerbs) done(ctx context.Context, p ident.Principal, summary string) error {
	r, err := v.own(p)
	if err != nil {
		return err
	}
	t, err := v.tickets.Get(ctx, r.ticket)
	if err != nil {
		return err
	}
	inWorkflow, err := v.workflow.In(ctx, t.ID)
	if err != nil {
		return err
	}
	if err := canFinish(t, inWorkflow); err != nil {
		return err
	}
	// The ticket's last word on its reviews: once it ends, nothing looks
	// them up again.
	v.reviews.Refresh(ctx, r.ticket)
	return v.declare(ctx, r, agentfsm.DeclDone, summary)
}

func (v *agentVerbs) setNote(ctx context.Context, p ident.Principal, note string) error {
	r, err := v.own(p)
	if err != nil {
		return err
	}
	if err := v.agents.SetProgressNote(ctx, r.id, note); err != nil {
		return err
	}
	// A note is the agent's progress, often a review opened.
	v.reviews.RefreshSoon(r.ticket)
	return nil
}

// declare tells the agent's machine what it says it is doing at its turn's
// end (or its hand-back, declared from inside a TUI): kept with its state
// in state.db, so it holds across a restart.
// Durable: what it follows (an ask stored, a discussion opened) has been
// written, and a declaration withdrawn as its caller goes would leave one
// made before it (done) to settle the turn.
func (m *Manager) declare(ctx context.Context, a *agent, d agentfsm.Declared, summary string) error {
	return a.fire(ctx, agentfsm.Declare{When: a.now(), Decl: d, Summary: summary}, chartactor.Durable())
}

// removalAdvice is how to remove a worktree Cleanup kept, once the person
// has looked: `slop-bot worktrees clean --force` takes a locked one too, but
// refuses one holding another worktree, whose files it would delete.
func removalAdvice(ticket ident.TicketID, res *worktree.CleanupResult) string {
	clean := fmt.Sprintf("`slop-bot worktrees clean %s` removes it once nothing in it is at risk, "+
		"and `slop-bot worktrees clean %s --force` discards it", ticket, ticket)
	var first []string
	for _, r := range res.Reasons {
		if r.Kind == worktree.Nested {
			first = append(first, "deal with the worktree inside it ("+r.Detail+")")
		}
	}
	if len(first) == 0 {
		return clean
	}
	return "first " + strings.Join(first, ", then ") + "; then " + clean
}

// cleanup removes an agent's recorded worktrees.
func (m *Manager) cleanup(ctx context.Context, id ident.AgentID, ticket ident.TicketID, keepWorktrees bool) {
	a, err := m.opts.State.Agents.Get(ctx, id)
	if err != nil {
		return
	}
	m.forgetWorkspace(a)
	if keepWorktrees || len(a.Worktrees) == 0 {
		return
	}
	m.reportCleanup(ctx, id, ticket, m.opts.Worktrees.Cleanup(ctx, ticket, m.worktreesOf(a)))
}

// forgetWorkspace has a's harness remove what it kept for a's workspace
// outside it (agy's sidecar folder, Codex's trust entries: its Features'
// Forget). Its folders are slop-bot's own (worktrees, or the agent's
// directory), so nothing the user made is touched.
func (m *Manager) forgetWorkspace(a *state.Agent) {
	h, ok := m.opts.Harnesses.Harness(a.Harness)
	if !ok || h.Features().Forget == nil {
		return
	}
	forget := h.Features().Forget
	ws := &harness.Workspace{Agent: a.ID, Ticket: a.Ticket, Dir: m.opts.Paths.AgentDir(string(a.ID))}
	for _, w := range a.Worktrees {
		if w.Primary {
			ws.Dir = w.Path
		} else {
			ws.ExtraDirs = append(ws.ExtraDirs, w.Path)
		}
	}
	// Where the harness was started, which is what it kept things for (and
	// where a resume runs it): the primary worktree, unless that changed.
	if a.ConversationDir != "" {
		ws.Dir = a.ConversationDir
	}
	if err := forget(ws); err != nil {
		m.opts.Logger.Warn("agents: removing what the harness kept for a workspace", "agent", a.ID, "err", err)
	}
}

// reportCleanup forgets the worktrees a cleanup removed, and tells the user
// about the rest: kept for the work they hold, or failed. A removed
// worktree can still come with an error, for branches it couldn't delete.
func (m *Manager) reportCleanup(ctx context.Context, id ident.AgentID, ticket ident.TicketID, results []*worktree.CleanupResult) {
	for _, res := range results {
		if res.Removed && id != "" {
			_ = m.opts.State.Agents.RemoveWorktree(ctx, id, res.Worktree.Repo)
		}
		switch {
		case res.Err != nil:
			m.notify.tellUserOnce(ctx, id, fmt.Sprintf("couldn't fully clean up %s: %v", res.Worktree.Path, res.Err))
		case !res.Removed:
			var why []string
			for _, reason := range res.Reasons {
				why = append(why, fmt.Sprintf("%s %s", reason.Kind, reason.Detail))
			}
			m.notify.tellUserOnce(ctx, id, fmt.Sprintf("kept %s (ticket %s), which holds work: %s. Once you've looked, %s.",
				res.Worktree.Path, ticket, strings.Join(why, "; "), removalAdvice(ticket, res)))
		}
	}
}

// forward is the order advanceTo walks a ticket in.
var forward = []tickets.Status{tickets.StatusPreparing, tickets.StatusOpen, tickets.StatusInProgress, tickets.StatusDone}

// blockedBeforeTarget refuses walking a workflow ticket with open blockers
// on at all, rather than leaving it part of the way.
func blockedBeforeTarget(t *tickets.Ticket, target tickets.Status, inWorkflow bool) error {
	if !inWorkflow || len(t.BlockedBy) == 0 || t.Status == target {
		return nil
	}
	if target != tickets.StatusInProgress && target != tickets.StatusDone {
		return nil
	}
	return fmt.Errorf("%w: %s waits on %d open blocker(s)", tickets.ErrBlocked, t.ID, len(t.BlockedBy))
}

// advanceTo walks a ticket forward to target (preparing, open, in_progress,
// done), as the ticket's agent, and never back: from in_progress to done is
// one step, not a detour through open, and a ticket off that path (in
// discussion, say) isn't moved at all. It reports why the ticket didn't get
// there; one already at or past target is no error.
//
// A comment, when given, goes with the last step, in the one write. said is
// whether it is on the ticket: not when there was no step to take, unless an
// earlier call took it and never heard.
// Workflow event dispatch: the branches mirror the chart and read as one list.
//
//gocognit:ignore
func (m *Manager) advanceTo(ctx context.Context, by ident.Principal, id ident.TicketID, target tickets.Status, comment string) (said bool, err error) {
	if handled, said, err := m.advanceWorkflow(ctx, by, id, target, comment); handled {
		return said, err
	}
	to := slices.Index(forward, target)
	// Each step is conditional on the status this walk read, so it can't
	// undo a move made since (the agent parking the ticket in discussion,
	// say). A step refused that way reads again: the move may have been
	// this same walk made by another caller, which it carries on from.
	// Every step moves forward, so the attempts are bounded.
	for range 2 * len(forward) {
		t, err := m.walkable(ctx, id, target)
		if err != nil {
			return false, err
		}
		from := slices.Index(forward, t.Status)
		switch {
		case t.Status == target || (from >= 0 && from > to):
			return commentAlreadyLeft(t, by, comment), nil
		case from < 0:
			return false, fmt.Errorf("%w: %s is %s", ErrCantFinish, id, t.Status)
		}
		st, seen := forward[from+1], t.Status
		ch := &tickets.TicketChange{Status: &st, IfStatus: &seen}
		if st == target && comment != "" {
			ch.Comment = &comment
		}
		err = m.step(ctx, by, id, ch)
		if err == nil {
			if st == target {
				return comment != "", nil
			}
			continue
		}
		if !errors.Is(err, tickets.ErrStatusChanged) {
			return false, fmt.Errorf("moving ticket %s to %s: %w", id, st, err)
		}
	}
	return false, fmt.Errorf("agents: ticket %s keeps moving; it didn't reach %s", id, target)
}

// walkable is ticket id as advanceTo reads it at each step, refused when
// its blockers hold it back from target.
func (m *Manager) walkable(ctx context.Context, id ident.TicketID, target tickets.Status) (*tickets.Ticket, error) {
	t, err := m.opts.Tickets.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	inWorkflow, err := m.flow.In(ctx, id)
	if err != nil {
		return nil, err
	}
	return t, blockedBeforeTarget(t, target, inWorkflow)
}

// step makes one of advanceTo's moves, with what the team workflow lets
// the caller do on the ticket.
func (m *Manager) step(ctx context.Context, by ident.Principal, id ident.TicketID, ch *tickets.TicketChange) error {
	if err := m.flow.Annotate(ctx, by, id, ch); err != nil {
		return err
	}
	_, err := m.opts.Tickets.Update(ctx, by, id, ch)
	return err
}

// advanceWorkflow routes a workflow ticket's status change through the
// chart: done is a MarkDone event and in_progress moves with the stage.
func (m *Manager) advanceWorkflow(ctx context.Context, by ident.Principal, id ident.TicketID, target tickets.Status, comment string) (handled, said bool, err error) {
	if m.flow == nil {
		return false, false, nil
	}
	wf, wErr := m.flow.Of(ctx, id)
	if wErr != nil || wf == nil {
		return false, false, wErr
	}
	switch target {
	case tickets.StatusDone:
		said, err = m.workflowDone(ctx, by, id, comment)
		return true, said, err
	case tickets.StatusInProgress:
		t, gErr := m.opts.Tickets.Get(ctx, id)
		if gErr != nil {
			return true, false, gErr
		}
		return true, commentAlreadyLeft(t, by, comment), nil
	}
	return false, false, nil
}

// workflowDone marks a workflow ticket done through the chart as by (the
// agent or a person); a non-user close is held while the ticket is in
// discussion and retried by the journal once the person resolves it.
func (m *Manager) workflowDone(ctx context.Context, by ident.Principal, id ident.TicketID, comment string) (said bool, err error) {
	wf, err := m.flow.Of(ctx, id)
	if err != nil {
		return false, err
	}
	if wf == nil {
		return false, fmt.Errorf("%w: ticket %s", ErrNoWorkflow, id)
	}
	if wf.Stage == tickets.StageDone && wf.Ctx.Kind == tickets.WorkflowEpic && !by.IsUser() {
		// Already done; nothing to move.
		t, gErr := m.opts.Tickets.Get(ctx, id)
		return gErr == nil && commentAlreadyLeft(t, by, comment), gErr
	}
	ev := tickets.WorkflowMarkDone{
		WorkflowEventBase: tickets.WorkflowEventBase{Who: workflowActor(by)},
		Reason:            comment,
	}
	if _, err := m.flow.Change(ctx, by, id, &tickets.WorkflowChange{Event: ev}); err != nil {
		return false, err
	}
	if comment != "" {
		t, gErr := m.opts.Tickets.Get(ctx, id)
		if gErr == nil && !commentAlreadyLeft(t, by, comment) {
			if _, cErr := m.opts.Tickets.Comment(ctx, by, id, comment); cErr != nil {
				m.opts.Logger.Warn("agents: recording the done note on the ticket", "ticket", id, "err", cErr)
			}
		}
	}
	return comment != "", nil
}

func workflowActor(by ident.Principal) tickets.Actor {
	if by.IsUser() {
		return tickets.Actor{Kind: tickets.ActorUser}
	}
	return tickets.Actor{Kind: tickets.ActorAgent, Agent: by.Agent}
}

func commentAlreadyLeft(t *tickets.Ticket, by ident.Principal, comment string) bool {
	return comment != "" && slices.ContainsFunc(t.Comments, func(c tickets.Comment) bool { return c.Author == by && c.Body == comment })
}
